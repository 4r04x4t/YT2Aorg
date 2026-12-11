package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"strings"
	"sync"
	"time"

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
)

// ArchiveJobRunner archives the video behind one job URL.
type ArchiveJobRunner interface {
	ArchiveMany(ctx context.Context, urls []string, opts Options) (Report, error)
}

// JobRunnerFactory builds a runner for the immutable options snapshot of one
// job. It is called again after retries and process restarts.
type JobRunnerFactory func(ctx context.Context, job domain.Job, onEvent func(Event)) (ArchiveJobRunner, error)

// SiteCooldown is a concurrency-safe pause shared by all local dispatchers.
// A bot check from one worker therefore stops the rest of the pool from
// contacting the same site.
type SiteCooldown struct {
	mu    sync.Mutex
	until map[string]time.Time
}

// SitePacer coordinates pauses between jobs for the same site in one process.
type SitePacer struct {
	mu    sync.Mutex
	sites map[string]*sitePace
}

type sitePace struct {
	gate    chan struct{}
	started bool
}

func (p *SitePacer) wait(ctx context.Context, site string, pause func(context.Context) error) error {
	p.mu.Lock()
	if p.sites == nil {
		p.sites = make(map[string]*sitePace)
	}
	state := p.sites[site]
	if state == nil {
		state = &sitePace{gate: make(chan struct{}, 1)}
		state.gate <- struct{}{}
		p.sites[site] = state
	}
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-state.gate:
	}
	defer func() { state.gate <- struct{}{} }()
	if err := ctx.Err(); err != nil {
		return err
	}
	if state.started {
		if err := pause(ctx); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	state.started = true
	return nil
}

type siteCooldownStore interface {
	PauseSite(context.Context, string, time.Time) error
	PausedUntil(context.Context, string) (time.Time, bool, error)
}

// Dispatcher leases durable jobs, runs the archiving pipeline, renews leases
// and persists retry or terminal outcomes.
type Dispatcher struct {
	Store         ports.JobStore
	RunnerFactory JobRunnerFactory
	Notifier      ports.Notifier
	Recovery      ports.BotCheckRecovery
	Logger        *slog.Logger
	// Pause runs between consecutive jobs for the same site.
	Pause func(context.Context) error
	// RuntimeFetch supplies machine-local proxy and cookie settings. They are
	// intentionally absent from persisted jobs.
	RuntimeFetch domain.FetchOptions
	// Cooldown shares a site-wide bot-check pause across a worker pool.
	Cooldown *SiteCooldown
	// Pacer shares inter-job pauses across a worker pool.
	Pacer *SitePacer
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
}

// Run dispatches jobs until ctx is cancelled. A cancelled serve process
// returns nil after the active job has been released or completed.
func (d *Dispatcher) Run(ctx context.Context) error {
	for {
		handled, err := d.DispatchNext(ctx)
		if err != nil {
			if handled {
				continue
			}
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		if handled {
			continue
		}
		if err := d.wait(ctx, d.pollInterval()); err != nil {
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
	job, ok, err := d.Store.Lease(ctx, d.Owner, d.leaseTTL())
	if err != nil {
		if ctx.Err() != nil {
			return false, nil
		}
		return false, fmt.Errorf("lease job: %w", err)
	}
	if !ok {
		return false, nil
	}
	if job.Attempts > d.maxAttempts() {
		job.State = domain.JobFailed
		job.ErrorKind = "attempts_exhausted"
		job.ErrorMessage = "job exhausted its lease attempts"
		return true, d.complete(ctx, &job)
	}
	d.logJobState(job, domain.JobLeased)
	until, paused, err := d.durablePausedUntil(ctx, job.URL)
	if err != nil {
		return true, d.handleCooldownReadError(ctx, job, err)
	}
	if paused && until.After(d.now()) {
		job.ErrorKind = "bot_check"
		job.ErrorMessage = "site requests are paused"
		if err := d.deferJob(ctx, job, until); err != nil {
			return true, fmt.Errorf("defer paused job: %w", err)
		}
		return true, nil
	}
	site := siteKey(job.URL)
	d.siteMu.Lock()
	shouldPause := d.lastSite == site
	d.siteMu.Unlock()
	err = d.process(ctx, job, shouldPause)
	if err != nil {
		d.logJobFailure(job, err)
	}
	return true, err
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
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownPersistTimeout)
		releaseErr = d.deferJob(releaseCtx, job, d.now().Add(d.pollInterval()))
		cancel()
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

func (d *Dispatcher) process(ctx context.Context, job domain.Job, shouldPause bool) error {
	runCtx, cancel := context.WithCancel(ctx)
	heartbeatDone := d.startHeartbeat(runCtx, cancel, job)
	until, waitErr := d.waitBeforeJob(runCtx, job.URL, shouldPause)
	if waitErr != nil || !until.IsZero() {
		return d.abortBeforeJob(ctx, job, cancel, heartbeatDone, until, waitErr)
	}
	d.siteMu.Lock()
	d.lastSite = siteKey(job.URL)
	d.siteMu.Unlock()
	var (
		eventMu     sync.Mutex
		progressErr error
	)
	onEvent := func(event Event) {
		eventMu.Lock()
		defer eventMu.Unlock()
		if err := d.recordProgress(runCtx, &job, event); err != nil {
			progressErr = errors.Join(progressErr, err)
			cancel()
		}
	}

	runner, factoryErr := d.RunnerFactory(runCtx, job, onEvent)
	var report Report
	var runErr error
	if factoryErr == nil && runner == nil {
		factoryErr = errors.New("dispatcher runner factory returned nil")
	}
	if factoryErr == nil {
		options := jobOptions(job.Options)
		options.Fetch.Proxy = d.RuntimeFetch.Proxy
		options.Fetch.CookiesFile = d.RuntimeFetch.CookiesFile
		options.IncludeMembersOnly = false
		options.RequirePublicAvailability = true
		options.UnverifiedItemIdentifier = job.Identifier
		options.OnEvent = onEvent
		report, runErr = runner.ArchiveMany(runCtx, []string{job.URL}, options)
	}
	cancel()
	heartbeatErr := <-heartbeatDone
	eventMu.Lock()
	err := errors.Join(factoryErr, runErr, progressErr)
	eventMu.Unlock()
	return d.finishProcess(ctx, job, report, heartbeatErr, err, factoryErr, runErr, progressErr)
}

func (d *Dispatcher) waitBeforeJob(ctx context.Context, rawURL string, shouldPause bool) (time.Time, error) {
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
	cancel context.CancelFunc,
	heartbeatDone <-chan error,
	until time.Time,
	cause error,
) error {
	cancel()
	heartbeatErr := <-heartbeatDone
	if errors.Is(heartbeatErr, domain.ErrJobLeaseLost) {
		return nil
	}
	if heartbeatErr != nil {
		return fmt.Errorf("renew job lease: %w", heartbeatErr)
	}
	if ctx.Err() != nil {
		return d.releaseCancelled(ctx, job)
	}
	if until.IsZero() {
		until = d.now().Add(d.pollInterval())
	} else {
		job.ErrorKind = "bot_check"
		job.ErrorMessage = "site requests are paused"
	}
	err := d.deferJob(ctx, job, until)
	if errors.Is(err, domain.ErrJobLeaseLost) {
		err = nil
	}
	return errors.Join(cause, err)
}

func (d *Dispatcher) finishProcess(
	ctx context.Context,
	job domain.Job,
	report Report,
	heartbeatErr error,
	combinedErr error,
	factoryErr error,
	runErr error,
	progressErr error,
) error {
	if errors.Is(heartbeatErr, domain.ErrJobLeaseLost) {
		return nil
	}
	if heartbeatErr != nil {
		return fmt.Errorf("renew job lease: %w", heartbeatErr)
	}
	if ctx.Err() != nil {
		if factoryErr == nil && runErr == nil && progressErr == nil {
			return d.finishShutdownResult(ctx, job, report)
		}
		return d.releaseCancelled(ctx, job)
	}
	if errors.Is(combinedErr, domain.ErrJobLeaseLost) {
		return nil
	}
	if factoryErr != nil {
		return d.finish(ctx, job, Result{URL: job.URL, Status: StatusFailed, Err: factoryErr})
	}
	if progressErr != nil {
		return d.finish(ctx, job, Result{URL: job.URL, Status: StatusFailed, Err: progressErr})
	}
	if runErr != nil {
		return d.finish(ctx, job, Result{URL: job.URL, Status: StatusFailed, Err: runErr})
	}
	result, err := oneResult(job.URL, report)
	if err != nil {
		return d.finish(ctx, job, Result{URL: job.URL, Status: StatusFailed, Err: err})
	}
	return d.finish(ctx, job, result)
}

func (d *Dispatcher) finishShutdownResult(
	ctx context.Context,
	job domain.Job,
	report Report,
) error {
	result, err := oneResult(job.URL, report)
	if err != nil {
		result = Result{URL: job.URL, Status: StatusFailed, Err: err}
	}
	finalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownPersistTimeout)
	defer cancel()
	return d.finish(finalCtx, job, result)
}

func (d *Dispatcher) startHeartbeat(
	ctx context.Context,
	cancel context.CancelFunc,
	job domain.Job,
) <-chan error {
	done := make(chan error, 1)
	interval := d.heartbeatInterval()
	if interval <= 0 {
		done <- nil
		return done
	}
	go func() {
		defer close(done)
		for {
			if err := d.wait(ctx, interval); err != nil {
				if ctx.Err() != nil {
					done <- nil
					return
				}
				done <- err
				cancel()
				return
			}
			err := d.Store.Heartbeat(ctx, job.ID, job.LeaseOwner, d.leaseTTL())
			if err != nil {
				if ctx.Err() != nil {
					done <- nil
					return
				}
				done <- fmt.Errorf("job %s: %w", job.ID, err)
				cancel()
				return
			}
		}
	}()
	return done
}

func (d *Dispatcher) recordProgress(ctx context.Context, job *domain.Job, event Event) error {
	if event.LiveCoverageSet {
		job.LiveFromStart = event.LiveFromStart
		job.FirstCapturedAt = event.FirstCapturedAt
	}
	state, ok := progressState(event.Kind)
	if !ok {
		if event.LiveCoverageSet {
			return d.Store.Update(ctx, *job)
		}
		return nil
	}
	previousState := job.State
	job.State = state
	if event.Identifier != "" {
		job.Identifier = event.Identifier
	}
	var notifyErr error
	if d.Notifier != nil {
		notifyErr = d.Notifier.Progress(ctx, job)
	}
	updateErr := d.Store.Update(ctx, *job)
	if notifyErr != nil {
		d.logNotificationError(job.ID, notifyErr)
	}
	if updateErr == nil && previousState != state {
		d.logJobState(*job, state)
	}
	return updateErr
}

func (d *Dispatcher) finish(ctx context.Context, job domain.Job, result Result) error {
	job.Identifier = first(result.Identifier, job.Identifier)
	job.ItemURL = first(result.ItemURL, job.ItemURL)
	job.ErrorKind = jobErrorKind(result.Err)
	job.ErrorMessage = safeJobError(job, result.Err, d.RuntimeFetch)

	switch {
	case result.Status == StatusPlanned:
		job.State = domain.JobBlocked
		job.ErrorKind = "dry_run_plan"
		job.ErrorMessage = "dry run completed; queued plans are not saved"
		return d.complete(ctx, &job)
	case result.Status == StatusDone:
		job.State = domain.JobDone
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
		return d.handleBotCheck(ctx, job)
	case result.Status == StatusBlocked:
		job.State = domain.JobBlocked
		return d.complete(ctx, &job)
	case result.Status == StatusFailed && result.Err == nil:
		result.Err = errors.New("archive failed without a reason")
		job.ErrorKind = jobErrorKind(result.Err)
		job.ErrorMessage = safeJobError(job, result.Err, d.RuntimeFetch)
	}

	if job.Attempts >= d.maxAttempts() {
		job.State = domain.JobFailed
		return d.complete(ctx, &job)
	}
	return d.retry(ctx, job)
}

func (d *Dispatcher) finishDataCap(ctx context.Context, job domain.Job, cause error) error {
	var retry *dataCapRetryError
	if errors.As(cause, &retry) && !retry.retryAt.IsZero() {
		retryAt := retry.retryAt
		now := d.now()
		if !retryAt.After(now) {
			retryAt = now.Add(d.pollInterval())
		}
		return d.deferJob(ctx, job, retryAt)
	}
	job.State = domain.JobBlocked
	return d.complete(ctx, &job)
}

func blockedConfiguredMembersOnly(job domain.Job, result Result) bool {
	return result.Status == StatusSkipped && errors.Is(result.Err, domain.ErrMembersOnly) &&
		job.Options.IncludeMembersOnly
}

func (d *Dispatcher) handleBotCheck(ctx context.Context, job domain.Job) error {
	until := d.botCheckRetryAt(job.Attempts)
	if job.Attempts >= d.maxAttempts() {
		job.State = domain.JobBlocked
		d.pauseSite(ctx, job.URL, until)
		return d.complete(ctx, &job)
	}
	if job.Attempts == 1 {
		job.Options.Fetch.SleepRequests = slowerRequestSleep(job.Options.Fetch.SleepRequests)
	} else if d.Recovery != nil {
		options, changed, err := d.Recovery.Prepare(ctx, job)
		if err != nil {
			d.pauseSite(ctx, job.URL, until)
			failErr := d.failAt(ctx, job, until)
			return errors.Join(fmt.Errorf("prepare bot-check recovery: %w", err), failErr)
		}
		if changed {
			job.Options = options.Durable()
		}
	}
	d.pauseSite(ctx, job.URL, until)
	return d.failAt(ctx, job, until)
}

func (d *Dispatcher) retry(ctx context.Context, job domain.Job) error {
	return d.failAt(ctx, job, d.retryAt(job.Attempts))
}

func (d *Dispatcher) failAt(ctx context.Context, job domain.Job, retryAt time.Time) error {
	if err := d.Store.Fail(ctx, job, retryAt); err != nil {
		return err
	}
	d.logJobState(job, domain.JobQueued)
	return nil
}

func (d *Dispatcher) deferJob(ctx context.Context, job domain.Job, notBefore time.Time) error {
	if err := d.Store.Defer(ctx, job, notBefore); err != nil {
		return err
	}
	d.logJobState(job, domain.JobQueued)
	return nil
}

func (d *Dispatcher) complete(ctx context.Context, job *domain.Job) error {
	if err := d.Store.Complete(ctx, *job); err != nil {
		return fmt.Errorf("complete job: %w", err)
	}
	d.logJobState(*job, job.State)
	if d.Notifier != nil {
		if err := d.Notifier.Complete(ctx, job); err != nil {
			d.logNotificationError(job.ID, err)
		}
	}
	return nil
}

func (d *Dispatcher) logNotificationError(jobID string, err error) {
	if d.Logger != nil {
		d.Logger.Warn(
			"job notification failed",
			"job_id", jobID,
			"error_type", fmt.Sprintf("%T", err),
		)
	}
}

func (d *Dispatcher) logJobState(job domain.Job, state domain.JobState) {
	if d.Logger == nil {
		return
	}
	site := "unknown"
	parsed, err := url.Parse(job.URL)
	if err == nil && parsed.Hostname() != "" {
		site = strings.ToLower(parsed.Hostname())
	}
	d.Logger.Info(
		"job state changed",
		"job_id", job.ID,
		"state", state,
		"site", site,
		"identifier", job.Identifier,
	)
}

func (d *Dispatcher) logJobFailure(job domain.Job, err error) {
	if d.Logger == nil {
		return
	}
	site := "unknown"
	parsed, parseErr := url.Parse(job.URL)
	if parseErr == nil && parsed.Hostname() != "" {
		site = strings.ToLower(parsed.Hostname())
	}
	d.Logger.Warn(
		"job processing failed",
		"job_id", job.ID,
		"site", site,
		"identifier", job.Identifier,
		"error_type", fmt.Sprintf("%T", err),
	)
}

func (d *Dispatcher) releaseCancelled(ctx context.Context, job domain.Job) error {
	now := d.now()
	job.ErrorKind = "cancelled"
	job.ErrorMessage = context.Canceled.Error()
	job.State = domain.JobQueued
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownPersistTimeout)
	defer cancel()
	if err := d.Store.Defer(releaseCtx, job, now); err != nil {
		if errors.Is(err, domain.ErrJobLeaseLost) {
			return nil
		}
		return fmt.Errorf("release cancelled job: %w", err)
	}
	d.logJobState(job, domain.JobQueued)
	return nil
}

func (d *Dispatcher) retryAt(attempt int) time.Time {
	return d.now().Add(d.backoff(attempt))
}

func (d *Dispatcher) botCheckRetryAt(attempt int) time.Time {
	delay := defaultSiteCooldown
	for i := 1; i < attempt && delay < maxSiteCooldown; i++ {
		if delay > maxSiteCooldown/2 {
			delay = maxSiteCooldown
		} else {
			delay *= 2
		}
	}
	return d.now().Add(min(delay+d.jitter(delay), maxSiteCooldown))
}

func (d *Dispatcher) backoff(attempt int) time.Duration {
	base, maximum := d.backoffBase(), d.backoffMax()
	delay := base
	for i := 1; i < attempt && delay < maximum; i++ {
		if delay > maximum/2 {
			delay = maximum
		} else {
			delay *= 2
		}
	}
	return delay + d.jitter(base)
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

func (d *Dispatcher) pauseSite(ctx context.Context, raw string, until time.Time) {
	key := siteKey(raw)
	d.cacheSitePause(key, until)
	if store, ok := d.Store.(siteCooldownStore); ok {
		if err := store.PauseSite(ctx, key, until); err != nil && d.Logger != nil {
			d.Logger.Warn("site cooldown persistence failed", "site", key, "error_type", fmt.Sprintf("%T", err))
		}
	}
}

func (d *Dispatcher) cacheSitePause(key string, until time.Time) {
	if d.Cooldown != nil {
		d.Cooldown.pause(key, until)
	} else {
		d.siteMu.Lock()
		if d.sitePaused == nil {
			d.sitePaused = make(map[string]time.Time)
		}
		if current := d.sitePaused[key]; until.After(current) {
			d.sitePaused[key] = until
		}
		d.siteMu.Unlock()
	}
}

func (d *Dispatcher) pausedUntil(raw string) (time.Time, bool) {
	if d.Cooldown != nil {
		return d.Cooldown.paused(siteKey(raw))
	}
	d.siteMu.Lock()
	defer d.siteMu.Unlock()
	until, ok := d.sitePaused[siteKey(raw)]
	return until, ok
}

func (d *Dispatcher) durablePausedUntil(
	ctx context.Context,
	raw string,
) (time.Time, bool, error) {
	until, ok := d.pausedUntil(raw)
	if ok && until.After(d.now()) {
		return until, true, nil
	}
	store, ok := d.Store.(siteCooldownStore)
	if !ok {
		return time.Time{}, false, nil
	}
	until, ok, err := store.PausedUntil(ctx, siteKey(raw))
	if err != nil || !ok {
		return until, ok, err
	}
	d.cacheSitePause(siteKey(raw), until)
	return until, true, nil
}

func (c *SiteCooldown) pause(site string, until time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.until == nil {
		c.until = make(map[string]time.Time)
	}
	if current := c.until[site]; until.After(current) {
		c.until[site] = until
	}
}

func (c *SiteCooldown) paused(site string) (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.until[site]
	return until, ok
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
		Collection:         snapshot.Collection,
		Fetch:              snapshot.Fetch,
		DryRun:             snapshot.DryRun,
		Meta:               snapshot.Meta,
		FillIncomplete:     snapshot.FillIncomplete,
		IncludeMembersOnly: snapshot.IncludeMembersOnly,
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

func siteKey(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Hostname() != "" {
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		switch host {
		case "youtu.be", "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
			return "youtube.com"
		}
		labels := strings.Split(host, ".")
		if len(labels) <= 2 {
			return host
		}
		multiLabel := map[string]bool{
			"co.uk": true, "org.uk": true, "com.au": true,
			"co.jp": true, "co.nz": true, "com.br": true,
		}
		if multiLabel[strings.Join(labels[len(labels)-2:], ".")] && len(labels) >= 3 {
			return strings.Join(labels[len(labels)-3:], ".")
		}
		return strings.Join(labels[len(labels)-2:], ".")
	}
	return raw
}

func jobErrorKind(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, domain.ErrAlreadyArchived):
		return "already_archived"
	case errors.Is(err, domain.ErrBotCheck):
		return "bot_check"
	case errors.Is(err, domain.ErrAgeRestricted):
		return "age_restricted"
	case errors.Is(err, domain.ErrAccessUnverified):
		return "access_unverified"
	case errors.Is(err, domain.ErrMembersOnly):
		return "members_only"
	case errors.Is(err, domain.ErrUnavailable):
		return "unavailable"
	case errors.Is(err, domain.ErrNeedsSpace):
		return "needs_space"
	case errors.Is(err, domain.ErrDataCap):
		return "data_cap"
	default:
		return jobTransferErrorKind(err)
	}
}

func jobTransferErrorKind(err error) string {
	switch {
	case errors.Is(err, domain.ErrIncompleteDownload):
		return "incomplete_download"
	case errors.Is(err, domain.ErrIncompleteItem):
		return "incomplete_item"
	case errors.Is(err, domain.ErrItemOwnershipUnverified):
		return "item_ownership_unverified"
	case errors.Is(err, domain.ErrInvalidInfo):
		return "invalid_info"
	case errors.Is(err, domain.ErrUnsupportedURL):
		return "unsupported_url"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	default:
		return "unknown"
	}
}

func safeJobError(job domain.Job, err error, runtimeFetch ...domain.FetchOptions) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	for _, secret := range jobSecrets(job.Options.Fetch) {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "****")
		}
	}
	for _, fetch := range runtimeFetch {
		for _, secret := range jobSecrets(fetch) {
			if secret != "" {
				message = strings.ReplaceAll(message, secret, "****")
			}
		}
	}
	message = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == '\r' || (r < 0x20) || (r >= 0x7f && r <= 0x9f) {
			return ' '
		}
		return r
	}, message)
	message = strings.Join(strings.Fields(message), " ")
	const limit = 2000
	runes := []rune(message)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return message
}

func jobSecrets(fetch domain.FetchOptions) []string {
	secrets := []string{fetch.Proxy, fetch.CookiesFile}
	u, err := url.Parse(fetch.Proxy)
	if err != nil || u.User == nil {
		return secrets
	}
	userinfo := u.User.String()
	secrets = append(secrets, userinfo, u.User.Username())
	if password, ok := u.User.Password(); ok {
		secrets = append(secrets, password)
	}
	return secrets
}

func first(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}
