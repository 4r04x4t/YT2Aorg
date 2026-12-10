package sqlstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestConcurrentLeasesNeverReturnTheSameJob(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	const total = 12
	for i := range total {
		job := domain.Job{URL: fmt.Sprintf("https://example.test/video/%02d", i)}
		if _, err := store.Enqueue(t.Context(), job); err != nil {
			t.Fatalf("enqueue: %v", err)
		}
	}

	var (
		mu      sync.Mutex
		leased  = make(map[string]bool)
		workers sync.WaitGroup
	)
	workers.Add(total)
	for i := range total {
		go func() {
			defer workers.Done()
			job, ok, err := store.Lease(t.Context(), fmt.Sprintf("worker-%d", i), time.Minute)
			if err != nil {
				t.Errorf("lease: %v", err)
				return
			}
			if !ok {
				t.Error("lease returned no job")
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if leased[job.ID] {
				t.Errorf("job %q leased twice", job.ID)
			}
			leased[job.ID] = true
		}()
	}
	workers.Wait()
	if len(leased) != total {
		t.Fatalf("leased %d jobs, want %d", len(leased), total)
	}
}

func TestEnqueueDeduplicatesUnfinishedURL(t *testing.T) {
	t.Parallel()

	store := openTestStore(t, time.Now)
	first, err := store.Enqueue(t.Context(), domain.Job{
		URL: "https://example.test/video/1",
		Options: domain.JobOptions{
			Collection: "preservation",
			Meta:       map[string][]string{"subject": {"one"}},
		},
		UserID: 101,
		ChatID: 202,
	})
	if err != nil {
		t.Fatalf("first enqueue: %v", err)
	}
	second, err := store.Enqueue(t.Context(), domain.Job{
		URL: "https://example.test/video/1",
		Options: domain.JobOptions{
			Collection: "different",
		},
	})
	if err != nil {
		t.Fatalf("second enqueue: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("second ID = %q, want existing %q", second.ID, first.ID)
	}
	if second.Options.Collection != "preservation" {
		t.Fatalf("options changed to %q", second.Options.Collection)
	}
	if second.UserID != 101 || second.ChatID != 202 {
		t.Fatalf("ownership changed: user %d chat %d", second.UserID, second.ChatID)
	}

	leased, ok, err := store.Lease(t.Context(), "worker", time.Minute)
	if err != nil || !ok {
		t.Fatalf("lease: ok=%t err=%v", ok, err)
	}
	leased.State = domain.JobSkipped
	if err := store.Complete(t.Context(), leased); err != nil {
		t.Fatalf("complete: %v", err)
	}
	third, err := store.Enqueue(t.Context(), domain.Job{URL: first.URL})
	if err != nil {
		t.Fatalf("enqueue after completion: %v", err)
	}
	if third.ID == first.ID {
		t.Fatalf("completed job was reused: %q", third.ID)
	}
}

func TestJobOptionsDoNotPersistLocalFetchSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.sqlite")
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	proxy := "socks5://alice:proxy-secret@example.test:1080"
	cookies := "/private/cookie-secret.txt"
	enqueued, err := store.Enqueue(t.Context(), domain.Job{
		URL: "https://example.test/private",
		Options: domain.JobOptions{Fetch: domain.FetchOptions{
			Proxy: proxy, CookiesFile: cookies, Streams: domain.StreamsSeparate,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path) // #nosec G304 -- path is created in this test's temporary directory
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"proxy-secret", "cookie-secret", proxy, cookies} {
		if strings.Contains(string(data), marker) {
			t.Fatalf("database contains fetch secret %q", marker)
		}
	}
	if enqueued.Options.Fetch.Proxy != "" || enqueued.Options.Fetch.CookiesFile != "" ||
		enqueued.Options.Fetch.Streams != domain.StreamsSeparate {
		t.Fatalf("durable options = %+v", enqueued.Options.Fetch)
	}
}

func TestExpiredLeaseBecomesRunnable(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	queued, err := store.Enqueue(t.Context(), domain.Job{URL: "https://example.test/video/1"})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	leased, ok, err := store.Lease(t.Context(), "first", time.Minute)
	if err != nil || !ok {
		t.Fatalf("first lease: ok=%t err=%v", ok, err)
	}
	leased.State = domain.JobDownloading
	leased.Identifier = "example-1"
	if err := store.Update(t.Context(), leased); err != nil {
		t.Fatalf("update: %v", err)
	}
	now = now.Add(2 * time.Minute)
	recovered, ok, err := store.Lease(t.Context(), "second", time.Minute)
	if err != nil || !ok {
		t.Fatalf("recovery lease: ok=%t err=%v", ok, err)
	}
	if recovered.ID != queued.ID || recovered.LeaseOwner != "second" {
		t.Fatalf("recovered = %+v, want job %q owned by second", recovered, queued.ID)
	}
	if recovered.State != domain.JobLeased {
		t.Fatalf("state = %q, want leased", recovered.State)
	}
	if recovered.Identifier != "example-1" {
		t.Fatalf("identifier = %q, want preserved progress", recovered.Identifier)
	}
}

func TestJobHeartbeatAndRetry(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/video/1"})
	job := mustLease(t, store, "worker")
	job.State = domain.JobUploading
	if err := store.Update(t.Context(), job); err != nil {
		t.Fatalf("update: %v", err)
	}
	now = now.Add(45 * time.Second)
	if err := store.Heartbeat(t.Context(), job.ID, job.LeaseOwner, 2*time.Minute); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	renewed, err := store.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatalf("get renewed: %v", err)
	}
	wantExpiry := now.Add(2 * time.Minute)
	if !renewed.LeaseExpires.Equal(wantExpiry) {
		t.Fatalf("lease expiry = %s, want %s", renewed.LeaseExpires, wantExpiry)
	}

	updated := renewed
	updated.ErrorKind = "network"
	updated.ErrorMessage = "temporary failure"
	retryAt := now.Add(5 * time.Minute)
	if err := store.Fail(t.Context(), updated, retryAt); err != nil {
		t.Fatalf("fail with retry: %v", err)
	}
	failed, err := store.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatalf("get failed: %v", err)
	}
	if failed.State != domain.JobQueued || failed.Attempts != 1 {
		t.Fatalf("retry state = %q attempts %d", failed.State, failed.Attempts)
	}
	if !failed.NotBefore.Equal(retryAt) || failed.LeaseOwner != "" {
		t.Fatalf("retry schedule = %s owner %q", failed.NotBefore, failed.LeaseOwner)
	}
}

func TestCancelInvalidatesLease(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/video/1"})
	retried := mustLease(t, store, "worker")
	if err := store.Cancel(t.Context(), retried.ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if err := store.Heartbeat(t.Context(), retried.ID, retried.LeaseOwner, time.Minute); !errors.Is(err, domain.ErrJobLeaseLost) {
		t.Fatalf("heartbeat after cancel = %v, want ErrJobLeaseLost", err)
	}
	cancelled, err := store.Get(t.Context(), retried.ID)
	if err != nil {
		t.Fatalf("get cancelled: %v", err)
	}
	if cancelled.State != domain.JobCancelled {
		t.Fatalf("state = %q, want cancelled", cancelled.State)
	}
	if cancelled.FinishedAt.IsZero() {
		t.Fatal("finished time is zero")
	}
}

func TestListAndStatsArePersistent(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "state", "jobs.sqlite")
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	for _, suffix := range []string{"a", "b", "c"} {
		mustEnqueue(t, store, domain.Job{
			URL:    "https://example.test/" + suffix,
			UserID: 7,
		})
	}
	one := mustLease(t, store, "worker")
	one.State = domain.JobDone
	one.ItemURL = "https://archive.org/details/example-1"
	one.Identifier = "example-1"
	if err := store.Complete(t.Context(), one); err != nil {
		t.Fatalf("complete: %v", err)
	}
	two := mustLease(t, store, "worker")
	two.ErrorKind = "test"
	two.ErrorMessage = "terminal"
	if err := store.Fail(t.Context(), two, time.Time{}); err != nil {
		t.Fatalf("terminal fail: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	list := mustList(t, reopened, domain.JobFilter{UserID: 7}, domain.JobPage{Limit: 2})
	if len(list) != 2 {
		t.Fatalf("list length = %d, want 2", len(list))
	}
	queued := mustList(t, reopened,
		domain.JobFilter{States: []domain.JobState{domain.JobQueued}}, domain.JobPage{})
	if len(queued) != 1 || queued[0].State != domain.JobQueued {
		t.Fatalf("queued = %+v", queued)
	}
	requireStats(t, reopened, 3, domain.JobDone, domain.JobFailed, domain.JobQueued)
}

func TestDatabasePermissions(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "state", "jobs.sqlite")
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat database: %v", err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("database mode = %o, want 600", got)
		}
		dirInfo, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatalf("stat database directory: %v", err)
		}
		if got := dirInfo.Mode().Perm(); got != 0o700 {
			t.Fatalf("database directory mode = %o, want 700", got)
		}
	}
}

func TestListRejectsInvalidPageAndStableOrdering(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time {
		now = now.Add(time.Second)
		return now
	})
	var want []string
	for _, url := range []string{"https://example.test/one", "https://example.test/two", "https://example.test/three"} {
		job, err := store.Enqueue(t.Context(), domain.Job{URL: url})
		if err != nil {
			t.Fatalf("enqueue: %v", err)
		}
		want = append(want, job.ID)
	}
	jobs, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{Limit: 10})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	got := make([]string, len(jobs))
	for i := range jobs {
		got[i] = jobs[i].ID
	}
	if len(got) != len(want) {
		t.Fatalf("listed %d jobs, want %d", len(got), len(want))
	}
	// Created-at order is newest first; IDs are a tiebreaker, not the primary key.
	if jobs[0].URL != "https://example.test/three" || jobs[2].URL != "https://example.test/one" {
		t.Fatalf("job order = %q, %q, %q", jobs[0].URL, jobs[1].URL, jobs[2].URL)
	}
	if _, err := store.List(context.Background(), domain.JobFilter{}, domain.JobPage{Limit: -1}); err == nil {
		t.Fatal("negative limit was accepted")
	}
}

func TestRetryRequeuesTerminalJob(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/video"})
	job := mustLease(t, store, "worker")
	job.ErrorKind = "network"
	job.ErrorMessage = "temporary"
	if err := store.Fail(t.Context(), job, time.Time{}); err != nil {
		t.Fatalf("fail: %v", err)
	}
	retryAt := now.Add(time.Hour)
	if err := store.Retry(t.Context(), job.ID, retryAt); err != nil {
		t.Fatalf("retry: %v", err)
	}
	queued, err := store.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if queued.State != domain.JobQueued || !queued.NotBefore.Equal(retryAt) {
		t.Fatalf("retried job = state %q at %s", queued.State, queued.NotBefore)
	}
	if queued.ErrorKind != "" || queued.ErrorMessage != "" || queued.LeaseOwner != "" {
		t.Fatalf("retry retained failure or lease: %+v", queued)
	}
	now = retryAt
	retried := mustLease(t, store, "worker-2")
	if retried.ID != job.ID || retried.Attempts != 2 {
		t.Fatalf("retry lease = %q attempt %d", retried.ID, retried.Attempts)
	}
}

func TestBlockedJobCanBeCancelled(t *testing.T) {
	t.Parallel()

	store := openTestStore(t, time.Now)
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/video"})
	job := mustLease(t, store, "worker")
	job.State = domain.JobBlocked
	job.ErrorKind = "bot_check"
	if err := store.Complete(t.Context(), job); err != nil {
		t.Fatalf("block: %v", err)
	}
	if err := store.Cancel(t.Context(), job.ID); err != nil {
		t.Fatalf("cancel blocked job: %v", err)
	}
	updated, err := store.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if updated.State != domain.JobCancelled {
		t.Fatalf("state = %q, want cancelled", updated.State)
	}
}

func TestStoreRejectsInvalidArguments(t *testing.T) {
	t.Parallel()

	store := openTestStore(t, time.Now)
	job := mustEnqueue(t, store, domain.Job{URL: "https://example.test/video"})

	tests := []struct {
		name string
		call func() error
	}{
		{"empty URL", func() error {
			_, err := store.Enqueue(t.Context(), domain.Job{})
			return err
		}},
		{"empty owner", func() error {
			_, _, err := store.Lease(t.Context(), "", time.Minute)
			return err
		}},
		{"zero ttl", func() error {
			_, _, err := store.Lease(t.Context(), "worker", 0)
			return err
		}},
		{"heartbeat ttl", func() error {
			return store.Heartbeat(t.Context(), job.ID, "worker", 0)
		}},
		{"update terminal", func() error {
			return store.Update(t.Context(), domain.Job{ID: job.ID, State: domain.JobDone})
		}},
		{"complete active", func() error {
			return store.Complete(t.Context(), domain.Job{ID: job.ID, State: domain.JobLeased})
		}},
		{"negative offset", func() error {
			_, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{Offset: -1})
			return err
		}},
		{"large page", func() error {
			_, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{Limit: maxListLimit + 1})
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(); err == nil {
				t.Fatal("operation succeeded")
			}
		})
	}

	leased := mustLease(t, store, "worker")
	stale := leased
	stale.LeaseOwner = "someone-else"
	stale.State = domain.JobDownloading
	updates := []func() error{
		func() error { return store.Heartbeat(t.Context(), stale.ID, stale.LeaseOwner, time.Minute) },
		func() error { return store.Update(t.Context(), stale) },
		func() error {
			return store.Complete(t.Context(), func() domain.Job {
				stale.State = domain.JobDone
				return stale
			}())
		},
		func() error { return store.Fail(t.Context(), stale, time.Now()) },
	}
	for i, update := range updates {
		if err := update(); !errors.Is(err, domain.ErrJobLeaseLost) {
			t.Errorf("stale update %d = %v, want ErrJobLeaseLost", i, err)
		}
	}
}

func TestStoreReportsMissingJobs(t *testing.T) {
	t.Parallel()

	store := openTestStore(t, time.Now)
	if _, err := store.Get(t.Context(), "missing"); !errors.Is(err, domain.ErrJobNotFound) {
		t.Fatalf("get = %v, want ErrJobNotFound", err)
	}
	if err := store.Retry(t.Context(), "missing", time.Now()); !errors.Is(err, domain.ErrJobNotFound) {
		t.Fatalf("retry = %v, want ErrJobNotFound", err)
	}
	if err := store.Cancel(t.Context(), "missing"); !errors.Is(err, domain.ErrJobNotFound) {
		t.Fatalf("cancel = %v, want ErrJobNotFound", err)
	}
	_, ok, err := store.Lease(t.Context(), "worker", time.Minute)
	if err != nil || ok {
		t.Fatalf("empty lease: ok=%t err=%v", ok, err)
	}
	stats, err := store.Stats(t.Context())
	if err != nil {
		t.Fatalf("empty stats: %v", err)
	}
	if stats.Total != 0 || len(stats.ByState) != 0 {
		t.Fatalf("empty stats = %+v", stats)
	}
}

func TestListFiltersByChatQueryAndState(t *testing.T) {
	t.Parallel()

	store := openTestStore(t, time.Now)
	first := mustEnqueue(t, store, domain.Job{
		URL:    "https://example.test/alpha",
		UserID: 7,
		ChatID: 9,
	})
	mustEnqueue(t, store, domain.Job{
		URL:    "https://example.test/beta",
		UserID: 7,
		ChatID: 10,
	})
	lease := mustLease(t, store, "worker")
	lease.State = domain.JobSkipped
	if err := store.Complete(t.Context(), lease); err != nil {
		t.Fatalf("complete: %v", err)
	}

	jobs, err := store.List(t.Context(), domain.JobFilter{
		States: []domain.JobState{domain.JobQueued, domain.JobSkipped},
		UserID: 7,
		ChatID: 10,
		Query:  "beta",
	}, domain.JobPage{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(jobs) != 1 || jobs[0].URL != "https://example.test/beta" {
		t.Fatalf("filtered jobs = %+v", jobs)
	}
	jobs, err = store.List(t.Context(), domain.JobFilter{Query: first.ID}, domain.JobPage{})
	if err != nil {
		t.Fatalf("list by ID: %v", err)
	}
	if len(jobs) != 1 || jobs[0].ID != first.ID {
		t.Fatalf("jobs by ID = %+v", jobs)
	}
}

func TestStoreRejectsMalformedPersistedData(t *testing.T) {
	t.Parallel()

	store := openTestStore(t, time.Now)
	job := mustEnqueue(t, store, domain.Job{URL: "https://example.test/video"})
	if _, err := store.db.ExecContext(t.Context(), `UPDATE jobs SET options = '{' WHERE id = ?`, job.ID); err != nil {
		t.Fatalf("corrupt options: %v", err)
	}
	if _, err := store.Get(t.Context(), job.ID); err == nil {
		t.Fatal("malformed options decoded")
	}
	if _, err := store.db.ExecContext(t.Context(),
		`UPDATE jobs SET options = '{}', created_at = 'not-time' WHERE id = ?`, job.ID); err != nil {
		t.Fatalf("corrupt time: %v", err)
	}
	if _, err := store.Get(t.Context(), job.ID); err == nil {
		t.Fatal("malformed time decoded")
	}
}

func TestOpenRejectsBadTargetsAndClock(t *testing.T) {
	t.Parallel()

	if _, err := Open(t.Context(), ""); err == nil {
		t.Fatal("empty path accepted")
	}
	parentFile := filepath.Join(t.TempDir(), "parent")
	if err := os.WriteFile(parentFile, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("write parent: %v", err)
	}
	if _, err := Open(t.Context(), filepath.Join(parentFile, "jobs.sqlite")); err == nil {
		t.Fatal("database below a file accepted")
	}
	if _, err := Open(t.Context(), filepath.Join(t.TempDir(), "jobs.sqlite"), WithNow(nil)); err == nil {
		t.Fatal("nil clock accepted")
	}
	pathIsDirectory := t.TempDir()
	if _, err := Open(t.Context(), pathIsDirectory); err == nil {
		t.Fatal("directory as database accepted")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Open(cancelled, filepath.Join(t.TempDir(), "cancelled.sqlite")); err == nil {
		t.Fatal("cancelled database connection accepted")
	}
}

func TestOpenRejectsNewerSchema(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "jobs.sqlite")
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := store.db.ExecContext(t.Context(), `PRAGMA user_version = 999`); err != nil {
		t.Fatalf("set schema version: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := Open(t.Context(), path); err == nil {
		t.Fatal("newer database schema was accepted")
	}
}

func TestClosedStoreSurfacesDatabaseErrors(t *testing.T) {
	t.Parallel()

	store := openTestStore(t, time.Now)
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := store.Enqueue(t.Context(), domain.Job{URL: "https://example.test/video"}); err == nil {
		t.Error("enqueue succeeded on a closed database")
	}
	if _, _, err := store.Lease(t.Context(), "worker", time.Minute); err == nil {
		t.Error("lease succeeded on a closed database")
	}
	if _, err := store.Get(t.Context(), "id"); err == nil {
		t.Error("get succeeded on a closed database")
	}
	if _, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{}); err == nil {
		t.Error("list succeeded on a closed database")
	}
	if _, err := store.Stats(t.Context()); err == nil {
		t.Error("stats succeeded on a closed database")
	}
	job := domain.Job{
		ID:         "id",
		LeaseOwner: "worker",
		State:      domain.JobDownloading,
	}
	if err := store.Heartbeat(t.Context(), job.ID, job.LeaseOwner, time.Minute); err == nil {
		t.Error("heartbeat succeeded on a closed database")
	}
	if err := store.Update(t.Context(), job); err == nil {
		t.Error("update succeeded on a closed database")
	}
	job.State = domain.JobDone
	if err := store.Complete(t.Context(), job); err == nil {
		t.Error("complete succeeded on a closed database")
	}
	if err := store.Fail(t.Context(), job, time.Time{}); err == nil {
		t.Error("fail succeeded on a closed database")
	}
	if err := store.Retry(t.Context(), job.ID, time.Now()); err == nil {
		t.Error("retry succeeded on a closed database")
	}
	if err := store.Cancel(t.Context(), job.ID); err == nil {
		t.Error("cancel succeeded on a closed database")
	}
}

func openTestStore(t *testing.T, now func() time.Time) *Store {
	t.Helper()
	store, err := Open(t.Context(), filepath.Join(t.TempDir(), "jobs.sqlite"), WithNow(now))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func mustEnqueue(t *testing.T, store *Store, job domain.Job) domain.Job {
	t.Helper()
	stored, err := store.Enqueue(t.Context(), job)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	return stored
}

func mustLease(t *testing.T, store *Store, owner string) domain.Job {
	t.Helper()
	job, ok, err := store.Lease(t.Context(), owner, time.Minute)
	if err != nil || !ok {
		t.Fatalf("lease: ok=%t err=%v", ok, err)
	}
	return job
}

func mustList(t *testing.T, store *Store, filter domain.JobFilter, page domain.JobPage) []domain.Job {
	t.Helper()
	jobs, err := store.List(t.Context(), filter, page)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	return jobs
}

func requireStats(t *testing.T, store *Store, total int64, states ...domain.JobState) {
	t.Helper()
	stats, err := store.Stats(t.Context())
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if stats.Total != total {
		t.Fatalf("stats total = %d, want %d", stats.Total, total)
	}
	for _, state := range states {
		if stats.ByState[state] != 1 {
			t.Fatalf("stats %s = %d, want 1", state, stats.ByState[state])
		}
	}
}
