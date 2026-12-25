package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// A spam verdict is remembered whatever status it comes with.
func TestASpamVerdictWithStatus403IsRemembered(t *testing.T) {
	t.Parallel()
	store := openDispatchStore(t, newTestClock().now)
	f := &probeIA{}
	f.refuse = func(w http.ResponseWriter, _ string) bool {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `<Error><Code>AccessDenied</Code><Resource>Your upload of x from username a@b.c appears to be spam.</Resource></Error>`)
		return true
	}
	client := probeClient(t, f, iarchive.DefaultRetryPolicy(), iarchive.WithRefusalMemory(store))
	path := filepath.Join(t.TempDir(), "a.webm")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	item := domain.Item{Identifier: "youtube-x", Metadata: domain.Metadata{},
		Files: []domain.File{{Name: "a.webm", Path: path, Size: 1}}}
	for range 2 {
		if err := client.Upload(t.Context(), item); err == nil {
			t.Fatal("no error")
		}
	}
	if len(f.sent()) != 1 {
		t.Errorf("refused as spam, sent %v", f.sent())
	}
}

// A queue with work of its own takes over the refusals that no job holds.
func TestTakeOverKeepsTheRefusalsOfTheCopy(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	own, other := openDispatchStore(t, clock.now), openDispatchStore(t, clock.now)
	mustDispatchEnqueue(t, own, domain.Job{URL: video2URL})
	refusal := domain.Refusal{Identifier: "youtube-live1", Spam: true, Message: "appears to be spam"}
	if err := other.RememberRefusal(t.Context(), refusal); err != nil {
		t.Fatal(err)
	}

	if _, err := TakeOver(t.Context(), own, other); err != nil {
		t.Fatal(err)
	}

	got, found, err := own.Refusal(t.Context(), refusal.Identifier)
	if err != nil || !found || got != refusal {
		t.Errorf("refusal = %+v, %v, %v", got, found, err)
	}
	if outlook, err := own.Outlook(t.Context()); err != nil || outlook.SpamHold != refusal.Identifier {
		t.Errorf("held by %q, %v", outlook.SpamHold, err)
	}
	// A hold that the owner lifted here stays lifted.
	if err := own.Cancel(t.Context(), refusal.Identifier); err != nil {
		t.Fatal(err)
	}
	if _, err := TakeOver(t.Context(), own, other); err != nil {
		t.Fatal(err)
	}
	if outlook, err := own.Outlook(t.Context()); err != nil || outlook.SpamHold != "" {
		t.Errorf("held again by %q, %v", outlook.SpamHold, err)
	}
}

// What commands sent on the other computer is not sent by this one either.
func TestTakeOverKeepsWhatCommandsSent(t *testing.T) {
	t.Parallel()
	own, other := openDispatchStore(t, time.Now), openDispatchStore(t, time.Now)
	journal := domain.UploadJournal{Identifier: "youtube-x"}.Announce(domain.SentFile{Name: "x.webm", At: time.Now()}).Accept()
	if err := other.NoteSentUpload(t.Context(), journal); err != nil {
		t.Fatal(err)
	}
	if _, err := TakeOver(t.Context(), own, other); err != nil {
		t.Fatal(err)
	}
	if got, err := own.SentUploads(t.Context(), "youtube-x", ""); err != nil || len(got) != 1 {
		t.Errorf("known here: %+v, %v", got, err)
	}
}

// The released program stored a refused upload as failed for an unknown reason.
// Filling the queue after the upgrade must not send it again.
func TestAnUploadThatTheReleasedProgramGaveUpOnIsNotQueuedAgain(t *testing.T) {
	t.Parallel()
	const url = "https://www.youtube.com/watch?v=9PzBTldTFzU"
	const put = "upload: upload youtube-9PzBTldTFzU/9PzBTldTFzU.description: " +
		"PUT https://s3.us.archive.org/youtube-9PzBTldTFzU/9PzBTldTFzU.description: giving up after 5 attempts: HTTP 503 SlowDown: "
	for name, test := range map[string]struct {
		message, kind string
	}{
		"slow down": {put + "Please reduce your request rate.", ArchiveRefusedKind},
		"spam":      {put + "Your upload appears to be spam.", ArchiveSpamKind},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "jobs.sqlite")
			schema4Queue(t, path, url, test.message)
			store, err := sqlstore.Open(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })

			if _, found, err := store.Refusal(t.Context(), "youtube-9PzBTldTFzU"); err != nil || !found {
				t.Errorf("refusal remembered: %v, %v", found, err)
			}
			filler := QueueFiller{Store: store, Picker: pickOne{url}, Replace: true}
			if _, err := filler.Fill(t.Context(), []string{url}, Options{Collection: "opensource_movies"}); err != nil {
				t.Fatal(err)
			}
			jobs, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{})
			if err != nil || len(jobs) != 1 || jobs[0].State != domain.JobBlocked || jobs[0].ErrorKind != test.kind {
				t.Errorf("jobs = %+v, %v", jobs, err)
			}
			if job, leased, err := store.Lease(t.Context(), "worker", time.Minute); leased || err != nil {
				t.Errorf("leased %+v, %v", job, err)
			}
		})
	}
}

// schema4Queue writes the queue of the released program with one job that failed.
func schema4Queue(t *testing.T, path, url, message string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, name := range []string{"001_jobs", "002_site_cooldowns", "003_channels", "004_live"} {
		schema, err := os.ReadFile(filepath.Join("..", "..", "adapters", "sqlstore", "migrations", name+".sql")) //nolint:gosec // G304: a file of this repository
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), string(schema)); err != nil {
			t.Fatal(err)
		}
	}
	const at = "2026-12-24T00:00:00.000000000Z"
	if _, err := db.ExecContext(t.Context(), `INSERT INTO jobs
		(id, url, options, state, attempts, not_before, identifier, error_kind, error_message, created_at, updated_at, finished_at)
		VALUES ('refused', ?, '{"collection":"opensource_movies","fetch":{}}', 'failed', 5, '',
			'youtube-9PzBTldTFzU', 'unknown', ?, ?, ?, ?)`, url, message, at, at, at); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `PRAGMA user_version = 4`); err != nil {
		t.Fatal(err)
	}
}

type pickOne struct{ url string }

func (p pickOne) Pick(context.Context, []string, Options) (Picked, error) {
	return Picked{Videos: []ports.Entry{{ID: "9PzBTldTFzU", Extractor: "youtube", URL: p.url}}}, nil
}
