package sqlstore

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const refusedItem = "youtube-aaaaaaaaaaa"

func requireRemembered(t *testing.T, store *Store, want bool) {
	t.Helper()
	refusal, found, err := store.Refusal(t.Context(), refusedItem)
	if err != nil || found != want || found && (!refusal.Spam || refusal.Message != "spam, says archive.org") {
		t.Fatalf("refusal = %+v, found = %t, err = %v; want found %t", refusal, found, err, want)
	}
}

func remember(t *testing.T, store *Store) {
	t.Helper()
	refusal := domain.Refusal{Identifier: refusedItem, Spam: true, Message: "spam, says archive.org"}
	if err := store.RememberRefusal(t.Context(), refusal); err != nil {
		t.Fatal(err)
	}
}

// The job of a refusal may be cancelled and pruned, and a command without the
// queue has none: the memory is per item, and only a retry by hand ends it.
func TestARememberedRefusalIsForgottenByARetryOnly(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	job := blockedJob(t, store, "archive_spam")
	remember(t, store)
	if err := store.Cancel(t.Context(), job.ID); err != nil {
		t.Fatal(err)
	}
	requireRemembered(t, store, true)
	// Cancel lifts the hold.
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/video"})
	mustLease(t, store, "worker")
	if err := store.Retry(t.Context(), job.ID, now); err != nil {
		t.Fatal(err)
	}
	requireRemembered(t, store, false)
}

// A refusal without a job, for example of `yt2aorg archive` or of a stream that
// is still recorded, holds the queue too. Its item identifier stands for it.
func TestARefusalWithoutAStoppedJobHoldsTheQueue(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	for name, tt := range map[string]struct {
		lift      func(*Store) error
		forgotten bool
	}{
		"retry":  {func(s *Store) error { return s.Retry(t.Context(), refusedItem, now) }, true},
		"cancel": {func(s *Store) error { return s.Cancel(t.Context(), refusedItem) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := openTestStore(t, func() time.Time { return now })
			remember(t, store)
			mustEnqueue(t, store, domain.Job{URL: "https://example.test/video"})
			if _, ok, err := store.Lease(t.Context(), "worker", time.Minute); ok || err != nil {
				t.Fatalf("leased during the hold: %t, %v", ok, err)
			}
			if outlook, err := store.Outlook(t.Context()); err != nil || outlook.SpamHold != refusedItem {
				t.Fatalf("outlook = %+v, %v", outlook, err)
			}
			if err := tt.lift(store); err != nil {
				t.Fatal(err)
			}
			mustLease(t, store, "worker")
			requireRemembered(t, store, !tt.forgotten)
			if err := store.Retry(t.Context(), "nothing", now); !errors.Is(err, domain.ErrJobNotFound) {
				t.Errorf("retry of an unknown name: %v", err)
			}
		})
	}
}

// A new request for the link with another kind makes a blocked job runnable,
// but not one whose upload was refused.
func TestANewRequestDoesNotRunARefusedJob(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"archive_spam", "archive_refused"} {
		store := openTestStore(t, time.Now)
		job := blockedJob(t, store, kind)
		again := mustEnqueue(t, store, domain.Job{URL: streamURL, Kind: domain.JobLive})
		if !again.Existing || again.State != domain.JobBlocked || again.ErrorKind != kind || again.ID != job.ID {
			t.Errorf("job = %+v", again)
		}
	}
}

// The jobs that were refused before the memory existed count too.
func TestEarlierRefusalsAreRemembered(t *testing.T) {
	t.Parallel()
	const now = "'2026-12-01T00:00:00.000000000Z'"
	store := openAt(t, databaseAt(t, 13, `INSERT INTO jobs (id, url, options, state, identifier, error_kind,
		error_message, not_before, created_at, updated_at) VALUES ('j', 'u', '{}', 'cancelled', '`+refusedItem+`',
		'archive_spam', 'spam, says archive.org', '', `+now+`, `+now+`)`))
	requireRemembered(t, store, true)
}

// A copy of the queue takes the memory to the next computer, and so does a job
// that another queue hands over.
func TestACopyOfTheQueueCarriesRefusals(t *testing.T) {
	t.Parallel()
	other := openTestStore(t, time.Now)
	remember(t, other)
	path := filepath.Join(t.TempDir(), "copy.sqlite")
	if err := other.Snapshot(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	own := openTestStore(t, time.Now)
	if adopted, err := own.Adopt(t.Context(), path); err != nil || !adopted {
		t.Fatalf("adopted = %t, %v", adopted, err)
	}
	requireRemembered(t, own, true)

	busy := openTestStore(t, time.Now)
	if err := busy.Import(t.Context(), blockedJob(t, openTestStore(t, time.Now), "archive_refused")); err != nil {
		t.Fatal(err)
	}
	if _, found, err := busy.Refusal(t.Context(), refusedItem); err != nil || !found {
		t.Errorf("imported refusal: found = %t, %v", found, err)
	}
}
