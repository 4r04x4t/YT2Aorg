package sqlstore

import (
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// After a spam verdict every further upload of the account can make it worse, so
// no job starts until the owner has dealt with the refused one.
func TestNoJobStartsWhileOneIsBlockedAsSpam(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	for name, lift := range map[string]func(*Store, string) error{
		"retry":  func(s *Store, id string) error { return s.Retry(t.Context(), id, now) },
		"cancel": func(s *Store, id string) error { return s.Cancel(t.Context(), id) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := openTestStore(t, func() time.Time { return now })
			refused := blockedJob(t, store, "archive_spam")
			mustEnqueue(t, store, domain.Job{URL: "https://example.test/video"})
			mustEnqueue(t, store, domain.Job{URL: "https://example.test/stream", Kind: domain.JobLive})

			if job, ok, err := store.Lease(t.Context(), "worker", time.Minute); ok || err != nil {
				t.Fatalf("leased %s during the hold, err = %v", job.URL, err)
			}
			outlook, err := store.Outlook(t.Context())
			if err != nil || outlook.SpamHold != refused.ID {
				t.Fatalf("outlook holds %q, want %q, err = %v", outlook.SpamHold, refused.ID, err)
			}
			if err := lift(store, refused.ID); err != nil {
				t.Fatal(err)
			}
			mustLease(t, store, "worker")
			if outlook, err = store.Outlook(t.Context()); err != nil || outlook.SpamHold != "" {
				t.Fatalf("still held by %q, err = %v", outlook.SpamHold, err)
			}
		})
	}
}

// A refusal that is not the spam check is about that upload alone.
func TestARefusedJobDoesNotHoldTheQueue(t *testing.T) {
	t.Parallel()
	store := openTestStore(t, time.Now)
	blockedJob(t, store, "archive_refused")
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/video"})
	mustLease(t, store, "worker")
}
