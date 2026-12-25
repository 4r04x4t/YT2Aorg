package app

import (
	"context"
	"errors"
	"sync"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// jobRun is what one execution of a runner left behind.
type jobRun struct {
	report      Report
	err         error
	progressErr error
	// stored, when set, is called after the outcome of a finished job is stored.
	stored func(context.Context)
}

// outcomeKeeper is implemented by a runner that keeps what it needs to repeat the
// end of a job until the job store has the outcome.
type outcomeKeeper interface {
	OutcomeStored(ctx context.Context)
}

func (d *Dispatcher) execute(ctx context.Context, stop context.CancelCauseFunc, job *domain.Job) jobRun {
	return d.withRunner(ctx, stop, job, func(ctx context.Context, runner ArchiveJobRunner, options Options) (Report, error) {
		return runner.ArchiveMany(ctx, []string{job.URL}, options)
	})
}

// archiveFirst is implemented by a runner that can finish a job without any
// request to the site of the video; see Archiver.Settled.
type archiveFirst interface {
	Settled(ctx context.Context, url string, opts Options) (Report, bool)
}

// settle ends a job for which archive.org alone knows the outcome, or which cannot
// run because the disk is still full. It comes before the pause between two videos
// and works while the site is paused. The runner of
// live jobs does not offer it.
func (d *Dispatcher) settle(ctx context.Context, stop context.CancelCauseFunc, job *domain.Job) (run jobRun, settled bool) {
	_, known := KnownLink(job.URL)
	if !known && !hasItem(*job) && !d.queueHold().waitsFor(diskFullKind) {
		return jobRun{}, false
	}
	run = d.withRunner(ctx, stop, job, func(ctx context.Context, runner ArchiveJobRunner, options Options) (report Report, _ error) {
		if first, ok := runner.(archiveFirst); ok {
			report, settled = first.Settled(ctx, job.URL, options)
		}
		return report, nil
	})
	return run, settled && run.progressErr == nil
}

// withRunner calls use with the job's runner and options and collects what it
// left behind.
func (d *Dispatcher) withRunner(
	ctx context.Context, stop context.CancelCauseFunc, job *domain.Job,
	use func(context.Context, ArchiveJobRunner, Options) (Report, error),
) jobRun {
	var (
		run     jobRun
		eventMu sync.Mutex
	)
	record := func(change func() error) error {
		eventMu.Lock()
		defer eventMu.Unlock()
		err := change()
		if err != nil {
			run.progressErr = errors.Join(run.progressErr, err)
			stop(nil)
		}
		return err
	}
	onEvent := func(event Event) {
		_ = record(func() error { return d.recordProgress(ctx, job, event) })
	}
	visit := d.visitFor(*job)
	if job.Options.Fetch.Route == nil {
		job.Options.Fetch.Route = domain.NewRouteTicket() // for this run only; it is never stored
	}
	runner, err := d.RunnerFactory(ctx, *job, onEvent)
	if err == nil && runner == nil {
		err = errors.New("dispatcher runner factory returned nil")
	}
	if keeper, ok := runner.(outcomeKeeper); ok {
		run.stored = keeper.OutcomeStored
	}
	var report Report
	if err == nil {
		beginJournal(job)
		options := jobOptions(job.Options)
		options.Fetch.Proxy = d.RuntimeFetch.Proxy
		options.Fetch.CookiesFile = d.RuntimeFetch.CookiesFile
		options.Visit = visit
		options.UnverifiedItemIdentifier = unverifiedItem(*job)
		options.Proof = d.uploadProof(*job, func(ctx context.Context, journal domain.UploadJournal) error {
			return record(func() error {
				if journal.Identifier != "" {
					journal.Missing = safeJobError(*job, errors.New(journal.Missing), d.RuntimeFetch)
					if movedOn(job.Options.Upload, journal) {
						job.Attempts = 0 // stored now, so that it also counts after a crash
					}
					job.Options.Upload = &journal
				} else if job.Options.Upload != nil && job.Options.Upload.Identifier == "" {
					job.Options.Upload = nil // see beginJournal
				}
				return d.saveProgress(ctx, *job)
			})
		})
		options.KeepAs = job.ID
		options.LastAttempt = func() bool { // asked at the end: an upload that moved on begins a new series
			eventMu.Lock()
			defer eventMu.Unlock()
			return job.Attempts >= d.maxAttempts()
		}
		options.OnEvent = onEvent
		report, err = use(ctx, runner, options)
	}
	eventMu.Lock()
	defer eventMu.Unlock()
	rememberVisit(job, visit)
	run.report, run.err = report, err
	return run
}
