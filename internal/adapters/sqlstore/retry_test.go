package sqlstore

import (
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// blockedJob stores a job that stopped at an item whose owner is unknown.
func blockedJob(t *testing.T, store *Store, kind string) domain.Job {
	t.Helper()
	mustEnqueue(t, store, domain.Job{URL: streamURL, Options: domain.JobOptions{Collection: "mine"}})
	job, ok, err := store.Lease(t.Context(), "worker", time.Minute)
	if err != nil || !ok {
		t.Fatalf("lease: %t %v", ok, err)
	}
	job.State, job.Identifier, job.ErrorKind = domain.JobBlocked, "youtube-aaaaaaaaaaa", kind
	if err := store.Complete(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	return job
}

func TestRetryOwnItemAppliesToOneJobAndItem(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"item_ownership_unverified", "incomplete_item", "side_files_missing"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			requireOwnItemRetry(t, kind)
		})
	}
}

func requireOwnItemRetry(t *testing.T, kind string) {
	t.Helper()
	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	job := blockedJob(t, store, kind)
	if err := store.RetryOwnItem(t.Context(), job.ID, job.Identifier, now); err != nil {
		t.Fatal(err)
	}
	stored, err := store.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != domain.JobQueued || stored.Attempts != 0 || stored.ErrorKind != "" ||
		stored.Options.OwnItem != job.Identifier || !stored.Options.FillIncomplete || stored.Options.Collection != "mine" {
		t.Fatalf("job = %+v", stored)
	}
	// The job is queued now, so there is no question left.
	if err := store.RetryOwnItem(t.Context(), job.ID, job.Identifier, now); !errors.Is(err, domain.ErrJobNotFound) {
		t.Fatalf("second time: %v", err)
	}
}

// An explicit retry says that a file which the job saw in its item, and which is
// missing now, was removed on purpose. Every way to retry has to record that.
func TestRetryUpdatesTheUploadRecord(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	const item, kind = "youtube-aaaaaaaaaaa", "item_ownership_unverified"
	for name, tt := range map[string]struct {
		state domain.JobState
		retry func(*Store, string) error
		// want is whether the entry of the file that was never seen is awaited.
		want bool
	}{
		"blocked": {state: domain.JobBlocked, want: true,
			retry: func(s *Store, id string) error { return s.Retry(t.Context(), id, now) }},
		"claimed": {state: domain.JobBlocked, want: true,
			retry: func(s *Store, id string) error { return s.RetryOwnItem(t.Context(), id, item, now) }},
		"done": {state: domain.JobDone,
			retry: func(s *Store, id string) error { return s.Retry(t.Context(), id, now) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := openTestStore(t, func() time.Time { return now })
			journal := domain.UploadJournal{Identifier: item, Files: []domain.SentFile{
				{Name: "seen", At: now, Accepted: true, Listed: true}, {Name: "unseen", At: now, Accepted: true},
			}}
			mustEnqueue(t, store, domain.Job{URL: streamURL, Options: domain.JobOptions{Upload: &journal, Collection: "mine"}})
			job, _, err := store.Lease(t.Context(), "worker", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			job.State, job.Identifier, job.ErrorKind = tt.state, item, kind
			if err := errors.Join(store.Complete(t.Context(), job), tt.retry(store, job.ID)); err != nil {
				t.Fatal(err)
			}
			stored, err := store.Get(t.Context(), job.ID)
			if err != nil || stored.State != domain.JobQueued || stored.Options.Collection != "mine" {
				t.Fatalf("job = %+v, %v", stored, err)
			}
			files := stored.Options.Upload.Files
			if !files[0].At.IsZero() || files[1].At.IsZero() == tt.want {
				t.Fatalf("files = %+v", files)
			}
		})
	}
}

func TestRetryOwnItemRefusesEverythingElse(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		kind, item, id string
		want           error
	}{
		"other reason": {kind: "archive_access", item: "youtube-aaaaaaaaaaa", want: domain.ErrNoOwnershipQuestion},
		"other item":   {kind: "item_ownership_unverified", item: "youtube-other", want: domain.ErrNoOwnershipQuestion},
		"no item":      {kind: "item_ownership_unverified", item: "", want: domain.ErrNoOwnershipQuestion},
		"unknown job":  {kind: "item_ownership_unverified", item: "youtube-aaaaaaaaaaa", id: "unknown", want: domain.ErrJobNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := openTestStore(t, time.Now)
			job := blockedJob(t, store, tt.kind)
			id := job.ID
			if tt.id != "" {
				id = tt.id
			}
			if err := store.RetryOwnItem(t.Context(), id, tt.item, time.Now()); !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			stored, err := store.Get(t.Context(), job.ID)
			if err != nil || stored.State != domain.JobBlocked || stored.Options.OwnItem != "" || stored.Options.FillIncomplete {
				t.Fatalf("job changed: %+v, %v", stored, err)
			}
		})
	}
}

// A job that waits for the next period of the data cap runs again when the user
// says so, for example after raising the cap. Other queued jobs run by
// themselves or have a reason to wait.
func TestRetryRunsAJobThatWaitsForTheDataCap(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	for kind, allowed := range map[string]bool{"data_cap": true, "bot_check": false, "upload_pending": false, "": false} {
		store := openTestStore(t, func() time.Time { return now })
		mustEnqueue(t, store, domain.Job{URL: streamURL, Options: domain.JobOptions{Collection: "mine"}})
		job, ok, err := store.Lease(t.Context(), "worker", time.Minute)
		if err != nil || !ok {
			t.Fatalf("lease: %t %v", ok, err)
		}
		job.ErrorKind, job.ErrorMessage = kind, "why it waits"
		if err := store.Defer(t.Context(), job, now.Add(200*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := store.Retry(t.Context(), job.ID, now); errors.Is(err, domain.ErrJobNotFound) == allowed || allowed && err != nil {
			t.Fatalf("%q: retry = %v", kind, err)
		}
		again, ok, err := store.Lease(t.Context(), "worker", time.Minute)
		if err != nil || ok != allowed {
			t.Fatalf("%q: lease after the retry: %t %v", kind, ok, err)
		}
		if ok && (again.Attempts != 1 || again.ErrorKind != "" || again.Options.Collection != "mine") {
			t.Errorf("job = %+v", again)
		}
	}
}
