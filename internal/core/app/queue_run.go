package app

import (
	"context"
	"errors"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// QueueEnd says why a run of the queue ended.
type QueueEnd string

// Reasons for the end of a run.
const (
	// QueueFinished means that no video waits any more.
	QueueFinished QueueEnd = "finished"
	// QueueWaits means that the next video may only run after a long wait, for
	// example because its site asked for a bot check.
	QueueWaits QueueEnd = "waits"
	// QueueHeld means that every video would meet the same problem of this
	// computer, such as rejected access keys.
	QueueHeld QueueEnd = "held"
	// QueueRefused means that archive.org refuses new items of this account in
	// the chosen collection.
	QueueRefused QueueEnd = "refused"
	// QueueStopped means that the run was interrupted.
	QueueStopped QueueEnd = "stopped"
	// QueueTakenOver means that another session goes on with the copy of this
	// queue, so this run stopped before it could disturb it.
	QueueTakenOver QueueEnd = "taken_over"
)

// maxStoreFailures is how often in a row the job store may fail before a run
// gives up. A server would go on trying, but here somebody waits for the end.
const maxStoreFailures = 5

// QueueReport tells what a run did. Its results are those of finished jobs.
type QueueReport struct {
	Report
	End QueueEnd
	// Problem is the error kind that held the queue up (QueueHeld).
	Problem string
	// Held names the job or item whose spam verdict holds the queue.
	Held string
	// HeldBy is that job. For an item without one it holds the item and the answer.
	HeldBy domain.Job
	// Left is what the queue still holds.
	Left domain.QueueOutlook
}

// QueueStep is a step of the video that is worked on.
type QueueStep struct {
	Event
	// Number counts the videos of this run, and Total says how many there are.
	Number, Total int
}

// QueueOutcome is what became of a job. A job whose state is queued is tried
// again at its NotBefore.
type QueueOutcome struct {
	Job    domain.Job
	Result Result
}

// QueueStore is a job store that can tell what is left to do.
type QueueStore interface {
	ports.JobStore
	Outlook(ctx context.Context) (domain.QueueOutlook, error)
}

// QueueRun works through the videos of the queue while somebody watches. It
// takes one complete video after another and ends by itself, unlike a server.
// Jobs keep what makes them safe there: leases, retries and the journal that
// finishes an interrupted upload. Live jobs are left alone, because nobody
// knows how long a stream runs.
type QueueRun struct {
	Store      QueueStore
	Dispatcher *Dispatcher
	// MaxWait is the longest pause that the run waits for. When the next video
	// may only run later, the run ends.
	MaxWait time.Duration
	// Closed are the links of now that were not opened. Until they were, the list
	// is not finished.
	Closed ClosedLinks
	// OnStep, OnOutcome and OnWait, when set, tell how it goes.
	OnStep    func(QueueStep)
	OnOutcome func(QueueOutcome)
	OnWait    func(next domain.Job, until time.Time)

	report   QueueReport
	seen     *seenRun
	left     int
	failures int
	// madeRoom says that the latest job is done, so its files are deleted.
	madeRoom bool
}

// seenRun is what the runner of the latest job reported.
type seenRun struct {
	job domain.Job
	run jobRun
}

// Run works until the queue has nothing more to do. The error is that of the job
// store; everything else is in the report.
func (q *QueueRun) Run(ctx context.Context) (QueueReport, error) {
	q.Dispatcher.Store = q.Store
	q.Dispatcher.Kinds = []domain.JobKind{domain.JobVideo}
	q.Dispatcher.RunnerFactory = q.watch(q.Dispatcher.RunnerFactory)
	var err error
	for q.report.End == "" && err == nil {
		err = q.next(ctx)
	}
	// The report is worth most after a stop, when ctx is over.
	ctx, cancel := outcomeContext(ctx)
	defer cancel()
	left, leftErr := q.Store.Outlook(ctx)
	if !q.Closed.Until.IsZero() && (left.NextAt.IsZero() || q.Closed.Until.Before(left.NextAt)) {
		left.Next, left.NextAt = domain.Job{ErrorKind: pausedKind}, q.Closed.Until
	}
	q.report.Left = left
	return q.report, errors.Join(err, leftErr)
}

// next runs one job, or waits for one, or sets the reason to end.
func (q *QueueRun) next(ctx context.Context) error {
	q.seen = nil
	outlook, err := q.Store.Outlook(ctx)
	handled := false
	if err == nil && outlook.SpamHold != "" && ctx.Err() == nil {
		q.report.End, q.report.Problem, q.report.Held = QueueHeld, ArchiveSpamKind, outlook.SpamHold
		q.report.HeldBy, err = holder(ctx, q.Store, outlook.SpamHold)
		return err
	}
	if err == nil {
		q.left = outlook.Videos
		handled, err = q.Dispatcher.DispatchNext(ctx)
	}
	refused := false
	if q.seen != nil {
		refused = q.settle(ctx, *q.seen)
	}
	problem := q.Dispatcher.queueHold().State()
	if problem == diskFullKind && q.goesOnWithFullDisk(ctx, handled) {
		problem, handled = "", true
	}
	switch {
	case ctx.Err() != nil:
		q.report.End = QueueStopped
	case err != nil:
		return q.tolerate(ctx, err)
	case problem != "":
		q.report.End, q.report.Problem = QueueHeld, problem
	case refused:
		q.report.End = QueueRefused
	case !handled:
		q.wait(ctx)
	}
	q.failures = 0
	return nil
}

// goesOnWithFullDisk reports whether a full disk is no reason to end yet. A video that
// is on the disk already may still go, which makes room. When one did, the others get
// another try after the pause of the hold.
func (q *QueueRun) goesOnWithFullDisk(ctx context.Context, handled bool) bool {
	if handled || !q.madeRoom {
		return handled
	}
	q.madeRoom = false
	_ = q.Dispatcher.wait(ctx, diskFullPause) // the next look notices a stop
	return true
}

// tolerate pauses after a failure of the job store, which may be busy, and
// returns err when it goes on.
func (q *QueueRun) tolerate(ctx context.Context, err error) error {
	q.failures++
	if q.failures >= maxStoreFailures {
		return err
	}
	pause := doubled(q.Dispatcher.pollInterval(), leaseRetryMax, q.failures)
	q.Dispatcher.logStoreFailure("job queue unavailable; retrying", err, "retry_in", pause.String())
	_ = q.Dispatcher.wait(ctx, pause) // the next look notices a stop
	return nil
}

// wait pauses until the next job is due, or ends the run.
func (q *QueueRun) wait(ctx context.Context) {
	outlook, err := q.Store.Outlook(ctx)
	if err != nil {
		return // the next look reports it
	}
	pause := outlook.NextAt.Sub(q.Dispatcher.now())
	switch {
	case outlook.NextAt.IsZero() && !q.Closed.Until.IsZero():
		q.report.End = QueueWaits
	case outlook.NextAt.IsZero():
		q.report.End = QueueFinished
	case pause > 0 && outlook.Next.ErrorKind == archiveAccessKind:
		q.report.End = QueueRefused
	case pause > q.MaxWait, pause > 0 && awaitsStream(outlook.Next):
		q.report.End = QueueWaits
	default:
		if q.OnWait != nil && pause > 0 {
			q.OnWait(outlook.Next, outlook.NextAt)
		}
		_ = q.Dispatcher.wait(ctx, max(pause, q.Dispatcher.pollInterval()))
	}
}

// awaitsStream reports a job whose video is a stream that has not ended. Nobody
// knows how long that takes, so a run does not wait for it.
func awaitsStream(job domain.Job) bool {
	return job.State == domain.JobQueued && (job.ErrorKind == liveNotFinishedKind || job.ErrorKind == streamNotStartedKind)
}

// settle reports what became of a job. It returns true when archive.org refuses
// new items and nothing in this run speaks for a fault of that one video.
func (q *QueueRun) settle(ctx context.Context, seen seenRun) (refused bool) {
	ctx, cancel := outcomeContext(ctx)
	defer cancel()
	job, err := q.Store.Get(ctx, seen.job.ID)
	if err != nil {
		return false // the next look reports it
	}
	q.madeRoom = job.State == domain.JobDone
	result := seen.run.result(job.URL)
	switch job.State {
	case domain.JobQueued:
		if errors.Is(result.Err, context.Canceled) {
			return false // the stop is no news about the video
		}
	case domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobNeedsSession, domain.JobCancelled:
		q.report.Results = append(q.report.Results, result)
	default:
		return false // another worker has it now
	}
	if q.OnOutcome != nil {
		q.OnOutcome(QueueOutcome{Job: job, Result: result})
	}
	return errors.Is(result.Err, errCreateRefused) && q.report.Count(StatusDone) == 0
}

// watch returns factory with runners whose steps and results are noted.
func (q *QueueRun) watch(factory JobRunnerFactory) JobRunnerFactory {
	return func(ctx context.Context, job domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
		runner, err := factory(ctx, job, onEvent)
		if err != nil || runner == nil {
			q.seen = &seenRun{job: job, run: jobRun{err: err}}
			return nil, err
		}
		return watchedRunner{runner: runner, queue: q, job: job}, nil
	}
}

type watchedRunner struct {
	runner ArchiveJobRunner
	queue  *QueueRun
	job    domain.Job
}

func (r watchedRunner) ArchiveMany(ctx context.Context, urls []string, opts Options) (Report, error) {
	report, err := r.runner.ArchiveMany(ctx, urls, r.watch(opts))
	r.queue.seen = &seenRun{job: r.job, run: jobRun{report: report, err: err}}
	return report, err
}

// Settled implements archiveFirst: what archive.org alone can decide needs no
// request to the site, also in a run of the queue.
func (r watchedRunner) Settled(ctx context.Context, url string, opts Options) (Report, bool) {
	first, ok := r.runner.(archiveFirst)
	if !ok {
		return Report{}, false
	}
	report, settled := first.Settled(ctx, url, r.watch(opts))
	if settled {
		r.queue.seen = &seenRun{job: r.job, run: jobRun{report: report}}
	}
	return report, settled
}

// watch returns opts with an OnEvent that also tells the queue.
func (r watchedRunner) watch(opts Options) Options {
	q := r.queue
	number := len(q.report.Results) + 1
	total := max(len(q.report.Results)+q.left, number)
	forward := opts.OnEvent
	opts.OnEvent = func(event Event) {
		if forward != nil {
			forward(event)
		}
		if q.OnStep != nil {
			q.OnStep(QueueStep{Event: event, Number: number, Total: total})
		}
	}
	return opts
}
