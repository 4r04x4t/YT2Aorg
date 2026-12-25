package app

import (
	"context"
	"errors"
	"sync"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// RunningJobs tracks the jobs that the dispatchers of one process are running.
// The dispatchers share one instance, so that cancelling a job stops its
// worker at once and no second worker takes a job before the first let it go.
// The lease in the job store stays the authority across processes. A nil
// RunningJobs tracks nothing.
type RunningJobs struct {
	mu   sync.Mutex
	jobs map[string]runningJob
}

type runningJob struct {
	url  string
	stop context.CancelCauseFunc
}

// start registers a running job. It is false while the job, or a cancelled one
// for the same video, still runs.
func (r *RunningJobs) start(job domain.Job, stop context.CancelCauseFunc) bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, running := range r.jobs {
		if id == job.ID || running.url == job.URL {
			return false
		}
	}
	if r.jobs == nil {
		r.jobs = make(map[string]runningJob)
	}
	r.jobs[job.ID] = runningJob{url: job.URL, stop: stop}
	return true
}

func (r *RunningJobs) finish(id string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.jobs, id)
}

func (r *RunningJobs) ids() []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]string, 0, len(r.jobs))
	for id := range r.jobs {
		ids = append(ids, id)
	}
	return ids
}

func (r *RunningJobs) cancel(id string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if job, running := r.jobs[id]; running {
		job.stop(domain.ErrJobLeaseLost)
	}
}

// CountJobs implements ports.JobCounter when the wrapped store does.
func (s cancellingJobStore) CountJobs(ctx context.Context, filter domain.JobFilter) (domain.JobStats, error) {
	counter, ok := s.JobStore.(ports.JobCounter)
	if !ok {
		return domain.JobStats{}, errors.New("this job store cannot count jobs")
	}
	return counter.CountJobs(ctx, filter)
}

// Store returns store with a Cancel that also stops the job's worker in this
// process. Interfaces that cancel jobs inside the server must use it.
func (r *RunningJobs) Store(store ports.JobStore) ports.JobStore {
	return cancellingJobStore{JobStore: store, running: r}
}

type cancellingJobStore struct {
	ports.JobStore
	running *RunningJobs
}

func (s cancellingJobStore) Cancel(ctx context.Context, id string) error {
	if err := s.JobStore.Cancel(ctx, id); err != nil {
		return err
	}
	s.running.cancel(id)
	return nil
}

// Outlook passes on what the wrapped store can tell.
func (s cancellingJobStore) Outlook(ctx context.Context) (domain.QueueOutlook, error) {
	if store, ok := s.JobStore.(interface {
		Outlook(ctx context.Context) (domain.QueueOutlook, error)
	}); ok {
		return store.Outlook(ctx)
	}
	return domain.QueueOutlook{}, nil
}

// CountStops implements ports.StopCounter when the wrapped store does.
func (s cancellingJobStore) CountStops(ctx context.Context, filter domain.JobFilter) ([]domain.StopCount, error) {
	if store, ok := s.JobStore.(ports.StopCounter); ok {
		return store.CountStops(ctx, filter)
	}
	return nil, nil
}
