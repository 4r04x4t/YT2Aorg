package sqlstore

import (
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// After a spam verdict every further upload of the account can make it worse, so
// no video starts until the owner has dealt with the refused one. A stream does:
// what is not recorded now is lost, and the recording waits on the disk.
func TestOnlyStreamsStartWhileAJobIsBlockedAsSpam(t *testing.T) {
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
			stream := mustEnqueue(t, store, domain.Job{URL: "https://example.test/stream", Kind: domain.JobLive})

			if job := mustLease(t, store, "worker"); job.ID != stream.ID {
				t.Fatalf("leased %s, want the stream", job.URL)
			}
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

// A recording that is complete has nothing to do before the hold is over. Then it goes
// to a worker that asks for such jobs, so that the others stay free for streams.
func TestARecordedStreamWaitsForTheEndOfTheHold(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	stream := mustEnqueue(t, store, domain.Job{URL: "https://example.test/stream", Kind: domain.JobLive})
	job := mustLease(t, store, "worker")
	job.ErrorKind = "uploads_held"
	if err := store.Defer(t.Context(), job, now); err != nil {
		t.Fatal(err)
	}
	if err := store.RememberRefusal(t.Context(), domain.Refusal{Identifier: "youtube-other", Spam: true}); err != nil {
		t.Fatal(err)
	}
	lease := func(filter ports.LeaseFilter) string {
		t.Helper()
		job, _, err := store.Lease(t.Context(), "worker", time.Minute, filter)
		if err != nil {
			t.Fatal(err)
		}
		return job.ID
	}
	if got := lease(ports.LeaseFilter{}); got != "" {
		t.Fatalf("leased %s during the hold", got)
	}
	hold, err := store.UploadHold(t.Context())
	if want := (domain.UploadHold{Item: "youtube-other", Since: now}); err != nil || hold != want {
		t.Fatalf("hold = %+v, %v; want %+v", hold, err, want)
	}

	if err := store.Cancel(t.Context(), "youtube-other"); err != nil {
		t.Fatal(err)
	}
	if hold, err = store.UploadHold(t.Context()); err != nil || !hold.Open() {
		t.Fatalf("hold = %+v, %v; want none", hold, err)
	}
	if got := lease(ports.LeaseFilter{Unrecorded: true}); got != "" {
		t.Fatalf("a worker for streams leased %s", got)
	}
	if got := lease(ports.LeaseFilter{Recorded: true}); got != stream.ID {
		t.Fatalf("leased %q, want %s", got, stream.ID)
	}
}

// Footage that waits on the disk is counted for each stream. What is uploaded or belongs
// to a cancelled job does not count.
func TestUnsentFootage(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	add := func(id string, sizes ...int64) {
		mustEnqueue(t, store, domain.Job{ID: id, URL: "https://example.test/" + id, Kind: domain.JobLive})
		for i, size := range sizes {
			if err := store.SaveLiveSegment(t.Context(), domain.LiveSegment{JobID: id, Sequence: i + 1, Name: "s", Path: "s", Size: size,
				StartedAt: now, EndedAt: now.Add(time.Minute)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("a", 100, 200)
	add("b", 50)
	add("c", 1000)
	if err := store.MarkLiveSegmentUploaded(t.Context(), "a", 1, now); err != nil {
		t.Fatal(err)
	}
	if err := store.Cancel(t.Context(), "c"); err != nil {
		t.Fatal(err)
	}
	if job := mustLease(t, store, "worker"); job.ID != "a" {
		t.Fatalf("leased %s", job.ID)
	}

	got, err := store.UnsentFootage(t.Context())
	want := []domain.UnsentFootage{
		{Job: "a", Recording: true, Segments: 1, Bytes: 200, Length: time.Minute},
		{Job: "b", Segments: 1, Bytes: 50, Length: time.Minute},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %+v, %v\nwant %+v", got, err, want)
	}
}

// Footage that was kept counts as progress also when the server is killed later.
func TestKeptFootageStartsTheAttemptsAgain(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	stream := mustEnqueue(t, store, domain.Job{URL: "https://example.test/stream", Kind: domain.JobLive})
	for range 3 {
		mustLease(t, store, "worker")
		now = now.Add(time.Hour) // the server was killed
	}
	if err := store.LiveJobProgressed(t.Context(), stream.ID); err != nil {
		t.Fatal(err)
	}
	if job := mustLease(t, store, "worker"); job.Attempts != 2 {
		t.Errorf("attempts = %d, want 2", job.Attempts)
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
