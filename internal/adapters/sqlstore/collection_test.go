package sqlstore

import (
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// ChangeCollection must never touch a job of which archive.org may hold something: the
// item keeps the collection that it was made with.
func TestChangeCollection(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	store := newSessions(t, &now)
	sent := func(accepted bool) *domain.UploadJournal {
		return &domain.UploadJournal{Identifier: "x", Names: []string{"a"}, Files: []domain.SentFile{{Name: "a", At: now, Accepted: accepted}}}
	}
	jobs := map[string]domain.Job{}
	var checks []func()
	for _, tt := range []struct {
		name    string
		options domain.JobOptions
		state   domain.JobState
		kind    string
		changed bool
		runs    bool
	}{
		{"waits", domain.JobOptions{Collection: "old"}, domain.JobQueued, "", true, true},
		{"refused", domain.JobOptions{Collection: "old", Upload: sent(false)}, domain.JobBlocked, "archive_access", true, true},
		{"blocked for another reason", domain.JobOptions{Collection: "old"}, domain.JobBlocked, "age_restricted", true, false},
		{"another collection", domain.JobOptions{Collection: "other"}, domain.JobQueued, "", false, true},
		{"a file is there", domain.JobOptions{Collection: "old", Upload: sent(true)}, domain.JobBlocked, "archive_access", false, false},
		{"a file may be there", domain.JobOptions{Collection: "old", Upload: sent(false)}, domain.JobFailed, "unknown", false, false},
		{"an item of the user", domain.JobOptions{Collection: "old", OwnItem: "mine"}, domain.JobFailed, "", false, false},
		{"done", domain.JobOptions{Collection: "old"}, domain.JobDone, "", false, false},
	} {
		job := mustEnqueue(t, store, domain.Job{URL: "https://a.example/" + tt.name, Kind: domain.JobVideo, Options: tt.options})
		if tt.state != domain.JobQueued {
			job.State, job.ErrorKind = tt.state, tt.kind
			endAs(t, store, job)
		}
		jobs[tt.name] = job
		checks = append(checks, func() {
			got, err := store.Get(t.Context(), job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if (got.Options.Collection == "new") != tt.changed || (got.State == domain.JobQueued) != tt.runs {
				t.Errorf("%s: %s in %q", tt.name, got.State, got.Options.Collection)
			}
		})
	}
	for _, tt := range []struct {
		change domain.CollectionChange
		want   int
	}{
		{domain.CollectionChange{From: "old", To: "new", Job: jobs["done"].ID}, 0},
		{domain.CollectionChange{From: "old", To: "new", Source: "UCx"}, 0},
		{domain.CollectionChange{From: "old", To: "new"}, 3},
	} {
		if n, err := store.ChangeCollection(t.Context(), tt.change); err != nil || n != tt.want {
			t.Errorf("%+v changed %d, %v; want %d", tt.change, n, err, tt.want)
		}
	}
	if _, err := store.ChangeCollection(t.Context(), domain.CollectionChange{From: "old"}); err == nil {
		t.Error("no new collection, and no error")
	}
	for _, check := range checks {
		check()
	}
}

// endAs stores a new job in the state in which a run has left it.
func endAs(t *testing.T, store *Store, job domain.Job) {
	t.Helper()
	leased, ok, err := store.Lease(t.Context(), "w", time.Minute, ports.LeaseFilter{Only: []string{job.ID}})
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	leased.State, leased.ErrorKind, leased.Options = job.State, job.ErrorKind, job.Options
	if err := store.Complete(t.Context(), leased); err != nil {
		t.Fatal(err)
	}
}
