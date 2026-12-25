package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// dataCapKind is the error kind of a job that the data cap holds back.
const dataCapKind = "data_cap"

// WakeDataCapJobs makes jobs runnable that wait for the next period of the data
// cap although it has room for them by now, because the user raised or removed
// it. The server calls it when it starts, which is when a new cap takes effect.
// The oldest jobs come first, and only as many as fit: every other one would ask
// its site again only to be told to wait. budget is nil without a cap.
func WakeDataCapJobs(ctx context.Context, store ports.JobStore, budget ports.DataBudget, now time.Time) (woken int, err error) {
	var left int64
	limited := budget != nil
	if limited {
		if left, limited, err = budget.Remaining(ctx); err != nil {
			return 0, fmt.Errorf("check data cap: %w", err)
		}
	}
	waiting, err := queuedJobs(ctx, store, func(job domain.Job) bool {
		return job.ErrorKind == dataCapKind && job.NotBefore.After(now)
	})
	if err != nil {
		return 0, err
	}
	for _, job := range waiting {
		if limited {
			need := (&dataCapRetryError{message: job.ErrorMessage}).wholeNeed()
			if need <= 0 || need > left {
				continue
			}
			left -= need
		}
		err := store.Retry(ctx, job.ID, now)
		if errors.Is(err, domain.ErrJobNotFound) {
			continue // cancelled or taken in the meantime
		}
		if err != nil {
			return woken, fmt.Errorf("wake job %s: %w", job.ID, err)
		}
		woken++
	}
	return woken, nil
}

// queuedJobs returns the waiting jobs that match, the oldest first.
func queuedJobs(ctx context.Context, store ports.JobStore, match func(domain.Job) bool) ([]domain.Job, error) {
	return listJobs(ctx, store, []domain.JobState{domain.JobQueued}, match)
}

// listJobs returns the jobs in one of the states that match, the oldest first.
func listJobs(
	ctx context.Context, store ports.JobStore, states []domain.JobState, match func(domain.Job) bool,
) ([]domain.Job, error) {
	const limit = 200
	filter := domain.JobFilter{States: states}
	var found []domain.Job
	for offset := 0; ; offset += limit {
		jobs, err := store.List(ctx, filter, domain.JobPage{Limit: limit, Offset: offset})
		if err != nil {
			return nil, fmt.Errorf("list unfinished jobs: %w", err)
		}
		for _, job := range jobs {
			if match(job) {
				found = append(found, job)
			}
		}
		if len(jobs) < limit {
			slices.Reverse(found)
			return found, nil
		}
	}
}
