package app

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var (
	// ErrJobNotRetryable reports a job that runs, waits or is done.
	ErrJobNotRetryable = errors.New("the job cannot be retried in this state")
	// ErrJobNotCancellable reports a job that already ended.
	ErrJobNotCancellable = errors.New("the job has already ended")
)

// JobQuery selects a page of jobs.
type JobQuery struct {
	States []domain.JobState
	// Text is a part of the link or the job ID.
	Text string
	// LastEnded puts the jobs that ended last first, instead of those that were
	// added last.
	LastEnded bool
	// NextFirst puts the running jobs first, and then those that wait in the order in
	// which they will run.
	NextFirst     bool
	Limit, Offset int
}

// JobDesk is how people see and control jobs. It applies the ownership rule:
// a job of somebody else does not exist for a user.
type JobDesk struct {
	Store  ports.JobStore
	Intake *Intake
	// OnCancel, when set, is told about every job that was cancelled here.
	OnCancel func(context.Context, domain.Job)
	// Repair returns the command that solves a problem on this server, or "".
	Repair func(job domain.Job, problem string) string
	// Idle, when set, reports that no worker runs, because the setup is not
	// complete.
	Idle func() bool
}

// shown returns job as it is in truth. An active state without a valid lease is
// only what a run left behind that ended without a word, for example when the
// computer lost power: the job waits for a worker.
func (d *JobDesk) shown(job domain.Job) domain.Job {
	if !slices.Contains(ActiveStates(), job.State) {
		return job
	}
	expired := !job.LeaseExpires.IsZero() && !d.now().Before(job.LeaseExpires)
	if expired || d.Idle != nil && d.Idle() {
		job.State = domain.JobQueued
	}
	return job
}

// running returns the newest jobs that a worker has.
func (d *JobDesk) running(ctx context.Context, actor Actor, limit int) ([]domain.Job, error) {
	jobs, _, err := d.List(ctx, actor, JobQuery{States: ActiveStates(), Limit: limit})
	return slices.DeleteFunc(jobs, func(job domain.Job) bool { return job.State == domain.JobQueued }), err
}

// Get returns a job the actor may see.
func (d *JobDesk) Get(ctx context.Context, actor Actor, id string) (domain.Job, error) {
	if err := actor.check(); err != nil {
		return domain.Job{}, err
	}
	job, err := d.Store.Get(ctx, id)
	if err != nil {
		return domain.Job{}, err
	}
	if !actor.MayManage(job.UserID) {
		return domain.Job{}, domain.ErrJobNotFound
	}
	return d.shown(job), nil
}

// List returns the newest jobs of a query; more tells that there are others.
func (d *JobDesk) List(ctx context.Context, actor Actor, query JobQuery) (jobs []domain.Job, more bool, err error) {
	if err := actor.check(); err != nil {
		return nil, false, err
	}
	filter := domain.JobFilter{States: query.States, Query: query.Text, LastEnded: query.LastEnded}
	if !actor.Admin() {
		filter.UserID = actor.UserID()
	}
	jobs, err = d.Store.List(ctx, filter, domain.JobPage{
		Limit: oneMore(query.Limit), Offset: query.Offset, NextFirst: query.NextFirst,
	})
	if err != nil {
		return nil, false, err
	}
	for at := range jobs {
		jobs[at] = d.shown(jobs[at])
	}
	if len(jobs) > query.Limit {
		return jobs[:query.Limit], true, nil
	}
	return jobs, false, nil
}

// UnfinishedLinks returns the links of all jobs that have not ended and that the actor
// may see.
func (d *JobDesk) UnfinishedLinks(ctx context.Context, actor Actor) ([]string, error) {
	if err := actor.check(); err != nil {
		return nil, err
	}
	urls, err := d.Intake.unfinishedURLs(ctx, 0, func(job domain.Job) bool { return actor.MayManage(job.UserID) })
	return slices.Collect(maps.Keys(urls)), err
}

// maxStorePage is the largest page the stores return.
const maxStorePage = 200

// oneMore is the size of a page that also tells whether another one follows.
func oneMore(limit int) int { return min(limit+1, maxStorePage) }

// CanRetry reports whether a job can be queued again. Of the jobs that wait, only the
// ones that the data cap holds back have anything to gain from it.
func CanRetry(job domain.Job) bool {
	switch job.State {
	case domain.JobFailed, domain.JobBlocked, domain.JobNeedsSession, domain.JobCancelled:
		return true
	default:
		return job.State == domain.JobQueued && job.ErrorKind == "data_cap"
	}
}

// CanCancel reports whether a job in this state can still be cancelled.
func CanCancel(state domain.JobState) bool {
	return !slices.Contains([]domain.JobState{domain.JobDone, domain.JobSkipped, domain.JobCancelled}, state)
}

// Retry queues a stopped job again and returns it as it is afterwards. With
// ErrJobNotRetryable, ErrQueueLimit and domain.ErrJobAlreadyQueued it returns
// the unchanged job.
func (d *JobDesk) Retry(ctx context.Context, actor Actor, id string) (domain.Job, error) {
	job, err := d.Get(ctx, actor, id)
	if err != nil {
		return domain.Job{}, err
	}
	if !CanRetry(job) {
		return job, ErrJobNotRetryable
	}
	d.Intake.queueMu.Lock()
	defer d.Intake.queueMu.Unlock()
	// An unfinished job counts already. Jobs of the server itself, such as those
	// added on the command line, have no limit.
	if !slices.Contains(UnfinishedStates(), job.State) && job.UserID != 0 {
		room, err := d.Intake.hasRoom(ctx, job.UserID)
		if err != nil {
			return domain.Job{}, err
		}
		if !room {
			return job, ErrQueueLimit
		}
	}
	if err := d.Store.Retry(ctx, job.ID, d.now()); err != nil {
		return job, err
	}
	return d.after(ctx, job), nil
}

// Cancel stops a job and returns it as it is afterwards. With
// ErrJobNotCancellable it returns the unchanged job.
func (d *JobDesk) Cancel(ctx context.Context, actor Actor, id string) (domain.Job, error) {
	job, err := d.Get(ctx, actor, id)
	if err != nil {
		return domain.Job{}, err
	}
	if !CanCancel(job.State) {
		return job, ErrJobNotCancellable
	}
	if err := d.Store.Cancel(ctx, job.ID); err != nil {
		return job, err
	}
	if d.OnCancel != nil {
		d.OnCancel(ctx, job)
	}
	return d.after(ctx, job), nil
}

// after reads a job again that was just changed. The change is done, so a
// failing read must not look like a failed change.
func (d *JobDesk) after(ctx context.Context, before domain.Job) domain.Job {
	job, err := d.Store.Get(ctx, before.ID)
	if err != nil {
		return before
	}
	return d.shown(job)
}

func (d *JobDesk) now() time.Time { return d.Intake.now() }

// JobProblem explains a job that stopped, waits or was skipped.
type JobProblem struct {
	// Key is one of ProblemKeys, or ProblemArchived for a skipped job.
	Key string
	// OnHold reports that the job waits for a repair of the server, Continues
	// that it goes on by itself.
	OnHold, Continues bool
	// Command and Detail are only for an administrator; they can be empty.
	Command, Detail string
}

// Problem returns the explanation of a job, or nil when it needs none.
func (d *JobDesk) Problem(actor Actor, job domain.Job) *JobProblem {
	problem := JobProblem{Key: ProblemOf(job), OnHold: OnHold(job), Continues: job.State == domain.JobQueued}
	switch job.State {
	case domain.JobQueued:
		if job.ErrorKind == "" {
			return nil
		}
	case domain.JobSkipped:
		if job.ErrorKind == "" || problem.Key == ProblemArchived {
			return &JobProblem{Key: ProblemArchived}
		}
	case domain.JobDone: // the video is there, but not everything that belongs to it
		if !lacksSomething(problem.Key) {
			return nil
		}
	case domain.JobBlocked, domain.JobNeedsSession, domain.JobFailed:
	default:
		if !job.Options.ArchiveBusyUntil.IsZero() && waitsForArchive(job, d.now()) {
			return &JobProblem{Key: ArchiveBusyKind, Continues: true}
		}
		return nil
	}
	if actor.Admin() {
		problem.Detail = job.ErrorMessage
		if d.Repair != nil && !problem.Continues {
			problem.Command = d.Repair(job, problem.Key)
		}
	}
	return &problem
}
