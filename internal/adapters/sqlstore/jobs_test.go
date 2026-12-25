package sqlstore

import (
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const streamURL = "https://www.youtube.com/watch?v=aaaaaaaaaaa"

func TestEnqueueConvertsKindOfJobThatIsNotRunning(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		from      domain.JobKind
		requested domain.JobKind
		blocked   bool
		running   bool
		segment   string // "", "waiting" or "uploaded"
		want      domain.JobKind
	}{
		{name: "ended stream becomes a video", from: domain.JobLive, requested: domain.JobVideo, want: domain.JobVideo},
		{name: "waiting video becomes live", from: domain.JobVideo, requested: domain.JobLive, want: domain.JobLive},
		{name: "blocked live becomes a video", from: domain.JobLive, requested: domain.JobVideo, blocked: true, want: domain.JobVideo},
		{name: "blocked video becomes live", from: domain.JobVideo, requested: domain.JobLive, blocked: true, want: domain.JobLive},
		{name: "running live stays live", from: domain.JobLive, requested: domain.JobVideo, running: true, want: domain.JobLive},
		{name: "running video stays a video", from: domain.JobVideo, requested: domain.JobLive, running: true, want: domain.JobVideo},
		{name: "live with uploaded segments stays live", from: domain.JobLive, requested: domain.JobVideo, segment: "uploaded", want: domain.JobLive},
		{name: "live with a segment on disk stays live", from: domain.JobLive, requested: domain.JobVideo, segment: "waiting", want: domain.JobLive},
		{name: "blocked live with a segment on disk stays blocked", from: domain.JobLive, requested: domain.JobVideo, blocked: true, segment: "waiting", want: domain.JobLive},
		{name: "unstated kind changes nothing", from: domain.JobLive, requested: "", want: domain.JobLive},
		{name: "same kind stays blocked", from: domain.JobVideo, requested: domain.JobVideo, blocked: true, want: domain.JobVideo},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
			store := openTestStore(t, func() time.Time { return now })
			first := mustEnqueue(t, store, domain.Job{
				URL: streamURL, Kind: tt.from, UserID: 7, ChatID: 9,
				Options: domain.JobOptions{Collection: "mine"},
			})
			before := prepareExistingJob(t, store, first, tt.blocked, tt.running, tt.segment)

			due := now.Add(time.Hour)
			got := mustEnqueue(t, store, domain.Job{
				URL: streamURL, Kind: tt.requested, NotBefore: due, UserID: 8,
				Options: domain.JobOptions{Collection: "other"},
			})
			stored, err := store.Get(t.Context(), first.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Existing || got.ID != first.ID || got.Kind != tt.want || stored.Kind != tt.want {
				t.Fatalf("returned %+v, stored kind %q; want the existing job as %q", got, stored.Kind, tt.want)
			}
			if stored.UserID != 7 || stored.Options.Collection != "mine" || stored.Identifier != before.Identifier {
				t.Fatalf("owner, options or identifier changed: %+v", stored)
			}
			if tt.want == tt.from {
				requireUnchangedJob(t, stored, before)
				return
			}
			requireFreshJob(t, got, due)
			requireFreshJob(t, stored, due)
		})
	}
}

func requireUnchangedJob(t *testing.T, job, before domain.Job) {
	t.Helper()
	if job.State != before.State || job.Attempts != before.Attempts ||
		job.ErrorKind != before.ErrorKind || !job.NotBefore.Equal(before.NotBefore) {
		t.Fatalf("unconverted job changed: %+v, was %+v", job, before)
	}
}

func requireFreshJob(t *testing.T, job domain.Job, due time.Time) {
	t.Helper()
	if job.State != domain.JobQueued || job.Attempts != 0 || job.ErrorKind != "" ||
		job.ErrorMessage != "" || !job.NotBefore.Equal(due) || !job.FinishedAt.IsZero() {
		t.Fatalf("converted job is not fresh and runnable: %+v", job)
	}
}

// prepareExistingJob gives a fresh job some history and returns it.
func prepareExistingJob(t *testing.T, store *Store, job domain.Job, blocked, running bool, segment string) domain.Job {
	t.Helper()
	if segment != "" {
		at := time.Date(2026, time.December, 10, 11, 0, 0, 0, time.UTC)
		if err := store.SaveLiveSegment(t.Context(), domain.LiveSegment{
			JobID: job.ID, Sequence: 1, Name: "s-000001.mkv", StartedAt: at, EndedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
		if segment == "uploaded" {
			if err := store.MarkLiveSegmentUploaded(t.Context(), job.ID, 1, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	leased := mustLease(t, store, "worker")
	leased.Identifier = "youtube-aaaaaaaaaaa"
	leased.ErrorKind, leased.ErrorMessage = "unknown", "earlier failure"
	var err error
	switch {
	case running:
		leased.State = domain.JobDownloading
		err = store.Update(t.Context(), leased)
	case blocked:
		leased.State = domain.JobBlocked
		err = store.Complete(t.Context(), leased)
	default:
		err = store.Fail(t.Context(), leased, leased.CreatedAt.Add(time.Minute))
	}
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

func TestEnqueueMovesWaitingStreamForward(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	scheduled := now.Add(48 * time.Hour)
	for _, tt := range []struct {
		name      string
		kind      domain.JobKind
		errorKind string // of an earlier run, "" when there was none
		failed    bool
		blocked   bool
		requested domain.JobKind
		due       time.Time
		want      time.Time
	}{
		{name: "never ran, runs now", kind: domain.JobLive, requested: domain.JobLive, want: now},
		{name: "found it unstarted, runs now", kind: domain.JobLive, errorKind: "stream_not_started", requested: domain.JobLive, want: now},
		{name: "new time is earlier", kind: domain.JobLive, requested: domain.JobLive, due: now.Add(time.Hour), want: now.Add(time.Hour)},
		{name: "new time is later", kind: domain.JobLive, requested: domain.JobLive, due: now.Add(72 * time.Hour), want: scheduled},
		{name: "waits after a failure", kind: domain.JobLive, errorKind: "unknown", requested: domain.JobLive, want: scheduled},
		{name: "waits after a failed look at the stream", kind: domain.JobLive, errorKind: "stream_not_started", failed: true,
			requested: domain.JobLive, want: scheduled},
		{name: "waits for the site", kind: domain.JobLive, errorKind: "bot_check", requested: domain.JobLive, want: scheduled},
		{name: "blocked", kind: domain.JobLive, errorKind: "stream_not_started", blocked: true, requested: domain.JobLive, want: scheduled},
		{name: "unstated kind", kind: domain.JobLive, want: scheduled},
		{name: "ordinary video", kind: domain.JobVideo, requested: domain.JobVideo, want: scheduled},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := now.Add(-time.Hour)
			store := openTestStore(t, func() time.Time { return clock })
			job := domain.Job{URL: streamURL, Kind: tt.kind}
			if tt.errorKind == "" {
				job.NotBefore = scheduled
			}
			mustEnqueue(t, store, job)
			if tt.errorKind != "" {
				leased := mustLease(t, store, "worker")
				leased.ErrorKind = tt.errorKind
				release := store.Defer
				if tt.failed {
					release = store.Fail
				}
				err := release(t.Context(), leased, scheduled)
				if tt.blocked {
					clock = scheduled
					leased = mustLease(t, store, "worker")
					leased.State = domain.JobBlocked
					err = errors.Join(err, store.Complete(t.Context(), leased))
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			clock = now
			got := mustEnqueue(t, store, domain.Job{URL: streamURL, Kind: tt.requested, NotBefore: tt.due})
			stored, err := store.Get(t.Context(), got.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Existing || !got.NotBefore.Equal(tt.want) || !stored.NotBefore.Equal(tt.want) {
				t.Fatalf("job is due at %s, stored %s, want %s", got.NotBefore, stored.NotBefore, tt.want)
			}
			if tt.blocked != (stored.State == domain.JobBlocked) {
				t.Fatalf("state = %s", stored.State)
			}
		})
	}
}

func TestEnqueueRejectsUnknownKind(t *testing.T) {
	store := openTestStore(t, time.Now)
	if _, err := store.Enqueue(t.Context(), domain.Job{URL: streamURL, Kind: "audio"}); err == nil {
		t.Fatal("unknown job kind accepted")
	}
}

func TestLeaseSelectsKindsAndSkipsRunningJobs(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	video := mustEnqueue(t, store, domain.Job{URL: "https://example.test/video"})
	live := mustEnqueue(t, store, domain.Job{URL: "https://example.test/live", Kind: domain.JobLive})
	lease := func(filter ports.LeaseFilter) (domain.Job, bool) {
		t.Helper()
		job, ok, err := store.Lease(t.Context(), "worker", time.Minute, filter)
		if err != nil {
			t.Fatal(err)
		}
		return job, ok
	}
	onlyLive := []domain.JobKind{domain.JobLive}
	if job, ok := lease(ports.LeaseFilter{Kinds: onlyLive, Except: []string{live.ID}}); ok {
		t.Fatalf("leased a job that is still running: %+v", job)
	}
	if job, ok := lease(ports.LeaseFilter{Kinds: onlyLive}); !ok || job.ID != live.ID {
		t.Fatalf("live lease = %+v %t", job, ok)
	}
	if job, ok := lease(ports.LeaseFilter{Kinds: onlyLive}); ok {
		t.Fatalf("live worker took %+v", job)
	}
	if job, ok := lease(ports.LeaseFilter{Kinds: []domain.JobKind{domain.JobVideo, domain.JobLive}}); !ok || job.ID != video.ID {
		t.Fatalf("mixed lease = %+v %t", job, ok)
	}
	now = now.Add(2 * time.Minute)
	if job, ok := lease(ports.LeaseFilter{Except: []string{video.ID, live.ID}}); ok {
		t.Fatalf("expired lease of a running job was taken: %+v", job)
	}
}

func TestLeaseRunsJobsInTheOrderTheyBecameDue(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	now := start
	store := openTestStore(t, func() time.Time { return now })
	// Observed jobs carry a due time; submitted jobs do not.
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/observed", NotBefore: start})
	now = start.Add(time.Second)
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/submitted"})
	now = start.Add(2 * time.Second)
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/deferred", NotBefore: start.Add(3 * time.Second)})
	now = start.Add(4 * time.Second)
	mustEnqueue(t, store, domain.Job{URL: "https://example.test/newest"})
	now = start.Add(5 * time.Second)
	for _, want := range []string{"observed", "submitted", "deferred", "newest"} {
		if job := mustLease(t, store, "worker"); job.URL != "https://example.test/"+want {
			t.Fatalf("leased %s, want %s", job.URL, want)
		}
	}
}

func TestOwnerKeepsExpiredLeaseUntilTakeover(t *testing.T) {
	t.Parallel()

	writes := map[string]func(*Store, domain.Job) error{
		"heartbeat": func(s *Store, job domain.Job) error {
			return s.Heartbeat(t.Context(), job.ID, job.LeaseOwner, time.Minute)
		},
		"update": func(s *Store, job domain.Job) error {
			job.State = domain.JobUploading
			return s.Update(t.Context(), job)
		},
		"complete": func(s *Store, job domain.Job) error {
			job.State = domain.JobDone
			return s.Complete(t.Context(), job)
		},
		"fail":  func(s *Store, job domain.Job) error { return s.Fail(t.Context(), job, job.CreatedAt) },
		"defer": func(s *Store, job domain.Job) error { return s.Defer(t.Context(), job, job.CreatedAt) },
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
			store := openTestStore(t, func() time.Time { return now })
			mustEnqueue(t, store, domain.Job{URL: "https://example.test/taken"})
			taken := mustLease(t, store, "asleep")
			now = now.Add(time.Second)
			mustEnqueue(t, store, domain.Job{URL: "https://example.test/kept"})
			kept := mustLease(t, store, "asleep")
			now = now.Add(time.Hour)
			if job := mustLease(t, store, "other"); job.ID != taken.ID {
				t.Fatalf("takeover leased %+v", job)
			}
			if err := write(store, taken); !errors.Is(err, domain.ErrJobLeaseLost) {
				t.Errorf("write after a takeover = %v, want ErrJobLeaseLost", err)
			}
			if err := write(store, kept); err != nil {
				t.Errorf("write by the only owner after a sleep = %v", err)
			}
		})
	}
}

func TestReleasePersistsAttemptBudgetAndWaitingTime(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, func() time.Time { return now })
	queued := mustEnqueue(t, store, domain.Job{URL: "https://example.test/budget"})
	for range 3 {
		if err := store.Fail(t.Context(), mustLease(t, store, "worker"), now); err != nil {
			t.Fatal(err)
		}
	}
	job := mustLease(t, store, "worker")
	if job.Attempts != 4 {
		t.Fatalf("attempts = %d, want 4", job.Attempts)
	}
	job.Attempts = 0
	if err := store.Fail(t.Context(), job, now); err != nil {
		t.Fatal(err)
	}
	job = mustLease(t, store, "worker")
	if job.Attempts != 1 {
		t.Fatalf("attempts after a reset = %d, want 1", job.Attempts)
	}
	since := now.Add(-time.Hour)
	job.StartedAt = since
	if err := store.Defer(t.Context(), job, now); err != nil {
		t.Fatal(err)
	}
	stored, err := store.Get(t.Context(), queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Attempts != 0 || !stored.StartedAt.Equal(since) {
		t.Fatalf("deferred job = %+v", stored)
	}
	if job = mustLease(t, store, "worker"); !job.StartedAt.Equal(since) {
		t.Fatalf("lease moved the waiting time to %s", job.StartedAt)
	}
}

// A retry of a job that is blocked because its item may be a leftover is the
// owner's word that the item was looked at. A video job that only found an
// item without a video never sent anything there, so its retry looks afresh
// too. Every other retry keeps the item.
func TestRetryForgetsItemOnlyAfterBlockInFrontOfAnItem(t *testing.T) {
	t.Parallel()

	const identifier, page = "youtube-aaaaaaaaaaa", "https://archive.org/details/youtube-aaaaaaaaaaa"
	for _, tt := range []struct {
		name     string
		jobKind  domain.JobKind
		state    domain.JobState
		kind     string
		cancel   bool // cancelled after it stopped
		wantItem bool
	}{
		{name: "ownership block", state: domain.JobBlocked, kind: "item_ownership_unverified"},
		{name: "item without a video", state: domain.JobBlocked, kind: "incomplete_item"},
		{name: "item without a video of a live job", jobKind: domain.JobLive, state: domain.JobBlocked,
			kind: "incomplete_item", wantItem: true},
		{name: "other block", state: domain.JobBlocked, kind: "data_cap", wantItem: true},
		{name: "block without a kind", state: domain.JobBlocked, wantItem: true},
		{name: "failed", state: domain.JobFailed, kind: "unknown", wantItem: true},
		{name: "failed with the kind of the block", state: domain.JobFailed, kind: "item_ownership_unverified", wantItem: true},
		{name: "spam verdict", state: domain.JobBlocked, kind: "archive_spam"},
		{name: "refused upload", state: domain.JobBlocked, kind: "archive_refused"},
		{name: "spam verdict on a live job", jobKind: domain.JobLive, state: domain.JobBlocked, kind: "archive_spam", wantItem: true},
		{name: "done", state: domain.JobDone},
		{name: "done live job", jobKind: domain.JobLive, state: domain.JobDone, wantItem: true},
		{name: "already archived", state: domain.JobSkipped, kind: "already_archived"},
		{name: "skipped for another reason", state: domain.JobSkipped, kind: "members_only", wantItem: true},
		{name: "failed with the kind of an item without a video", state: domain.JobFailed, kind: "incomplete_item",
			wantItem: true},
		{name: "ownership block that was cancelled", state: domain.JobBlocked, kind: "item_ownership_unverified",
			cancel: true, wantItem: true},
		{name: "item without a video that was cancelled", state: domain.JobBlocked, kind: "incomplete_item",
			cancel: true, wantItem: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store := openTestStore(t, time.Now)
			mustEnqueue(t, store, domain.Job{URL: streamURL, Kind: tt.jobKind})
			job := mustLease(t, store, "worker")
			job.State, job.ErrorKind, job.ErrorMessage = tt.state, tt.kind, "why it stopped"
			job.Identifier, job.ItemURL = identifier, page
			if err := store.Complete(t.Context(), job); err != nil {
				t.Fatal(err)
			}
			if tt.cancel {
				if err := store.Cancel(t.Context(), job.ID); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.Retry(t.Context(), job.ID, time.Time{}); err != nil {
				t.Fatal(err)
			}
			retried := mustLease(t, store, "worker")
			wantIdentifier, wantPage := "", ""
			if tt.wantItem {
				wantIdentifier, wantPage = identifier, page
			}
			if retried.ID != job.ID || retried.Identifier != wantIdentifier || retried.ItemURL != wantPage ||
				retried.ErrorKind != "" || retried.ErrorMessage != "" || retried.Attempts != 1 {
				t.Fatalf("retried job = %+v, want item %q at %q and a fresh start", retried, wantIdentifier, wantPage)
			}
		})
	}
}
