package sqlstore

import (
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// A file is sent or deleted right after the store has said that it knows about it.
// SQLite writes such a change to the disk at once only in this mode.
func TestCommittedChangesReachTheDisk(t *testing.T) {
	store := openTestStore(t, time.Now)
	var mode string
	var synchronous int
	if err := errors.Join(store.db.QueryRowContext(t.Context(), `PRAGMA journal_mode`).Scan(&mode),
		store.db.QueryRowContext(t.Context(), `PRAGMA synchronous`).Scan(&synchronous)); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" || synchronous != 2 {
		t.Errorf("journal_mode = %s, synchronous = %d; want wal, 2 (FULL)", mode, synchronous)
	}
}

// A job that waits for a decision, or whose footage nobody has uploaded, is not old
// news, however long ago it stopped.
func TestPruneKeepsWhatIsNotFinished(t *testing.T) {
	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	end := func(name string, state domain.JobState, waiting ...bool) string {
		job := mustEnqueue(t, store, domain.Job{URL: "https://example.test/" + name, Kind: domain.JobLive})
		for i, waits := range waiting {
			segment := domain.LiveSegment{JobID: job.ID, Sequence: i + 1, Name: name, Path: "/work/" + name, StartedAt: now, EndedAt: now}
			if err := store.SaveLiveSegment(t.Context(), segment); err != nil {
				t.Fatal(err)
			}
			if !waits {
				if err := store.MarkLiveSegmentUploaded(t.Context(), job.ID, i+1, now); err != nil {
					t.Fatal(err)
				}
			}
		}
		leased := mustLease(t, store, "worker")
		leased.State = state
		if err := store.Complete(t.Context(), leased); err != nil {
			t.Fatal(err)
		}
		return job.ID
	}
	kept := map[string]string{
		"blocked":            end("blocked", domain.JobBlocked),
		"failed, footage":    end("failed-footage", domain.JobFailed, false, true),
		"cancelled, footage": end("cancelled-footage", domain.JobCancelled, true),
	}
	gone := map[string]string{
		"failed":    end("failed", domain.JobFailed, false),
		"cancelled": end("cancelled", domain.JobCancelled),
		"done":      end("done", domain.JobDone, false, false),
	}
	if pruned, err := store.Prune(t.Context(), now.Add(time.Hour)); err != nil || pruned != int64(len(gone)) {
		t.Errorf("pruned = %d, %v", pruned, err)
	}
	for name, id := range kept {
		if _, err := store.Get(t.Context(), id); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, id := range gone {
		if _, err := store.Get(t.Context(), id); !errors.Is(err, domain.ErrJobNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
