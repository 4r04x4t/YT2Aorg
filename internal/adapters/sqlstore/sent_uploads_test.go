package sqlstore

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func sentJournal(at time.Time, name string) domain.UploadJournal {
	return domain.UploadJournal{Identifier: refusedItem}.
		Announce(domain.SentFile{Name: name, Size: 1, MD5: "x", At: at}).HandOver()
}

// sentBy returns who has sent something to the item, "" for a command.
func sentBy(t *testing.T, store *Store, except string) (who []string) {
	t.Helper()
	uploads, err := store.SentUploads(t.Context(), refusedItem, except)
	if err != nil {
		t.Fatal(err)
	}
	for _, upload := range uploads {
		if upload.Journal.Identifier != refusedItem || len(upload.Journal.Files) != 1 || !upload.Journal.Files[0].Unanswered {
			t.Errorf("journal of %q = %+v", upload.Job, upload.Journal)
		}
		who = append(who, upload.Job)
	}
	slices.Sort(who)
	return who
}

func TestSentUploadsOfCommandsAndJobs(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	if who := sentBy(t, store, ""); len(who) != 0 {
		t.Fatalf("an empty memory names %q", who)
	}
	for _, name := range []string{"a.info.json", "a.webm"} { // the later one replaces the first
		if err := store.NoteSentUpload(t.Context(), sentJournal(now, name)); err != nil {
			t.Fatal(err)
		}
	}
	journal := sentJournal(now, "a.webm")
	for id, state := range map[string]domain.JobState{"goes": domain.JobQueued, "gone": domain.JobCancelled, "done": domain.JobDone, "skipped": domain.JobSkipped} {
		if err := store.Import(t.Context(), domain.Job{ID: id, URL: "https://example.test/" + id, State: state, Kind: domain.JobVideo,
			Options: domain.JobOptions{Upload: &journal}}); err != nil {
			t.Fatal(err)
		}
	}
	if who := sentBy(t, store, ""); !slices.Equal(who, []string{"", "goes", "gone"}) {
		t.Errorf("a command sees %q", who)
	}
	if who := sentBy(t, store, "gone"); !slices.Equal(who, []string{"", "goes"}) {
		t.Errorf("a job sees %q", who)
	}
	uploads, err := store.SentUploads(t.Context(), refusedItem, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, upload := range uploads {
		if upload.Goes != (upload.Job == "goes") || upload.Journal.Files[0].Name != "a.webm" {
			t.Errorf("upload = %+v", upload)
		}
	}
	if err := store.ForgetSentUpload(t.Context(), refusedItem); err != nil {
		t.Fatal(err)
	}
	if who := sentBy(t, store, "gone"); !slices.Equal(who, []string{"goes"}) {
		t.Errorf("left after forgetting: %q", who)
	}
}

// Only the owner's word lets the upload of a command be sent again: a retry with the name
// of the item, or of a job that has stopped for it.
func TestARetryForgetsTheUploadOfACommand(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	for name, tt := range map[string]struct {
		kind string // of a job that is retried, "" to name the item
		left int
	}{"item": {"", 0}, "job that stopped for it": {"upload_unlisted", 0}, "another job": {"unknown", 1}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := openTestStore(t, func() time.Time { return now })
			if err := store.NoteSentUpload(t.Context(), sentJournal(now, "a.webm")); err != nil {
				t.Fatal(err)
			}
			id := refusedItem
			if tt.kind != "" {
				id = "job"
				if err := store.Import(t.Context(), domain.Job{ID: id, URL: "https://example.test/x", State: domain.JobBlocked,
					Kind: domain.JobVideo, Identifier: refusedItem, ErrorKind: tt.kind}); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.Cancel(t.Context(), refusedItem); !errors.Is(err, domain.ErrJobNotFound) {
				t.Errorf("cancel: %v", err)
			}
			if err := store.Retry(t.Context(), id, now); err != nil {
				t.Fatal(err)
			}
			if who := sentBy(t, store, id); len(who) != tt.left {
				t.Errorf("left: %q", who)
			}
		})
	}
}

// A copy of the queue and the queue that takes another one over know it too.
func TestSentUploadsMoveWithTheQueue(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	if err := store.NoteSentUpload(t.Context(), sentJournal(now, "a.webm")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "copy.sqlite")
	if err := store.Snapshot(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if who := sentBy(t, openAt(t, path), ""); len(who) != 1 {
		t.Errorf("the copy knows %q", who)
	}
	journals, err := store.CommandUploads(t.Context())
	if err != nil || len(journals) != 1 {
		t.Fatal(journals, err)
	}
	other := openTestStore(t, time.Now)
	for _, journal := range []domain.UploadJournal{sentJournal(now, "known.webm"), journals[0]} {
		if err := other.ImportCommandUpload(t.Context(), journal); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := other.CommandUploads(t.Context()); err != nil || len(got) != 1 || got[0].Files[0].Name != "known.webm" {
		t.Errorf("after the import: %+v, %v", got, err)
	}
}
