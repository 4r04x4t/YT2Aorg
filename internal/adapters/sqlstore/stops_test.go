package sqlstore

import (
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestCountStops(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	put := func(url string, user int64, kind string, wait time.Duration) {
		t.Helper()
		mustEnqueue(t, store, domain.Job{URL: url, UserID: user})
		job := mustLease(t, store, "worker")
		job.ErrorKind = kind
		if err := store.Defer(t.Context(), job, now.Add(wait)); err != nil {
			t.Fatal(err)
		}
	}
	put("https://example.test/1", 1, "data_cap", 2*time.Hour)
	put("https://example.test/2", 2, "data_cap", time.Hour)
	blockedJob(t, store, "unavailable")
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/3"}) // nothing is wrong with it

	all, err := store.CountStops(t.Context(), domain.JobFilter{})
	want := []domain.StopCount{
		{State: domain.JobQueued, Kind: "data_cap", Count: 2, NextAt: now.Add(time.Hour)},
		{State: domain.JobBlocked, Kind: "unavailable", Count: 1},
	}
	if err != nil || !slices.Equal(all, want) {
		t.Errorf("stops = %+v, %v, want %+v", all, err, want)
	}
	own, err := store.CountStops(t.Context(), domain.JobFilter{UserID: 1})
	if err != nil || len(own) != 1 || own[0].Count != 1 || !own[0].NextAt.Equal(now.Add(2*time.Hour)) {
		t.Errorf("own stops = %+v, %v", own, err)
	}
}

// Whoever resumes a site also starts the jobs that met its limit.
func TestResumeStartsRateLimitedJobs(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/1"})
	job := mustLease(t, store, "worker")
	job.ErrorKind = "rate_limited"
	if err := store.Defer(t.Context(), job, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	started, err := store.StartWaitingJobs(t.Context(), now, func(string) bool { return true })
	if err != nil || !slices.Equal(started, []string{job.ID}) {
		t.Errorf("started %v, %v", started, err)
	}
}
