package ports

import (
	"context"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// JobCounter is implemented by a job store that can count some of its jobs.
type JobCounter interface {
	// CountJobs returns the totals of the jobs that match filter, grouped by state.
	CountJobs(ctx context.Context, filter domain.JobFilter) (domain.JobStats, error)
}

// PauseMarkStore is implemented by a job store that remembers whether the users of a
// paused site know about the pause.
type PauseMarkStore interface {
	// PauseTold reports whether the running pause of site is marked.
	PauseTold(ctx context.Context, site string) (bool, error)
	// MarkPauseTold marks the running pause of site. A longer pause is a new one.
	MarkPauseTold(ctx context.Context, site string) error
}

// JobPostpone is implemented by a job store that can move many waiting jobs at once.
type JobPostpone interface {
	// PostponeJobs lets the queued ones among the jobs wait until notBefore, for the
	// reason kind and message, and returns how many it moved. A job that waits for its
	// stream keeps that reason, and no job loses an attempt.
	PostponeJobs(ctx context.Context, ids []string, notBefore time.Time, kind, message string) (int64, error)
}

// StopCounter is implemented by a job store that can tell why its jobs stand still.
type StopCounter interface {
	// CountStops counts the jobs of filter that wait for a later time, or that are
	// blocked or failed, by the reason that is stored with them.
	CountStops(ctx context.Context, filter domain.JobFilter) ([]domain.StopCount, error)
}
