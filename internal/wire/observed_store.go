package wire

import (
	"context"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// observedStore tells the hub about every changed job, and keeps the title that
// a job learns while it runs.
//
// It embeds the concrete store and not ports.JobStore: the use cases ask their
// store for further interfaces, such as the one that remembers the pause of a
// site, and a wrapper around the interface would hide them without an error.
type observedStore struct {
	*sqlstore.Store
	hub *app.ProgressHub
}

// changed reports the outcome of an operation on one job.
func (s *observedStore) changed(id string, err error) error {
	if err == nil {
		s.hub.Changed(id)
	}
	return err
}

// ended reports that a worker let a job go.
func (s *observedStore) ended(id string, err error) error {
	if err == nil {
		s.hub.Forget(id)
		s.hub.ServerChanged()
		s.hub.Refresh(app.TopicOverview)
	}
	return s.changed(id, err)
}

// titled fills in the title that the run of a job found out. The copy of the
// dispatcher stays empty, so this is needed at every write.
func (s *observedStore) titled(job domain.Job) domain.Job {
	if job.Options.Title == "" {
		job.Options.Title = s.hub.Title(job.ID)
	}
	return job
}

// Enqueue implements ports.JobStore.
func (s *observedStore) Enqueue(ctx context.Context, job domain.Job) (domain.Job, error) {
	stored, err := s.Store.Enqueue(ctx, job)
	if err == nil {
		s.hub.Refresh(app.TopicOverview)
	}
	return stored, s.changed(stored.ID, err)
}

// Lease implements ports.JobStore.
func (s *observedStore) Lease(
	ctx context.Context, owner string, ttl time.Duration, filter ...ports.LeaseFilter,
) (domain.Job, bool, error) {
	job, ok, err := s.Store.Lease(ctx, owner, ttl, filter...)
	if ok && err == nil {
		s.hub.Changed(job.ID)
		s.hub.ServerChanged()
	}
	return job, ok, err
}

// Update implements ports.JobStore.
func (s *observedStore) Update(ctx context.Context, job domain.Job) error {
	return s.changed(job.ID, s.Store.Update(ctx, s.titled(job)))
}

// Complete implements ports.JobStore.
func (s *observedStore) Complete(ctx context.Context, job domain.Job) error {
	return s.ended(job.ID, s.Store.Complete(ctx, job))
}

// Fail implements ports.JobStore.
func (s *observedStore) Fail(ctx context.Context, job domain.Job, retryAt time.Time) error {
	return s.ended(job.ID, s.Store.Fail(ctx, s.titled(job), retryAt))
}

// Defer implements ports.JobStore.
func (s *observedStore) Defer(ctx context.Context, job domain.Job, notBefore time.Time) error {
	return s.ended(job.ID, s.Store.Defer(ctx, s.titled(job), notBefore))
}

// Retry implements ports.JobStore.
func (s *observedStore) Retry(ctx context.Context, id string, notBefore time.Time) error {
	err := s.changed(id, s.Store.Retry(ctx, id, notBefore))
	if err == nil {
		s.hub.Refresh(app.TopicOverview)
	}
	return err
}

// Cancel implements ports.JobStore.
func (s *observedStore) Cancel(ctx context.Context, id string) error {
	return s.ended(id, s.Store.Cancel(ctx, id))
}

// RescheduleJob moves a waiting job; the observer asks its store for it.
func (s *observedStore) RescheduleJob(ctx context.Context, id string, notBefore time.Time) error {
	return s.changed(id, s.Store.RescheduleJob(ctx, id, notBefore))
}

// PostponeJobs makes several jobs wait for the same thing.
func (s *observedStore) PostponeJobs(
	ctx context.Context, ids []string, notBefore time.Time, kind, message string,
) (int64, error) {
	count, err := s.Store.PostponeJobs(ctx, ids, notBefore, kind, message)
	if err == nil {
		for _, id := range ids {
			s.hub.Changed(id)
		}
		s.hub.Refresh(app.TopicOverview)
	}
	return count, err
}

// WakeSessionJobs starts the jobs that waited for a login.
func (s *observedStore) WakeSessionJobs(ctx context.Context, session domain.Session) (int, error) {
	woken, err := s.Store.WakeSessionJobs(ctx, session)
	return woken, s.refreshed(err)
}

// PauseSite notes a site that asked for a bot check.
func (s *observedStore) PauseSite(ctx context.Context, site string, until time.Time) error {
	return s.refreshed(s.Store.PauseSite(ctx, site, until))
}

// EndSitePause implements ports.SitePauseStore.
func (s *observedStore) EndSitePause(ctx context.Context, site string) (domain.SitePause, bool, error) {
	pause, ended, err := s.Store.EndSitePause(ctx, site)
	if ended {
		_ = s.refreshed(err)
	}
	return pause, ended, err
}

// refreshed reports a change that the overview shows.
func (s *observedStore) refreshed(err error) error {
	if err == nil {
		s.hub.Refresh(app.TopicOverview)
	}
	return err
}

// MarkLiveSegmentUploaded implements ports.LiveSegmentStore.
func (s *observedStore) MarkLiveSegmentUploaded(ctx context.Context, jobID string, sequence int, at time.Time) error {
	return s.changed(jobID, s.Store.MarkLiveSegmentUploaded(ctx, jobID, sequence, at))
}

var (
	_ ports.JobStore         = (*observedStore)(nil)
	_ ports.LiveSegmentStore = (*observedStore)(nil)
)
