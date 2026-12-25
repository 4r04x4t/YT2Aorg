package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	defaultLeaseTTL        = 2 * time.Minute
	defaultHeartbeatEvery  = 30 * time.Second
	defaultPollInterval    = time.Second
	defaultBackoffBase     = 30 * time.Second
	defaultBackoffMax      = 30 * time.Minute
	defaultMaxAttempts     = 5
	maxRequestSleepOnRetry = time.Minute
	defaultSiteCooldown    = time.Hour
	maxSiteCooldown        = 24 * time.Hour
	shutdownPersistTimeout = 5 * time.Second
	leaseRetryMax          = time.Minute
)

// ArchiveJobRunner archives the video behind one job URL.
type ArchiveJobRunner interface {
	ArchiveMany(ctx context.Context, urls []string, opts Options) (Report, error)
}

// JobRunnerFactory builds a runner for the immutable options snapshot of one
// job. It is called again after retries and process restarts.
type JobRunnerFactory func(ctx context.Context, job domain.Job, onEvent func(Event)) (ArchiveJobRunner, error)

// Dispatcher leases durable jobs, runs the archiving pipeline, renews leases
// and persists retry or terminal outcomes.
type Dispatcher struct {
	Store         ports.JobStore
	RunnerFactory JobRunnerFactory
	Notifier      ports.Notifier
	Recovery      ports.BotCheckRecovery
	Logger        *slog.Logger
	// Explain, when set, puts the reason why a job stops or waits into words for the
	// log.
	Explain func(job domain.Job, now time.Time) StopText
	// Pause runs between consecutive jobs for the same site.
	Pause func(context.Context) error
	// RuntimeFetch supplies machine-local proxy and cookie settings. They are
	// intentionally absent from persisted jobs.
	RuntimeFetch domain.FetchOptions
	// Access finds the login sessions of the owner of a job; nil means that there
	// are none.
	Access *access.Guard
	// Cooldown shares a site-wide bot-check pause across a worker pool.
	Cooldown *SiteCooldown
	// Routes, when set, tells after a bot check whether another route is left.
	Routes SiteRoutes
	// Pacer shares inter-job pauses across a worker pool.
	Pacer *SitePacer
	// Pauses tells users that a site is paused, and is shared by the dispatchers
	// and the observer of the process.
	Pauses *PauseNotices
	// Sweep deals with the waiting videos of a paused site at once, and is shared by
	// the dispatchers of the process.
	Sweep *PauseSweep
	// Running is shared by every dispatcher of the process, so that a job never
	// runs twice at the same time and a cancellation stops its worker.
	Running *RunningJobs
	// Hold is shared by every dispatcher of the process: a problem of the
	// server itself, such as rejected access keys, stops all video workers.
	Hold *QueueHold
	// Downloaded, when set, returns the IDs of the jobs whose video is on the disk
	// already, see KeptDownloads. They go on while a full disk holds the queue: they
	// need no room, and give some back.
	Downloaded func() []string
	// Kinds are the job kinds this dispatcher takes; empty takes every kind.
	Kinds []domain.JobKind
	// TakesRecorded makes this dispatcher also upload the streams that were recorded
	// during a hold, whatever Kinds says, and LeavesRecorded leaves them to such a one.
	// Uploading them can take days, and a worker that is busy with that records nothing.
	TakesRecorded, LeavesRecorded bool
	// DataCap is the whole transfer budget of one period in bytes; 0 means
	// none. A video that needs more can never run and is not deferred again.
	DataCap int64
	// Owner uniquely identifies this dispatcher process. It must remain
	// stable for a run and differ after a restart.
	Owner string

	LeaseTTL       time.Duration
	HeartbeatEvery time.Duration
	PollInterval   time.Duration
	BackoffBase    time.Duration
	BackoffMax     time.Duration
	MaxAttempts    int

	// Now, Wait and Jitter are replaceable for deterministic tests.
	Now    func() time.Time
	Wait   func(context.Context, time.Duration) error
	Jitter func(time.Duration) time.Duration

	siteMu     sync.Mutex
	sitePaused map[string]time.Time
	lastSite   string
	ownHold    QueueHold // used when Hold is nil
}

// Run dispatches jobs until ctx is cancelled. A cancelled serve process
// returns nil after the active job has been released or completed. A failing
// job store does not end the run: the dispatcher tries again with a growing
// delay, because one busy moment must not stop the other workers.
func (d *Dispatcher) Run(ctx context.Context) error {
	if ctx.Err() == nil {
		if err := d.validate(); err != nil {
			return err
		}
	}
	for failures := 0; ; {
		handled, err := d.DispatchNext(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if handled {
			failures = 0
			continue
		}
		delay := d.pollInterval()
		if err == nil {
			failures = 0
		} else {
			failures++
			delay = doubled(delay, max(delay, leaseRetryMax), failures)
			d.logStoreFailure("job queue unavailable; retrying", err, "retry_in", delay.String())
		}
		if err := d.wait(ctx, delay); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("dispatcher wait: %w", err)
		}
	}
}

// DispatchNext leases and runs at most one job. handled is false only when
// there was no runnable job.
func (d *Dispatcher) DispatchNext(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, nil
	}
	if err := d.validate(); err != nil {
		return false, err
	}
	if err := d.reviewCollections(ctx); err != nil {
		return false, err
	}
	filters, try := d.admit()
	if len(filters) == 0 {
		return false, nil
	}
	defer func() { d.queueHold().leave(try, d.now()) }()
	var (
		job    domain.Job
		leased bool
	)
	for _, filter := range filters {
		var err error
		filter.Except = d.Running.ids()
		if job, leased, err = d.Store.Lease(ctx, d.Owner, d.leaseTTL(), filter); err != nil {
			if ctx.Err() != nil {
				return false, nil
			}
			return false, fmt.Errorf("lease job: %w", err)
		}
		if leased {
			break
		}
	}
	if !leased {
		d.watchSpamHold(ctx)
		return false, nil
	}
	err := d.dispatch(ctx, job)
	if err != nil {
		d.logJobFailure(job, err)
	}
	return true, err
}

func (d *Dispatcher) dispatch(ctx context.Context, job domain.Job) error {
	if job.Attempts > d.cutOffLimit(job) && !uploadDelivered(job) {
		job.State = domain.JobFailed
		job.ErrorKind = "attempts_exhausted"
		job.ErrorMessage = "the server stopped during every attempt"
		return d.complete(ctx, &job)
	}
	if waits, err := d.awaitCollection(ctx, job); waits {
		return err
	}
	d.logJobState(job, domain.JobLeased)
	until, paused, err := d.durablePausedUntil(ctx, job.URL)
	if err != nil {
		return d.handleCooldownReadError(ctx, job, err)
	}
	if !paused || !until.After(d.now()) {
		until = time.Time{}
	}
	return d.process(ctx, job, until)
}

// cutOffLimit is how many runs in a row may end without an outcome, because the
// server was killed or lost its power. A stream gets twice as many as a video: what
// is not recorded is lost, and footage may wait on the disk. So does a video that is on
// the disk already: only its upload is missing, and the site may have deleted it.
func (d *Dispatcher) cutOffLimit(job domain.Job) int {
	limit := d.maxAttempts()
	if job.Kind == domain.JobLive || job.Attempts > limit && d.Downloaded != nil && slices.Contains(d.Downloaded(), job.ID) {
		return 2 * limit
	}
	return limit
}

func (d *Dispatcher) handleCooldownReadError(ctx context.Context, job domain.Job, err error) error {
	readErr := fmt.Errorf("read site cooldown: %w", err)
	if d.Logger != nil {
		d.Logger.Warn("site cooldown lookup failed", "job_id", job.ID, "error_type", fmt.Sprintf("%T", err))
	}
	var releaseErr error
	if ctx.Err() != nil {
		releaseErr = d.releaseCancelled(ctx, job)
	} else {
		releaseErr = d.deferJob(ctx, job, d.now().Add(d.pollInterval()))
	}
	if releaseErr != nil && !errors.Is(releaseErr, domain.ErrJobLeaseLost) {
		if d.Logger != nil {
			d.Logger.Warn("job release failed after cooldown lookup", "job_id", job.ID,
				"error_type", fmt.Sprintf("%T", releaseErr))
		}
		return errors.Join(readErr, fmt.Errorf("defer job after cooldown read: %w", releaseErr))
	}
	return readErr
}

// process runs one job. paused is when its site may be contacted again, or zero.
// What archive.org alone can settle needs no contact and does not wait for that.
func (d *Dispatcher) process(ctx context.Context, job domain.Job, paused time.Time) error {
	runCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	if !d.Running.start(job, stop) {
		// Cancelled and queued or added again while the old run winds down.
		return ignoreLeaseLost(d.deferJob(ctx, job, d.now().Add(d.pollInterval())))
	}
	defer d.Running.finish(job.ID)
	renewal := d.keepLease(runCtx, stop, job)
	if !paused.IsZero() && d.postpone(runCtx, job, paused) {
		stop(nil)
		<-renewal
		return d.abortBeforeJob(ctx, job, leaseFailure(ctx, runCtx), paused, nil)
	}
	if run, settled := d.settle(runCtx, stop, &job); settled {
		stop(nil)
		<-renewal
		return d.finishRun(ctx, job, run, leaseFailure(ctx, runCtx))
	}
	until, waitErr := paused, error(nil)
	switch {
	case !until.IsZero():
	case job.Kind == domain.JobLive && d.Pacer != nil:
		// What is not recorded now can be lost, and the pauses of a long backlog
		// would add up.
		d.Pacer.pass(siteKey(job.URL))
	default:
		until, waitErr = d.waitBeforeJob(runCtx, job.URL)
	}
	if waitErr != nil || !until.IsZero() {
		stop(nil)
		<-renewal
		return d.abortBeforeJob(ctx, job, leaseFailure(ctx, runCtx), until, waitErr)
	}
	d.siteMu.Lock()
	d.lastSite = siteKey(job.URL)
	d.siteMu.Unlock()
	run := d.execute(runCtx, stop, &job)
	stop(nil)
	<-renewal
	return d.finishRun(ctx, job, run, leaseFailure(ctx, runCtx))
}

func (d *Dispatcher) waitBeforeJob(ctx context.Context, rawURL string) (time.Time, error) {
	d.siteMu.Lock()
	shouldPause := d.lastSite == siteKey(rawURL)
	d.siteMu.Unlock()
	if d.Pause == nil || (!shouldPause && d.Pacer == nil) {
		return time.Time{}, nil
	}
	var err error
	if d.Pacer == nil {
		err = d.Pause(ctx)
	} else {
		err = d.Pacer.wait(ctx, siteKey(rawURL), d.Pause)
	}
	if err != nil || ctx.Err() != nil {
		return time.Time{}, fmt.Errorf("pause before job: %w", errors.Join(err, ctx.Err()))
	}
	if d.Pacer == nil {
		return time.Time{}, nil
	}
	until, paused, err := d.durablePausedUntil(ctx, rawURL)
	if err != nil {
		return time.Time{}, fmt.Errorf("read site cooldown after pause: %w", err)
	}
	if paused && until.After(d.now()) {
		return until, nil
	}
	return time.Time{}, nil
}

func (d *Dispatcher) abortBeforeJob(
	ctx context.Context,
	job domain.Job,
	leaseErr error,
	until time.Time,
	cause error,
) error {
	if errors.Is(leaseErr, domain.ErrJobLeaseLost) {
		return nil
	}
	if ctx.Err() != nil {
		return d.releaseCancelled(ctx, job)
	}
	if until.IsZero() {
		return errors.Join(leaseErr, cause, ignoreLeaseLost(d.deferJob(ctx, job, d.now().Add(d.pollInterval()))))
	}
	job.ErrorKind = requeuedKind(job, pausedKind)
	job.ErrorMessage = pausedMessage
	err := errors.Join(leaseErr, cause, ignoreLeaseLost(d.deferJob(ctx, job, until)))
	d.Pauses.remind(ctx, siteKey(job.URL))
	return err
}

func (d *Dispatcher) recordProgress(ctx context.Context, job *domain.Job, event Event) error {
	if event.LiveCoverageSet {
		job.LiveFromStart = event.LiveFromStart
		job.FirstCapturedAt = event.FirstCapturedAt
	}
	if event.Kind == EventArchiveBusy {
		return d.recordArchiveWait(ctx, job, event.Wait)
	}
	state, ok := progressState(event.Kind)
	if !ok {
		if event.LiveCoverageSet {
			return d.saveProgress(ctx, *job)
		}
		return nil
	}
	previousState := job.State
	job.State = state
	job.Options.ArchiveBusyUntil = time.Time{}
	d.endHold(*job, event.Kind)
	if event.Kind == EventDownloading {
		d.Pauses.resumed(ctx, siteKey(job.URL))
	}
	if event.Identifier != "" {
		job.Identifier = event.Identifier
	}
	job.Options.Title = first(job.Options.Title, event.Title)
	var notifyErr error
	if d.Notifier != nil {
		notifyErr = d.Notifier.Progress(ctx, job)
	}
	updateErr := d.saveProgress(ctx, *job)
	if notifyErr != nil {
		d.logNotificationError(job.ID, notifyErr)
	}
	if updateErr == nil && previousState != state {
		d.logJobState(*job, state)
	}
	return updateErr
}

func (d *Dispatcher) saveProgress(ctx context.Context, job domain.Job) error {
	return d.persist(ctx, func(ctx context.Context) error { return d.Store.Update(ctx, job) })
}

func (d *Dispatcher) validate() error {
	switch {
	case d.Store == nil:
		return errors.New("dispatcher store is nil")
	case d.RunnerFactory == nil:
		return errors.New("dispatcher runner factory is nil")
	case strings.TrimSpace(d.Owner) == "":
		return errors.New("dispatcher owner is empty")
	default:
		return nil
	}
}

func (d *Dispatcher) now() time.Time {
	if d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

func (d *Dispatcher) wait(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	if d.Wait != nil {
		return d.Wait(ctx, delay)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (d *Dispatcher) jitter(maximum time.Duration) time.Duration {
	if maximum <= 0 {
		return 0
	}
	value := time.Duration(rand.Int64N(int64(maximum))) // #nosec G404 -- retry jitter is not cryptographic
	if d.Jitter != nil {
		value = d.Jitter(maximum)
	}
	return min(max(value, 0), maximum)
}

func (d *Dispatcher) leaseTTL() time.Duration {
	return positiveOr(d.LeaseTTL, defaultLeaseTTL)
}

func (d *Dispatcher) heartbeatInterval() time.Duration {
	return positiveOr(d.HeartbeatEvery, defaultHeartbeatEvery)
}

func (d *Dispatcher) pollInterval() time.Duration {
	return positiveOr(d.PollInterval, defaultPollInterval)
}

func (d *Dispatcher) backoffBase() time.Duration {
	return positiveOr(d.BackoffBase, defaultBackoffBase)
}

func (d *Dispatcher) backoffMax() time.Duration {
	return positiveOr(d.BackoffMax, defaultBackoffMax)
}

func (d *Dispatcher) maxAttempts() int {
	if d.MaxAttempts > 0 {
		return d.MaxAttempts
	}
	return defaultMaxAttempts
}

func positiveOr(value, fallback time.Duration) time.Duration {
	if value > 0 {
		return value
	}
	return fallback
}

func jobOptions(snapshot domain.JobOptions) Options {
	return Options{
		Collection:     snapshot.Collection,
		Fetch:          snapshot.Fetch,
		DryRun:         snapshot.DryRun,
		Meta:           snapshot.Meta,
		Chat:           snapshot.Chat,
		Comments:       snapshot.Comments,
		FillIncomplete: snapshot.FillIncomplete,
	}
}

func oneResult(jobURL string, report Report) (Result, error) {
	switch len(report.Results) {
	case 0:
		return Result{}, fmt.Errorf("job %s returned no video result", jobURL)
	case 1:
		return report.Results[0], nil
	default:
		return Result{}, fmt.Errorf("job %s expanded to %d videos", jobURL, len(report.Results))
	}
}

func progressState(kind EventKind) (domain.JobState, bool) {
	switch kind {
	case EventChecking:
		return domain.JobLeased, true
	case EventDownloading:
		return domain.JobDownloading, true
	case EventUploading:
		return domain.JobUploading, true
	case EventVerifying:
		return domain.JobVerifying, true
	default:
		return "", false
	}
}

func slowerRequestSleep(current time.Duration) time.Duration {
	if current <= 0 {
		return 2 * time.Second
	}
	if current >= maxRequestSleepOnRetry/2 {
		return maxRequestSleepOnRetry
	}
	return current * 2
}

func first(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}
