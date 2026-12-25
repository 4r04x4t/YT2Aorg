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
	if result.MadeProgress {
		job.Attempts = 0 // the next failure is the first of a new series
	}
	if settled(result) || (ctx.Err() == nil && leaseErr == nil) {
		return d.finish(ctx, job, result)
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
	job.Identifier = first(result.Identifier, job.Identifier)
	job.ItemURL = first(result.ItemURL, job.ItemURL)
	job.ErrorKind = jobErrorKind(result.Err)
	job.ErrorMessage = safeJobError(job, result.Err, d.RuntimeFetch)
	d.pauseAfterExtras(ctx, job, result)
	if wait, ok := d.planStreamWait(&job, leased.ErrorKind, result.Err); ok {
		return d.waitForStream(ctx, job, wait)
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
	case blockedConfiguredMembersOnly(job, result):
		job.State = domain.JobBlocked
		return d.complete(ctx, &job)
	case result.Status == StatusSkipped:
		job.State = domain.JobSkipped
		return d.complete(ctx, &job)
	case result.Status == StatusBlocked && errors.Is(result.Err, domain.ErrDataCap):
		return d.finishDataCap(ctx, job, result.Err)
	case result.Status == StatusBlocked && errors.Is(result.Err, domain.ErrBotCheck):
		return d.handleBotCheck(ctx, job, requeuedKind(leased, job.ErrorKind))
	case result.Status == StatusBlocked:
		job.State = domain.JobBlocked
		return d.complete(ctx, &job)
	case archiveBusy(result):
		job.ErrorKind = archiveWaitKind(leased, result.Err)
		return d.waitForArchive(ctx, job, requeuedKind(leased, job.ErrorKind))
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

// archiveBusyRecheck is the shortest pause of a job after the Internet Archive
// was too busy for its upload. The upload itself already waited for a long
// time, and the next run downloads the video again, so there is no hurry.
const archiveBusyRecheck = time.Hour

// archiveBusy reports whether the run failed only because the Internet Archive
// took no upload.
func archiveBusy(result Result) bool {
	return result.Status == StatusFailed && errors.Is(result.Err, domain.ErrArchiveBusy)
}

// archiveWaitKind is the kind of a job that waits for the busy archive. leased
// is the job as its run left it. A video job that was already sending files
// may have left a part of its item behind, unless the archive took none of
// them: the next run stops in front of such an item, so the kind must not
// promise that the job goes on by itself. Neither must that of a live job: its
// recording went on while the upload waited, and the next run stops when it
// finds segments that it does not know.
func archiveWaitKind(leased domain.Job, cause error) string {
	sending := leased.State == domain.JobUploading || leased.State == domain.JobVerifying
	nothingLeft := leased.Kind != domain.JobLive && errors.Is(cause, domain.ErrNothingUploaded)
	if !sending || nothingLeft {
		return ArchiveBusyKind
	}
	return ArchiveBusyPartialKind
}

// waitForArchive queues the job again as requeueKind for a later time. A busy
// archive is not the job's fault, so the run uses up no attempt and the job
// never fails for it, however long the archive stays busy. job.ErrorKind says
// why it waits.
func (d *Dispatcher) waitForArchive(ctx context.Context, job domain.Job, requeueKind string) error {
	cause := job.ErrorKind
	job.ErrorKind = requeueKind
	retryAt := d.now().Add(archiveBusyRecheck + d.jitter(d.backoffBase()))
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

func blockedConfiguredMembersOnly(job domain.Job, result Result) bool {
	return result.Status == StatusSkipped && errors.Is(result.Err, domain.ErrMembersOnly) &&
		job.Options.IncludeMembersOnly
}

// handleBotCheck pauses the site and queues the job again as requeueKind, or
// blocks it when its attempts are used up.
func (d *Dispatcher) handleBotCheck(ctx context.Context, job domain.Job, requeueKind string) error {
	until := d.botCheckRetryAt(job.Attempts)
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
			job.Options = options.Durable()
		}
	}
	d.pauseSite(ctx, job.URL, until)
	job.ErrorKind = requeueKind
	return d.failAt(ctx, job, until)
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
	d.logJobState(job, domain.JobQueued)
	return nil
}

func (d *Dispatcher) deferJob(ctx context.Context, job domain.Job, notBefore time.Time) error {
	ctx, cancel := outcomeContext(ctx)
	defer cancel()
	err := d.persist(ctx, func(ctx context.Context) error { return d.Store.Defer(ctx, job, notBefore) })
	if err != nil {
		return err
	}
	d.logJobState(job, domain.JobQueued)
	return nil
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
// stop is not the job's fault, so it does not use up an attempt.
func (d *Dispatcher) releaseCancelled(ctx context.Context, job domain.Job) error {
	job.ErrorKind = requeuedKind(job, "cancelled")
	job.ErrorMessage = context.Canceled.Error()
	if err := ignoreLeaseLost(d.deferJob(ctx, job, d.now())); err != nil {
		return fmt.Errorf("release cancelled job: %w", err)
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

func (d *Dispatcher) botCheckRetryAt(attempt int) time.Time {
	delay := doubled(defaultSiteCooldown, maxSiteCooldown, attempt)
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
