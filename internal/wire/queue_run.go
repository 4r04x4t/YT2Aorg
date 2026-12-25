package wire

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/queuebackup"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// queueRunner is the queue of `yt2aorg jobs run`.
type queueRunner struct {
	store savedStore
	// archiver is for the list and the jobs, planner for plans. A plan needs no
	// access keys.
	archiver *sharedArchiver
	planner  func(context.Context) (*app.Archiver, error)
	access   *access.Guard
	gate     app.LinkGate
	run      app.QueueRun
	// downloaded returns the jobs whose video is on the disk.
	downloaded func() []string
	// tidy looks at what earlier runs left: jobs that wait for a data cap that has room
	// by now, and files in the work directory.
	tidy func(context.Context)
	// lost ends when another session goes on with the copy of this queue, and end
	// ends everything that works for this runner.
	lost context.Context
	end  context.CancelFunc
}

// newQueueRun opens the queue and builds the one worker that empties it.
func (w *wiring) newQueueRun(
	ctx context.Context, cfg config.Config, paths config.Paths, options cli.QueueRunOptions,
) (_ cli.QueueRunner, err error) {
	// Every change of a job is on the screen already.
	if cfg.Log.Level == "info" {
		cfg.Log.Level = "warn"
	}
	logger, err := w.serverLogger(cfg)
	if err != nil {
		return nil, err
	}
	// One complete video after another, whatever the server is set to.
	cfg.Threads.Downloads = 1
	routes, err := w.siteRoutes(cfg, paths)
	if err != nil {
		return nil, err
	}
	store, err := w.openJobs(ctx, cfg, paths)
	if err != nil {
		return nil, err
	}
	lost, lose := context.WithCancelCause(context.Background())
	working, end := context.WithCancel(lost)
	saved := savedStore{Store: store, copies: &queueCopies{onProblem: options.OnProblem, lose: lose}}
	defer func() {
		if err != nil {
			end()
			err = errors.Join(err, store.Close())
		}
	}()
	if options.Backup != "" {
		if err := w.openBackup(ctx, cfg, paths, options.Backup, saved); err != nil {
			return nil, err
		}
		go saved.copies.backup.KeepWorking(working, lose)
	}
	parts, err := w.newAccessParts(cfg, paths, store, func(err error) { logger.Warn("login session", "error", err) })
	if err != nil {
		return nil, err
	}
	shared := &sharedArchiver{w: w, cfg: cfg, paths: paths, segments: store, logger: logger, access: parts}
	onEvent := func(event app.Event) {
		if options.OnStep != nil {
			options.OnStep(app.QueueStep{Event: event})
		}
	}
	worker, kept, err := shared.queueWorker(saved, func(wait time.Duration) {
		onEvent(app.Event{Kind: app.EventPausing, Wait: wait})
	})
	if err != nil {
		return nil, err
	}
	onWait := func(next domain.Job, until time.Time) {
		if options.OnWait != nil {
			options.OnWait(next, until.Sub(w.now()))
		}
	}
	return &queueRunner{
		store: saved, archiver: shared, access: parts.guard, lost: lost, end: end, downloaded: kept.Ready,
		planner: func(ctx context.Context) (*app.Archiver, error) {
			archiver, err := w.newArchiver(ctx, cfg, paths, false, logYtDlpWarning(shared.log()))
			if err != nil {
				return nil, err
			}
			parts.attach(archiver)
			return archiver, nil
		},
		tidy: func(ctx context.Context) {
			if _, err := app.WakeDataCapJobs(ctx, store, dataBudget(cfg, paths), w.now().UTC()); err != nil {
				logger.Warn("jobs that wait for the data cap stay as they are", "error", err)
			}
			w.showLeftovers(cfg, paths, onEvent)
			if err := kept.Sweep(ctx); err != nil {
				kept.OnErr(err)
			}
		},
		gate: app.LinkGate{Store: store, Routes: routes, MaxWait: options.MaxWait, Now: w.now, OnWait: func(until time.Time) {
			onWait(domain.Job{State: domain.JobQueued, ErrorKind: "bot_check"}, until)
		}},
		run: app.QueueRun{Store: saved, Dispatcher: worker, MaxWait: options.MaxWait,
			OnStep: options.OnStep, OnOutcome: options.OnOutcome, OnWait: onWait},
	}, nil
}

// queueWorker returns the one dispatcher that empties the queue, with the same rules,
// pauses and holds as those of the server, and the downloads that it keeps for another
// attempt.
func (s *sharedArchiver) queueWorker(store savedStore, onPause func(time.Duration)) (*app.Dispatcher, app.KeptDownloads, error) {
	archived, err := s.w.archivedVideos()
	if err != nil {
		return nil, app.KeptDownloads{}, err
	}
	routes, err := s.w.siteRoutes(s.cfg, s.paths)
	if err != nil {
		return nil, app.KeptDownloads{}, err
	}
	kept, err := s.w.keptDownloads(s.cfg, s.paths, store, s.log())
	if err != nil {
		return nil, app.KeptDownloads{}, err
	}
	dispatchers, err := newDispatchers(s.cfg, dispatcherParts{
		store: store, runner: s.runner, cooldown: &app.SiteCooldown{}, pacer: &app.SitePacer{}, running: &app.RunningJobs{}, routes: routes,
		access: s.access.guard, archived: archived, downloaded: kept.Ready, logger: s.logger, onPause: onPause,
	})
	if err != nil {
		return nil, app.KeptDownloads{}, err
	}
	return dispatchers[0], kept, nil
}

// openBackup begins the work with the copy of the queue in dir.
func (w *wiring) openBackup(ctx context.Context, cfg config.Config, paths config.Paths, dir string, saved savedStore) error {
	drive, _, err := w.queueDrive(cfg, paths, dir)
	if err != nil {
		return err
	}
	saved.copies.backup, err = drive.Open(ctx, saved.Snapshot)
	if err != nil && !errors.Is(err, domain.ErrQueueCopyInUse) && !errors.Is(err, domain.ErrQueueCopyTakenOver) {
		err = fmt.Errorf("%w: %w", domain.ErrQueueCopyUnreachable, err)
	}
	return err
}

// Plan implements cli.QueueRunner.
func (r *queueRunner) Plan(ctx context.Context, urls []string, opts app.Options) (app.QueuePlan, error) {
	ctx, done := r.whileOurs(ctx)
	defer done()
	archiver, err := r.planner(ctx)
	if err != nil {
		return app.QueuePlan{}, err
	}
	r.asUser(&opts)
	plan, err := app.QueuePlanner{Store: r.store, Archiver: archiver, Gate: r.gate}.Plan(ctx, urls, opts)
	if err == nil && (!plan.Closed.Until.IsZero() || plan.Held.ID != "" || len(plan.Refused) > 0) {
		err = r.store.copies.save(ctx) // the next computer has to leave the site and the upload alone too
	}
	return plan, r.ours(err)
}

// Fill implements cli.QueueRunner.
func (r *queueRunner) Fill(ctx context.Context, urls []string, opts app.Options, replace bool) (app.Filled, error) {
	ctx, done := r.whileOurs(ctx)
	defer done()
	archiver, err := r.archiver.get(ctx)
	if err != nil {
		return app.Filled{}, err
	}
	r.asUser(&opts)
	filled, err := app.QueueFiller{Store: r.store, Picker: archiver, Replace: replace, Downloaded: r.downloaded, Gate: r.gate}.Fill(ctx, urls, opts)
	r.run.Closed = filled.Closed
	return filled, r.ours(err)
}

// asUser prepares a look at the list. It is made for whoever runs the command, with
// their login sessions, by the same rules as the jobs that follow, and its steps are
// shown like those of the videos.
func (r *queueRunner) asUser(opts *app.Options) {
	opts.Visit = r.access.Visit(access.Visitor{Owner: domain.OwnerOf(0)})
	videos := 0
	opts.OnEvent = func(event app.Event) {
		step := app.QueueStep{Event: event}
		if event.Kind == app.EventChecking {
			videos++
			step.Number, step.Total = videos, videos
		}
		if r.run.OnStep != nil {
			r.run.OnStep(step)
		}
	}
}

// Run implements cli.QueueRunner. The queue is copied before the first video,
// so that a list which was just added is never lost.
func (r *queueRunner) Run(ctx context.Context) (app.QueueReport, error) {
	ours, done := r.whileOurs(ctx)
	defer done()
	_ = r.store.copies.save(ours) // a session that lost the copy is stopped by whileOurs
	r.tidy(ours)
	report, err := r.run.Run(ours)
	if context.Cause(r.lost) != nil {
		report.End = app.QueueTakenOver
		return report, nil
	}
	_ = r.store.copies.save(context.WithoutCancel(ctx))
	return report, err
}

// whileOurs returns a context that also ends when another session goes on with
// the copy of the queue.
func (r *queueRunner) whileOurs(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(r.lost, func() { cancel(context.Cause(r.lost)) })
	return ctx, func() {
		stop()
		cancel(nil)
	}
}

// ours returns why the copy was lost in place of what that led to.
func (r *queueRunner) ours(err error) error {
	if cause := context.Cause(r.lost); cause != nil {
		return cause
	}
	return err
}

func (r *queueRunner) Close() error {
	r.end()
	if backup := r.store.copies.backup; backup != nil {
		// Without this note the next session only waits longer.
		_ = backup.Close(context.Background())
	}
	return r.store.Close()
}

// queueCopies writes the copies of a queue.
type queueCopies struct {
	backup    *queuebackup.Backup // nil means none
	onProblem func(error)
	// lose stops the work when another session has the copies now.
	lose context.CancelCauseFunc
	// failing is set while the copies fail, so that this is told once and not
	// for every file.
	failing atomic.Bool
}

// save copies the queue. A drive that is full or gone must not stop the
// archiving, so the only error is domain.ErrQueueCopyTakenOver.
func (c *queueCopies) save(ctx context.Context) error {
	if c.backup == nil {
		return nil
	}
	err := c.backup.Save(ctx)
	if errors.Is(err, domain.ErrQueueCopyTakenOver) {
		c.lose(err)
		return err
	}
	if err != nil && ctx.Err() != nil {
		return nil // the run is being stopped, which says nothing about the drive
	}
	if told := c.failing.Swap(err != nil); err != nil && !told && c.onProblem != nil {
		c.onProblem(err)
	}
	return nil
}

// savedStore is a job store that is copied whenever a job got somewhere: before
// each file of an upload, because the journal of what was sent is what proves
// later that an unfinished item is the job's own, and after the end of each
// attempt. When the copy belongs to another session, the change counts as failed,
// so the file is not sent.
type savedStore struct {
	*sqlstore.Store
	copies *queueCopies
}

func (s savedStore) saveAfter(ctx context.Context, err error) error {
	if err != nil {
		return err
	}
	return s.copies.save(ctx)
}

// Update implements ports.JobStore. Only an upload is worth a copy: any other
// step is simply done again.
func (s savedStore) Update(ctx context.Context, job domain.Job) error {
	err := s.Store.Update(ctx, job)
	if journal := job.Options.Upload; journal == nil || journal.Identifier == "" {
		return err
	}
	return s.saveAfter(ctx, err)
}

// Complete implements ports.JobStore.
func (s savedStore) Complete(ctx context.Context, job domain.Job) error {
	return s.saveAfter(ctx, s.Store.Complete(ctx, job))
}

// Fail implements ports.JobStore.
func (s savedStore) Fail(ctx context.Context, job domain.Job, retryAt time.Time) error {
	return s.saveAfter(ctx, s.Store.Fail(ctx, job, retryAt))
}
