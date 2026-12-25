package sqlstore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var videosOnly = ports.LeaseFilter{Kinds: []domain.JobKind{domain.JobVideo}}

func requireOutlook(t *testing.T, store *Store, videos, streams int, next string, at time.Time) {
	t.Helper()
	got, err := store.Outlook(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got.Videos != videos || got.Streams != streams || got.Next.URL != next || !got.NextAt.Equal(at) {
		t.Errorf("outlook = %d videos, %d streams, next %q at %s; want %d, %d, %q at %s",
			got.Videos, got.Streams, got.Next.URL, got.NextAt, videos, streams, next, at)
	}
}

func TestOutlookNamesTheNextVideo(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	requireOutlook(t, store, 0, 0, "", time.Time{})

	mustEnqueue(t, store, domain.Job{URL: "https://example.test/later", NotBefore: now.Add(time.Hour)})
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/stream", Kind: domain.JobLive})
	requireOutlook(t, store, 1, 1, "https://example.test/later", now.Add(time.Hour))

	mustEnqueue(t, store, domain.Job{URL: "https://example.test/now"})
	requireOutlook(t, store, 2, 1, "https://example.test/now", now)

	// While a worker has the video, or after it vanished, the lease counts.
	leased, ok, err := store.Lease(t.Context(), "worker", 2*time.Minute, videosOnly)
	if err != nil || !ok || leased.URL != "https://example.test/now" {
		t.Fatalf("leased %+v, %t, %v", leased, ok, err)
	}
	requireOutlook(t, store, 2, 1, "https://example.test/now", now.Add(2*time.Minute))

	leased.State = domain.JobDone
	if err := store.Complete(t.Context(), leased); err != nil {
		t.Fatal(err)
	}
	requireOutlook(t, store, 1, 1, "https://example.test/later", now.Add(time.Hour))
}

// A run ends when only streams are left that have not ended. So another video has to be
// named before them, also when it can only run later, and jobs that wait for a login are
// counted on their own.
func TestOutlookNamesUnfinishedStreamsLast(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/runs", ErrorKind: "live_not_finished", NotBefore: now.Add(10 * time.Minute)})
	login := mustEnqueue(t, store, domain.Job{URL: "https://example.test/login"})
	mustExec(t, store, `UPDATE jobs SET state = 'needs_session' WHERE id = ?`, login.ID)
	requireOutlook(t, store, 1, 0, "https://example.test/runs", now.Add(10*time.Minute))
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/later", NotBefore: now.Add(30 * time.Minute)})
	requireOutlook(t, store, 2, 0, "https://example.test/later", now.Add(30*time.Minute))
	if outlook, err := store.Outlook(t.Context()); err != nil || outlook.NeedSession != 1 {
		t.Errorf("outlook = %+v, %v; want one job that waits for a login", outlook, err)
	}
}

func TestSnapshotIsACompleteQueue(t *testing.T) {
	t.Parallel()
	store := openTestStore(t, time.Now)
	kept := mustEnqueue(t, store, domain.Job{URL: "https://example.test/a", Options: domain.JobOptions{
		Fetch: domain.FetchOptions{Proxy: "http://user:s3cret@proxy.test", // #nosec G101 -- made up
			CookiesFile: "/home/me/cookies.txt"},
	}})
	path := filepath.Join(t.TempDir(), "copy.sqlite")
	if err := store.Snapshot(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/after"})

	content, err := os.ReadFile(path) // #nosec G304 -- a file of this test
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"s3cret", "cookies.txt"} {
		if strings.Contains(string(content), secret) {
			t.Errorf("the copy contains %q", secret)
		}
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Errorf("other users can read the copy: %v, %v", info.Mode(), err)
	}
	if files, _ := filepath.Glob(path + "-*"); len(files) != 0 {
		t.Errorf("the copy needs %v", files)
	}
	copied, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = copied.Close() }()
	if job, err := copied.Get(t.Context(), kept.ID); err != nil || job.URL != kept.URL {
		t.Errorf("job in the copy = %+v, %v", job, err)
	}
	requireOutlook(t, copied, 1, 0, kept.URL, kept.CreatedAt)
}

func TestSnapshotDoesNotReplaceAFile(t *testing.T) {
	t.Parallel()
	store := openTestStore(t, time.Now)
	path := filepath.Join(t.TempDir(), "taken")
	if err := os.WriteFile(path, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Snapshot(t.Context(), path); err == nil {
		t.Error("Snapshot() replaced a file")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	gone := path + ".new"
	if err := store.Snapshot(t.Context(), gone); err == nil {
		t.Error("Snapshot() of a closed store succeeded")
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Errorf("a failed snapshot left a file: %v", err)
	}
	if _, err := store.Outlook(t.Context()); err == nil {
		t.Error("Outlook() of a closed store succeeded")
	}
}
