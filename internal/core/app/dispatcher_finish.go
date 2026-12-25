package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// finishRun decides from what the run reported, not from how it stopped: a
// result that is settled counts even when the server stops at the same moment.
// Any other result of an interrupted run is only the interruption itself.
func (d *Dispatcher) finishRun(ctx context.Context, job domain.Job, run jobRun, leaseErr error) error {
	if errors.Is(leaseErr, domain.ErrJobLeaseLost) ||
		errors.Is(run.err, domain.ErrJobLeaseLost) || errors.Is(run.progressErr, domain.ErrJobLeaseLost) {
		return nil
	}
	result := run.result(job.URL)
	d.pauseAfterExtras(ctx, job, result)
	if result.botChecked() {
		// After the job itself is stored, so that it counts as one that waits.
		defer d.tellPause(ctx, job.URL)
	}
	if result.MadeProgress {
		job.Attempts = 0 // the next failure is the first of a new series
	}
	if settled(result) || (ctx.Err() == nil && leaseErr == nil) {
		d.noteOutage(&job, result.Err)
		var pending *UploadPendingError
		if errors.As(result.Err, &pending) {
			return d.awaitArchive(ctx, job, result, pending.RetryAt)
		}
		err := d.finish(ctx, job, result)
		if err == nil && run.stored != nil && (result.Status == StatusDone || errors.Is(result.Err, domain.ErrKeptPrivate)) {
			run.stored(context.WithoutCancel(ctx))
		}
		return err
	}
	if ctx.Err() != nil {
		return d.releaseCancelled(ctx, job)
	}
	job.ErrorKind = requeuedKind(job, "lease_renewal_failed")
	job.ErrorMessage = safeJobError(job, leaseErr, d.RuntimeFetch)
	return errors.Join(leaseErr, ignoreLeaseLost(d.deferJob(ctx, job, d.retryAt(1))))
}

// result is the outcome of the job's only video. An error that stopped the
// runner replaces every result except a settled one.
func (r jobRun) result(jobURL string) Result {
	result, err := oneResult(jobURL, r.report)
	if settled(result) {
		return result
	}
	if cause := errors.Join(r.err, r.progressErr); cause != nil {
		err = cause
	}
	if err != nil {
		return Result{URL: jobURL, Identifier: result.Identifier, Status: StatusFailed, Err: err,
			MadeProgress: result.MadeProgress}
	}
	return result
}

// settled reports whether result is a real outcome and not a failure, which
// may be nothing but the interruption of the run.
func settled(result Result) bool {
	switch result.Status {
	case StatusDone, StatusPlanned:
		return true
	case StatusSkipped, StatusBlocked:
		return !errors.Is(result.Err, context.Canceled) && !errors.Is(result.Err, context.DeadlineExceeded)
	default:
		return false
	}
}

func (d *Dispatcher) finish(ctx context.Context, job domain.Job, result Result) error {
	leased := job
	d.noteCollection(job, result)
	job.Identifier = first(result.Identifier, job.Identifier)
	job.ItemURL = first(result.ItemURL, job.ItemURL)
	job.ErrorKind = jobErrorKind(result.Err)
	job.ErrorMessage = safeJobError(job, result.Err, d.RuntimeFetch)
	if wait, ok := d.planStreamWait(&job, leased.ErrorKind, result.Err); ok {
		return d.waitForStream(ctx, job, wait)
	}
	if waits, err := d.waitForServer(ctx, job, result.Err); waits {
		return err
	}

	switch {
	case result.Status == StatusPlanned:
		job.State = domain.JobBlocked
		job.ErrorKind = "dry_run_plan"
		job.ErrorMessage = "dry run completed; queued plans are not saved"
		return d.complete(ctx, &job)
	case result.Status == StatusDone:
		job.State = domain.JobDone
		d.noteExtras(&job, result)
		return d.complete(ctx, &job)
	case errors.Is(result.Err, domain.ErrSessionNeeded):
		return d.needsSession(ctx, job, result.Err)
	case result.Status == StatusSkipped:
		job.State = domain.JobSkipped
		return d.complete(ctx, &job)
	case result.Status == StatusBlocked && errors.Is(result.Err, domain.ErrDataCap):
		return d.finishDataCap(ctx, job, result.Err)
	case result.Status == StatusBlocked && errors.Is(result.Err, domain.ErrBotCheck):
		return d.handleBotCheck(ctx, job, requeuedKind(leased, job.ErrorKind), result.Err)
	case result.Status == StatusBlocked, tooLarge(job, result):
		job.State = domain.JobBlocked
		return d.complete(ctx, &job)
	case d.archiveUnable(job, result):
		return d.waitForArchive(ctx, job, leased, result.Err)
	case result.Status == StatusFailed && result.Err == nil:
		result.Err = errors.New("archive failed without a reason")
		job.ErrorKind = jobErrorKind(result.Err)
		job.ErrorMessage = safeJobError(job, result.Err, d.RuntimeFetch)
	}
	return d.failOrRetry(ctx, job, requeuedKind(leased, job.ErrorKind))
}

// failOrRetry ends a job whose attempts are used up as failed, and queues any
// other job again as requeueKind.
func (d *Dispatcher) failOrRetry(ctx context.Context, job domain.Job, requeueKind string) error {
	if job.Attempts >= d.maxAttempts() {
		job.State = domain.JobFailed
		return d.complete(ctx, &job)
	}
	job.ErrorKind = requeueKind
	return d.retry(ctx, job)
}

// waitForServer puts a job back that met a problem of the server and not of its video.
// That uses up no attempt.
func (d *Dispatcher) waitForServer(ctx context.Context, job domain.Job, cause error) (waits bool, err error) {
	switch {
	case errors.Is(cause, errHeldNoRoom):
		return true, d.deferJob(ctx, job, d.now().Add(heldNoRoomPause))
	case errors.Is(cause, domain.ErrUploadsHeld):
		// The job store hands it out again when the hold is over.
		return true, d.deferJob(ctx, job, job.NotBefore)
	}
	if problem, ok := serverProblemOf(cause); ok {
		return true, d.hold(ctx, job, problem)
	}
	if errors.As(cause, new(*ItemBusyError)) {
		return true, d.deferJob(ctx, job, d.now().Add(itemBusyRecheck))
	}
	var taken *roomTakenError
	if errors.As(cause, &taken) {
		return true, d.deferJob(ctx, job, d.now().Add(roomRecheck))
	}
	return false, nil
}

// tooLarge reports a video that does not fit the disk. Trying again soon would only
// read its page again. A recording is different: its uploads make room.
func tooLarge(job domain.Job, result Result) bool {
	return job.Kind != domain.JobLive && errors.Is(result.Err, domain.ErrNeedsSpace)
}

// archiveBusyRecheck is the shortest pause of a job after the Internet Archive
// was too busy for its upload. The upload itself already waited for a long
// time, and the next run downloads the video again, so there is no hurry.
const archiveBusyRecheck = time.Hour

// archiveUnable reports whether the run failed only because the Internet Archive
// took no upload, or has not answered look-ups for less than archiveDownPatience.
func (d *Dispatcher) archiveUnable(job domain.Job, result Result) bool {
	return result.Status == StatusFailed && (errors.Is(result.Err, domain.ErrArchiveBusy) || d.outageLasts(job, result.Err))
}

// mayHaveLeftPart reports a job that waits for the busy archive and may have
// left a part of its item there. leased is the job as its run left it. A video
// job that was already sending files may have, unless the archive took none of
// them: the next run may stop in front of such an item, so the job's kind must
// not promise that it goes on by itself. Neither must that of a live job: its
// recording went on while the upload waited, and the next run stops when it
// finds segments that it does not know.
func mayHaveLeftPart(leased domain.Job, cause error) bool {
	sending := leased.State == domain.JobUploading || leased.State == domain.JobVerifying
	nothingLeft := leased.Kind != domain.JobLive && errors.Is(cause, domain.ErrNothingUploaded)
	return sending && !nothingLeft
}

// waitForArchive queues the job again for a later time; leased is the job as its
// run left it. A busy archive is not the job's fault, so the run uses up no
// attempt and the job never fails for it, however long the archive stays busy.
func (d *Dispatcher) waitForArchive(ctx context.Context, job, leased domain.Job, failure error) error {
	if errors.Is(failure, domain.ErrArchiveDown) {
		return d.waitForAnswers(ctx, job, leased)
	}
	job.ErrorKind = ArchiveBusyKind
	if mayHaveLeftPart(leased, failure) {
		job.ErrorKind = ArchiveBusyPartialKind
	}
	cause := job.ErrorKind
	job.ErrorKind = requeuedKind(leased, job.ErrorKind)
	wait := archiveBusyRecheck
	// A stream is over before the hour is, and a look-up has waited for nothing yet.
	if leased.Kind == domain.JobLive && errors.Is(failure, domain.ErrLookupBusy) {
		wait = d.backoffBase()
	}
	retryAt := d.now().Add(wait + d.jitter(d.backoffBase()))
	if err := d.deferJob(ctx, job, retryAt); err != nil {
		return err
	}
	d.logArchiveWait(job, cause, retryAt)
	return nil
}

// archiveDownPatience is how long a job waits for an archive that does not answer
// look-ups. Then the outage counts like any other failure, so that the job ends as failed
// after its remaining attempts and its owner learns about it.
const archiveDownPatience = 24 * time.Hour

// noteOutage remembers since when archive.org has not answered look-ups for the job.
func (d *Dispatcher) noteOutage(job *domain.Job, cause error) {
	switch now := d.now().UTC(); {
	case !errors.Is(cause, domain.ErrArchiveDown):
		job.Options.DownSince = time.Time{}
	case job.Options.DownSince.IsZero() || job.Options.DownSince.After(now):
		job.Options.DownSince = now
	}
}

func (d *Dispatcher) outageLasts(job domain.Job, cause error) bool {
	return errors.Is(cause, domain.ErrArchiveDown) && d.now().Sub(job.Options.DownSince) < archiveDownPatience
}

// waitForAnswers queues the job again without using up an attempt. The next look comes
// after as much time as the outage has lasted, between a minute and an hour.
func (d *Dispatcher) waitForAnswers(ctx context.Context, job, leased domain.Job) error {
	lasted := d.now().Sub(job.Options.DownSince)
	retryAt := d.now().Add(min(max(lasted, minListingWait), archiveBusyRecheck) + d.jitter(d.backoffBase()))
	cause := job.ErrorKind
	job.ErrorKind = requeuedKind(leased, job.ErrorKind)
	if err := d.deferJob(ctx, job, retryAt); err != nil {
		return err
	}
	d.logArchiveWait(job, cause, retryAt)
	return nil
}

// finishDataCap defers a job to the next period, unless even an unused period
// is too small for it: then it could only wait, and download, forever.
func (d *Dispatcher) finishDataCap(ctx context.Context, job domain.Job, cause error) error {
	var retry *dataCapRetryError
	if !errors.As(cause, &retry) || retry.retryAt.IsZero() {
		job.State = domain.JobBlocked
		return d.complete(ctx, &job)
	}
	if need := retry.wholeNeed(); d.DataCap > 0 && need > d.DataCap {
		job.State = domain.JobBlocked
		job.ErrorMessage = domain.ErrDataCap.Error() + ": " + fmt.Sprintf(dataCapNeedFormat, need, d.DataCap)
		return d.complete(ctx, &job)
	}
	retryAt := retry.retryAt
	if now := d.now(); !retryAt.After(now) {
		retryAt = now.Add(d.pollInterval())
	}
	return d.deferJob(ctx, job, retryAt)
}

// wholeNeed returns the bytes the video needs for download and upload
// together, or 0 when the refusal does not tell.
func (e *dataCapRetryError) wholeNeed() int64 {
	var need, left int64
	text := strings.TrimPrefix(e.message, domain.ErrDataCap.Error()+": ")
	if _, err := fmt.Sscanf(text, "need %d bytes, %d left", &need, &left); err == nil {
		return need
	}
	// The upload is refused after the download already used the same amount.
	if _, err := fmt.Sscanf(text, "upload needs %d bytes", &need); err == nil {
		return need + min(need, math.MaxInt64-need)
	}
	// A video of unknown size did not fit although it was allowed all of this.
	if _, err := fmt.Sscanf(text, "the video's size is unknown, %d bytes left", &left); err == nil {
		return min(left, math.MaxInt64-1) + 1
	}
	return 0
}

// dataCapNeedFormat is the message of a job whose video does not fit an unused
// period. It is stored with the job, and DataCapNeed reads the numbers back.
const dataCapNeedFormat = "the video needs about %d bytes for its download and upload, " +
	"the whole cap is %d bytes per period"

// DataCapNeed returns the numbers in the message of a job that is blocked
// because the whole data cap is too small for its video.
func DataCapNeed(message string) (need, dataCap int64, ok bool) {
	text := strings.TrimPrefix(message, domain.ErrDataCap.Error()+": ")
	_, err := fmt.Sscanf(text, dataCapNeedFormat, &need, &dataCap)
	return need, dataCap, err == nil
}

// DataCapLeft returns the numbers in the message of a video that the rest of the current
// period does not suffice for.
func DataCapLeft(message string) (need, left int64, ok bool) {
	_, text, _ := strings.Cut(message, domain.ErrDataCap.Error()+": ")
	_, err := fmt.Sscanf(text, "need %d bytes, %d left", &need, &left)
	return need, left, err == nil
}

// handleBotCheck pauses the site and queues the job again as requeueKind, or
// blocks it when its attempts are used up. While another route to the site is left, only
// the route rests: the job keeps its place and is tried again after the ordinary pause
// between two videos. That uses up no attempt, and ends when every route rests.
func (d *Dispatcher) handleBotCheck(ctx context.Context, job domain.Job, requeueKind string, cause error) error {
	until, free := afterBotCheck(ctx, d.Routes, job.Options.Fetch.Route, job.URL, d.botCheckRetryAt(job.URL, job.Attempts))
	var resting *domain.RoutesRestError
	switch {
	case errors.As(cause, &resting):
		// The site was not asked. A route that is free may still not carry this video.
		if !free {
			d.pauseSite(ctx, job.URL, until)
		}
		job.ErrorKind = requeueKind
		return d.deferJob(ctx, job, resting.Until)
	case free:
		job.ErrorKind = requeueKind
		return d.deferJob(ctx, job, job.NotBefore)
	}
	if job.Attempts >= d.maxAttempts() {
		job.State = domain.JobBlocked
		d.pauseSite(ctx, job.URL, until)
		return d.complete(ctx, &job)
	}
	if job.Attempts <= 1 {
		job.Options.Fetch.SleepRequests = slowerRequestSleep(job.Options.Fetch.SleepRequests)
	} else if d.Recovery != nil {
		options, changed, err := d.Recovery.Prepare(ctx, job)
		if err != nil {
			d.pauseSite(ctx, job.URL, until)
			job.ErrorKind = requeueKind
			failErr := d.failAt(ctx, job, until)
			return errors.Join(fmt.Errorf("prepare bot-check recovery: %w", err), failErr)
		}
		if changed {
			job.Options = keepUploadProof(options.Durable(), job.Options)
		}
	}
	d.pauseSite(ctx, job.URL, until)
	job.ErrorKind = requeueKind
	return d.failAt(ctx, job, until)
}

// tellPause tells the users about the pause of the site behind raw.
func (d *Dispatcher) tellPause(ctx context.Context, raw string) {
	if until, paused := d.pausedUntil(raw); paused && until.After(d.now()) {
		d.Pauses.paused(ctx, siteKey(raw), until)
	}
}

func (d *Dispatcher) retry(ctx context.Context, job domain.Job) error {
	return d.failAt(ctx, job, d.retryAt(job.Attempts))
}

func (d *Dispatcher) failAt(ctx context.Context, job domain.Job, retryAt time.Time) error {
	ctx, cancel := outcomeContext(ctx)
	defer cancel()
	err := d.persist(ctx, func(ctx context.Context) error { return d.Store.Fail(ctx, job, retryAt) })
	if err != nil {
		return err
	}
	job.NotBefore = retryAt
	d.logJobState(job, domain.JobQueued)
	d.tellLongWait(ctx, job, retryAt)
	return nil
}

func (d *Dispatcher) deferJob(ctx context.Context, job domain.Job, notBefore time.Time) error {
	ctx, cancel := outcomeContext(ctx)
	defer cancel()
	if err := d.putBack(ctx, job, notBefore); err != nil {
		return err
	}
	d.tellLongWait(ctx, job, notBefore)
	return nil
}

// putBack releases job to the queue without using up an attempt.
func (d *Dispatcher) putBack(ctx context.Context, job domain.Job, notBefore time.Time) error {
	err := d.persist(ctx, func(ctx context.Context) error { return d.Store.Defer(ctx, job, notBefore) })
	if err == nil {
		job.NotBefore = notBefore
		d.logJobState(job, domain.JobQueued)
	}
	return err
}

func (d *Dispatcher) complete(ctx context.Context, job *domain.Job) error {
	ctx, cancel := outcomeContext(ctx)
	defer cancel()
	err := d.persist(ctx, func(ctx context.Context) error { return d.Store.Complete(ctx, *job) })
	if err != nil {
		return fmt.Errorf("complete job: %w", err)
	}
	d.logJobState(*job, job.State)
	d.logJobOutcome(*job)
	if d.Notifier != nil {
		if err := d.Notifier.Complete(ctx, job); err != nil {
			d.logNotificationError(job.ID, err)
		}
	}
	return nil
}

// releaseCancelled makes a job runnable at once after a graceful stop. The
// stop is not the job's fault, so it does not use up an attempt, and the job
// keeps its place before those that waited behind it.
func (d *Dispatcher) releaseCancelled(ctx context.Context, job domain.Job) error {
	job.ErrorKind = requeuedKind(job, "cancelled")
	job.ErrorMessage = context.Canceled.Error()
	if err := ignoreLeaseLost(d.deferJob(ctx, job, job.NotBefore)); err != nil {
		return fmt.Errorf("release cancelled job: %w", err)
	}
	if job.NotBefore.Sub(d.now()) < toldWait { // otherwise deferJob has told it
		ctx, cancel := outcomeContext(ctx)
		defer cancel()
		d.tellWaiting(ctx, job, job.NotBefore)
	}
	return nil
}

func ignoreLeaseLost(err error) error {
	if errors.Is(err, domain.ErrJobLeaseLost) {
		return nil
	}
	return err
}

func (d *Dispatcher) retryAt(attempt int) time.Time {
	return d.now().Add(d.backoff(attempt))
}

func (d *Dispatcher) botCheckRetryAt(address string, attempt int) time.Time {
	delay := doubled(siteRest(siteKey(address)), maxSiteCooldown, attempt)
	return d.now().Add(min(delay+d.jitter(delay), maxSiteCooldown))
}

func (d *Dispatcher) backoff(attempt int) time.Duration {
	base := d.backoffBase()
	return doubled(base, d.backoffMax(), attempt) + d.jitter(base)
}

// doubled returns base doubled once for every attempt after the first, capped
// at maximum.
func doubled(base, maximum time.Duration, attempt int) time.Duration {
	delay := base
	for i := 1; i < attempt && delay < maximum; i++ {
		if delay > maximum/2 {
			delay = maximum
		} else {
			delay *= 2
		}
	}
	return delay
}
