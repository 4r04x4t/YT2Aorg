package app

import (
	"context"
	"errors"
	"slices"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// RefusedResult tells about a job that nothing runs again without its user, because
// archive.org refused its upload or never listed it.
func RefusedResult(job domain.Job) Result {
	return Result{
		URL: job.URL, Identifier: job.Identifier, Title: job.Options.Title, Status: StatusBlocked,
		Err: &refusedJobError{job},
	}
}

// refusedJobError is the stored reason of a refused job.
type refusedJobError struct{ job domain.Job }

func (e *refusedJobError) Error() string { return e.job.ErrorMessage }

func (e *refusedJobError) Unwrap() error {
	switch e.job.ErrorKind {
	case ArchiveSpamKind:
		return domain.ErrArchiveSpam
	case UploadUnlistedKind:
		return domain.ErrUploadUnlisted
	}
	return domain.ErrArchiveRefused
}

// refusalReader is a job store that remembers refusals which have no job.
type refusalReader interface {
	Refusal(ctx context.Context, identifier string) (domain.Refusal, bool, error)
}

// holder returns the job behind the name of a spam hold. A name without a job is
// that of an item, and then the job says only what is remembered about it.
func holder(ctx context.Context, store QueueStore, name string) (domain.Job, error) {
	job, err := store.Get(ctx, name)
	if err == nil || !errors.Is(err, domain.ErrJobNotFound) {
		return job, err
	}
	job = domain.Job{ID: name, Identifier: name, State: domain.JobBlocked, ErrorKind: ArchiveSpamKind}
	if reader, ok := store.(refusalReader); ok {
		refusal, _, err := reader.Refusal(ctx, name)
		job.ErrorMessage = refusal.Message
		return job, err
	}
	return job, nil
}

// markRefused takes the videos out of the plan that archive.org has refused, and
// notes what holds the queue.
func (p QueuePlanner) markRefused(ctx context.Context, plan *QueuePlan, unfinished []domain.Job) error {
	for _, job := range unfinished {
		if !refusedByArchive(job) {
			continue
		}
		at := slices.IndexFunc(plan.Results, func(r Result) bool {
			return !errors.Is(r.Err, domain.ErrAlreadyArchived) && (r.URL == job.URL || r.Identifier != "" && r.Identifier == job.Identifier)
		})
		if at >= 0 {
			plan.Results = slices.Delete(plan.Results, at, at+1)
			plan.Refused = append(plan.Refused, job)
		}
	}
	outlook, err := p.Store.Outlook(ctx)
	if err != nil || outlook.SpamHold == "" {
		return err
	}
	plan.Held, err = holder(ctx, p.Store, outlook.SpamHold)
	return err
}
