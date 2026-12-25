package sqlstore

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// What a user wants to see first is what runs and what comes next.
func TestListInTheOrderOfTheQueue(t *testing.T) {
	now := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	add := func(name string, user int64, notBefore time.Time) {
		mustEnqueue(t, store, domain.Job{URL: "https://example.test/" + name, UserID: user, NotBefore: notBefore})
		now = now.Add(time.Second)
	}
	end := func(state domain.JobState) {
		job := mustLease(t, store, "worker")
		job.State = state
		if err := store.Complete(t.Context(), job); err != nil {
			t.Fatal(err)
		}
	}
	add("done-1", 1, time.Time{})
	end(domain.JobDone)
	add("done-2", 1, time.Time{})
	end(domain.JobDone)
	add("blocked", 2, time.Time{})
	end(domain.JobBlocked)
	add("login", 2, time.Time{})
	end(domain.JobNeedsSession)
	add("running", 1, time.Time{})
	mustLease(t, store, "worker")
	add("later", 1, now.Add(time.Hour))
	add("second", 1, time.Time{})
	add("third", 2, time.Time{})
	add("first", 1, now.Add(-time.Hour))

	names := func(filter domain.JobFilter, page domain.JobPage) string {
		t.Helper()
		jobs, err := store.List(t.Context(), filter, page)
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, len(jobs))
		for i, job := range jobs {
			names[i] = strings.TrimPrefix(job.URL, "https://example.test/")
		}
		return strings.Join(names, " ")
	}
	if got, want := names(domain.JobFilter{}, domain.JobPage{NextFirst: true}), "running first second third later login blocked done-2 done-1"; got != want {
		t.Errorf("order = %s\nwant    %s", got, want)
	}
	if got, want := names(domain.JobFilter{}, domain.JobPage{NextFirst: true, Limit: 2, Offset: 1}), "first second"; got != want {
		t.Errorf("page = %s, want %s", got, want)
	}
	if got := names(domain.JobFilter{}, domain.JobPage{Limit: 1}); got != "first" {
		t.Errorf("newest = %s", got)
	}
	stats, err := store.CountJobs(t.Context(), domain.JobFilter{UserID: 1, States: []domain.JobState{domain.JobQueued, domain.JobDone}})
	if err != nil || stats.Total != 5 || stats.ByState[domain.JobQueued] != 3 || stats.ByState[domain.JobDone] != 2 {
		t.Errorf("stats = %+v, %v", stats, err)
	}
}

func TestPostponeJobs(t *testing.T) {
	now := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	var ids []string
	for i := range 3 {
		ids = append(ids, mustEnqueue(t, store, domain.Job{URL: fmt.Sprintf("https://example.test/%d", i)}).ID)
		now = now.Add(time.Second)
	}
	running := mustLease(t, store, "worker") // the first one
	stream := mustLease(t, store, "worker")
	stream.ErrorKind = "stream_not_started"
	if err := store.Defer(t.Context(), stream, now); err != nil {
		t.Fatal(err)
	}
	until := now.Add(time.Hour)
	if moved, err := store.PostponeJobs(t.Context(), slices.Concat(ids, make([]string, 2*postponedAtOnce)), until, "bot_check", "paused"); err != nil || moved != 2 {
		t.Fatalf("moved = %d, %v", moved, err)
	}
	for i, want := range []string{"", "stream_not_started", "bot_check"} {
		job, err := store.Get(t.Context(), ids[i])
		if err != nil {
			t.Fatal(err)
		}
		moved := i > 0
		if job.ErrorKind != want || moved != job.NotBefore.Equal(until) || moved != (job.State == domain.JobQueued) || job.Attempts != 0 && moved {
			t.Errorf("job %d = %+v", i, job)
		}
	}
	if job, _, err := store.Lease(t.Context(), "other", time.Minute); err != nil || job.ID != "" {
		t.Errorf("job %s runs during the pause (%s is running), %v", job.ID, running.ID, err)
	}
}

// What a site deletes after some time comes first, the oldest at the front. A pause, a
// failure or the end of a stream that had to be awaited does not cost it that place.
func TestPastBroadcastsKeepTheirPlace(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	add := func(name string, kind domain.JobKind, notBefore time.Time) string {
		now = now.Add(time.Second)
		return mustEnqueue(t, store, domain.Job{URL: "https://video.example/" + name, Kind: kind, NotBefore: notBefore}).ID
	}
	day := 24 * time.Hour
	names := map[string]string{}
	for name, id := range map[string]string{
		"plain": add("plain", domain.JobVideo, time.Time{}), "new": add("new", domain.JobVideo, now.Add(-day)),
		"old": add("old", domain.JobVideo, now.Add(-9*day)), "stream": add("stream", domain.JobLive, now.Add(-time.Hour)),
	} {
		names[id] = name
	}
	order := func() string {
		jobs, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{Limit: 10, NextFirst: true})
		if err != nil {
			t.Fatal(err)
		}
		var list []string
		for _, job := range jobs {
			list = append(list, names[job.ID])
		}
		return strings.Join(list, " ")
	}
	lease := func() domain.Job {
		job, ok, err := store.Lease(t.Context(), "worker", time.Minute)
		if err != nil || !ok {
			t.Fatalf("no job: %v", err)
		}
		return job
	}
	if got := order(); got != "old new stream plain" {
		t.Errorf("order %q", got)
	}
	// The site is paused: one job is put back, the other is postponed with it.
	until := now.Add(5 * time.Minute)
	if err := store.Fail(t.Context(), lease(), until); err != nil {
		t.Fatal(err)
	}
	var waiting []string
	for id, name := range names {
		if name == "new" {
			waiting = append(waiting, id)
		}
	}
	if _, err := store.PostponeJobs(t.Context(), waiting, until, "bot_check", "paused"); err != nil {
		t.Fatal(err)
	}
	if got := order(); got != "stream plain old new" {
		t.Errorf("order during the pause %q", got)
	}
	now = until
	if got := order(); got != "old new stream plain" {
		t.Errorf("order after the pause %q", got)
	}
	for _, want := range []string{"old", "new", "stream", "plain"} {
		if job := lease(); names[job.ID] != want {
			t.Errorf("leased %s, want %s", names[job.ID], want)
		}
	}
}

// The recording job of a stream that the site keeps after all becomes a job for that
// video, and the other way round.
func TestConvertedJobsGetTheirPlace(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	store, began := openTestStore(t, func() time.Time { return now }), now.Add(-72*time.Hour)
	for _, step := range []struct {
		kind      domain.JobKind
		notBefore time.Time
		place     time.Time
	}{{domain.JobLive, began, time.Time{}}, {domain.JobVideo, began, began}, {domain.JobLive, now, time.Time{}}} {
		job := mustEnqueue(t, store, domain.Job{URL: streamURL, Kind: step.kind, NotBefore: step.notBefore})
		stored, err := store.Get(t.Context(), job.ID)
		if err != nil || stored.Kind != step.kind || !stored.Options.Place.Equal(step.place) || !job.Options.Place.Equal(step.place) {
			t.Errorf("%s: place %s, stored %s, %v", step.kind, job.Options.Place, stored.Options.Place, err)
		}
	}
}
