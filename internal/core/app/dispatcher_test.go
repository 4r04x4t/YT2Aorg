package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/budget"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type dispatchRunnerFunc func(context.Context, []string, Options) (Report, error)

func (f dispatchRunnerFunc) ArchiveMany(ctx context.Context, urls []string, opts Options) (Report, error) {
	return f(ctx, urls, opts)
}

type recordingJobStore struct {
	ports.JobStore

	mu         sync.Mutex
	updates    []domain.JobState
	heartbeats int
	heartbeat  error
}

func (s *recordingJobStore) Update(ctx context.Context, job domain.Job) error {
	s.mu.Lock()
	s.updates = append(s.updates, job.State)
	s.mu.Unlock()
	return s.JobStore.Update(ctx, job)
}

func (s *recordingJobStore) Heartbeat(ctx context.Context, id, owner string, ttl time.Duration) error {
	s.mu.Lock()
	s.heartbeats++
	err := s.heartbeat
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.JobStore.Heartbeat(ctx, id, owner, ttl)
}

func (s *recordingJobStore) counts() ([]domain.JobState, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domain.JobState(nil), s.updates...), s.heartbeats
}

type heartbeatSignalStore struct {
	ports.JobStore
	renewed chan struct{}
}

type failingCooldownStore struct {
	ports.JobStore
	readErr  error
	deferErr error
	cancel   context.CancelFunc
}

func (s *failingCooldownStore) PauseSite(context.Context, string, time.Time) error { return nil }

func (s *failingCooldownStore) PausedUntil(context.Context, string) (time.Time, bool, error) {
	if s.cancel != nil {
		s.cancel()
	}
	return time.Time{}, false, s.readErr
}

func (s *failingCooldownStore) Defer(ctx context.Context, job domain.Job, notBefore time.Time) error {
	if s.deferErr != nil {
		return s.deferErr
	}
	return s.JobStore.Defer(ctx, job, notBefore)
}

func (s *heartbeatSignalStore) Heartbeat(ctx context.Context, id, owner string, ttl time.Duration) error {
	if err := s.JobStore.Heartbeat(ctx, id, owner, ttl); err != nil {
		return err
	}
	select {
	case s.renewed <- struct{}{}:
	default:
	}
	return nil
}

type recordingNotifier struct {
	mu       sync.Mutex
	progress []domain.JobState
	terminal []domain.JobState
	err      error
}

func (n *recordingNotifier) Progress(_ context.Context, job *domain.Job) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.progress = append(n.progress, job.State)
	return n.err
}

func (n *recordingNotifier) Complete(_ context.Context, job *domain.Job) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.terminal = append(n.terminal, job.State)
	return n.err
}

func (n *recordingNotifier) counts() ([]domain.JobState, []domain.JobState) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]domain.JobState(nil), n.progress...), append([]domain.JobState(nil), n.terminal...)
}

type checkingCompletionNotifier struct {
	onComplete func(context.Context, *domain.Job) error
}

func (n checkingCompletionNotifier) Progress(context.Context, *domain.Job) error { return nil }

func (n checkingCompletionNotifier) Complete(ctx context.Context, job *domain.Job) error {
	return n.onComplete(ctx, job)
}

func TestDispatcherNotifiesOnlyAfterPersistingCompletion(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	queued := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/ordered"})
	called := 0
	d := Dispatcher{
		Store: store,
		Owner: "worker",
		Notifier: checkingCompletionNotifier{onComplete: func(ctx context.Context, job *domain.Job) error {
			called++
			stored, err := store.Get(ctx, job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.State != domain.JobDone || stored.ItemURL != "https://archive.org/details/example" {
				t.Fatalf("notification before durable completion: state=%q item=%q", stored.State, stored.ItemURL)
			}
			return nil
		}},
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
				return Report{Results: []Result{{
					URL: queued.URL, Status: StatusDone, ItemURL: "https://archive.org/details/example",
				}}}, nil
			}), nil
		},
	}
	if handled, err := d.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
	if called != 1 {
		t.Fatalf("completion notifications = %d, want 1", called)
	}
}

func TestDispatcherDoesNotNotifyWhenCompletionLosesLease(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	queued := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/cancel-before-complete"})
	notifier := &recordingNotifier{}
	d := Dispatcher{
		Store:    store,
		Owner:    "worker",
		Notifier: notifier,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(ctx context.Context, _ []string, _ Options) (Report, error) {
				if err := store.Cancel(ctx, queued.ID); err != nil {
					t.Fatal(err)
				}
				return Report{Results: []Result{{URL: queued.URL, Status: StatusDone}}}, nil
			}), nil
		},
	}
	handled, err := d.DispatchNext(t.Context())
	if !handled || !errors.Is(err, domain.ErrJobLeaseLost) {
		t.Fatalf("dispatch: handled=%t err=%v, want lease lost", handled, err)
	}
	_, terminal := notifier.counts()
	if len(terminal) != 0 {
		t.Fatalf("completion notifications for cancelled job = %v", terminal)
	}
	stored, err := store.Get(t.Context(), queued.ID)
	if err != nil || stored.State != domain.JobCancelled {
		t.Fatalf("cancelled job = %v, %v", stored.State, err)
	}
}

type failingCompletionStore struct {
	ports.JobStore
	err error
}

func (s failingCompletionStore) Complete(context.Context, domain.Job) error {
	return s.err
}

func TestDispatcherDoesNotNotifyWhenCompletionPersistenceFails(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	queued := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/persist-error"})
	persistErr := errors.New("storage unavailable")
	notifier := &recordingNotifier{}
	d := Dispatcher{
		Store:    failingCompletionStore{JobStore: store, err: persistErr},
		Owner:    "worker",
		Wait:     noWait,
		Notifier: notifier,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
				return Report{Results: []Result{{URL: queued.URL, Status: StatusDone}}}, nil
			}), nil
		},
	}
	handled, err := d.DispatchNext(t.Context())
	if !handled || !errors.Is(err, persistErr) {
		t.Fatalf("dispatch: handled=%t err=%v, want persistence error", handled, err)
	}
	_, terminal := notifier.counts()
	if len(terminal) != 0 {
		t.Fatalf("completion notifications after persistence failure = %v", terminal)
	}
}

type recoveryResult struct {
	options domain.JobOptions
	changed bool
}

type fakeRecovery struct {
	result recoveryResult
	err    error
	calls  int
}

func (r *fakeRecovery) Prepare(_ context.Context, _ domain.Job) (domain.JobOptions, bool, error) {
	r.calls++
	return r.result.options, r.result.changed, r.err
}

func TestDispatcherRunsOneJobAndRenewsLease(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	recording := &recordingJobStore{JobStore: store}
	queued := mustDispatchEnqueue(t, store, domain.Job{
		URL: "https://example.test/video/1",
		Options: domain.JobOptions{
			Collection: "preservation",
		},
		UserID: 7,
		ChatID: 9,
	})
	notifier := &recordingNotifier{}
	d := Dispatcher{
		Store:          recording,
		Owner:          "worker-1",
		LeaseTTL:       200 * time.Millisecond,
		HeartbeatEvery: 10 * time.Millisecond,
		MaxAttempts:    3,
		BackoffBase:    time.Minute,
		BackoffMax:     10 * time.Minute,
		Notifier:       notifier,
		Now:            func() time.Time { return now },
		Jitter:         func(time.Duration) time.Duration { return 0 },
		RunnerFactory: func(_ context.Context, job domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(_ context.Context, urls []string, opts Options) (Report, error) {
				if len(urls) != 1 || urls[0] != queued.URL {
					t.Fatalf("URLs = %v, want %q", urls, queued.URL)
				}
				if opts.Collection != "preservation" || job.UserID != 7 {
					t.Fatalf("job snapshot changed: options %+v job %+v", opts, job)
				}
				for _, event := range []EventKind{EventChecking, EventDownloading, EventUploading, EventVerifying} {
					onEvent(Event{Kind: event, URL: queued.URL, Identifier: "example-1", Title: "A title"})
				}
				time.Sleep(35 * time.Millisecond)
				return Report{Results: []Result{{
					URL:        queued.URL,
					Identifier: "example-1",
					Title:      "A title",
					Status:     StatusDone,
					ItemURL:    "https://archive.org/details/example-1",
				}}}, nil
			}), nil
		},
	}

	handled, err := d.DispatchNext(t.Context())
	if err != nil || !handled {
		t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
	stored, err := store.Get(t.Context(), queued.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	updates, heartbeats := recording.counts()
	requireJobResult(t, stored, domain.JobDone, 1, "example-1")
	wantUpdates := []domain.JobState{
		domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying,
	}
	requireJobStates(t, updates, wantUpdates)
	if heartbeats == 0 {
		t.Fatal("lease was not heartbeated")
	}
	progress, terminal := notifier.counts()
	requireJobStates(t, progress, wantUpdates)
	requireJobStates(t, terminal, []domain.JobState{domain.JobDone})
}

//nolint:gocyclo // Table-driving 1 and 3 real dispatchers keeps the lease invariant in one test.
func TestDispatcherConcurrentWorkersUseDurableLeases(t *testing.T) {
	for _, workers := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d workers", workers), func(t *testing.T) {
			store := openDispatchStore(t, time.Now)
			const jobs = 6
			for i := range jobs {
				mustDispatchEnqueue(t, store, domain.Job{
					URL: fmt.Sprintf("https://example.test/concurrent/%d", i),
				})
			}
			started := make(chan string, workers)
			release := make(chan struct{})
			claimed := make(map[string]int)
			var mu sync.Mutex
			results := make(chan error, workers)
			for worker := range workers {
				dispatcher := Dispatcher{
					Store:    store,
					Owner:    fmt.Sprintf("worker-%d", worker),
					LeaseTTL: time.Minute,
					RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
						return dispatchRunnerFunc(func(
							_ context.Context,
							urls []string,
							_ Options,
						) (Report, error) {
							url := urls[0]
							mu.Lock()
							claimed[url]++
							count := claimed[url]
							mu.Unlock()
							if count != 1 {
								return Report{}, fmt.Errorf("job %s claimed %d times", url, count)
							}
							select {
							case started <- url:
							default:
							}
							<-release
							return Report{Results: []Result{{URL: url, Status: StatusDone}}}, nil
						}), nil
					},
				}
				go func() {
					for {
						handled, err := dispatcher.DispatchNext(t.Context())
						if err != nil {
							results <- err
							return
						}
						if !handled {
							results <- nil
							return
						}
					}
				}()
			}
			for range workers {
				select {
				case <-started:
				case <-time.After(time.Second):
					t.Fatal("not all workers reached the lease barrier")
				}
			}
			close(release)
			for range workers {
				if err := <-results; err != nil {
					t.Fatal(err)
				}
			}
			completed, err := store.List(t.Context(), domain.JobFilter{
				States: []domain.JobState{domain.JobDone},
			}, domain.JobPage{})
			if err != nil {
				t.Fatal(err)
			}
			if len(completed) != jobs || len(claimed) != jobs {
				t.Fatalf("completed=%d claimed=%d, want %d", len(completed), len(claimed), jobs)
			}
		})
	}
}

func TestDispatcherBotCheckLadderUsesFakeClock(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	job := mustDispatchEnqueue(t, store, domain.Job{
		URL: "https://www.youtube.com/watch?v=abc123",
		Options: domain.JobOptions{Fetch: domain.FetchOptions{
			SleepRequests: time.Second,
		}},
	})
	recovery := &fakeRecovery{result: recoveryResult{
		changed: true,
		options: domain.JobOptions{Fetch: domain.FetchOptions{
			Proxy:         "socks5://recovery:stored-secret@203.0.113.20:1080",
			SleepRequests: 2 * time.Second,
		}},
	}}
	runtimeProxy := "socks5://runtime:runtime-secret@203.0.113.20:1080"
	notifier := &recordingNotifier{}
	runs := 0
	d := Dispatcher{
		Store:       store,
		Owner:       "worker",
		LeaseTTL:    time.Minute,
		MaxAttempts: 3,
		BackoffBase: time.Minute,
		BackoffMax:  10 * time.Minute,
		Recovery:    recovery,
		Notifier:    notifier,
		RuntimeFetch: domain.FetchOptions{
			Proxy: runtimeProxy,
		},
		Now:    func() time.Time { return now },
		Jitter: func(time.Duration) time.Duration { return time.Second },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(_ context.Context, _ []string, opts Options) (Report, error) {
				runs++
				if runs == 3 && opts.Fetch.Proxy != runtimeProxy {
					t.Fatal("third bot-check retry did not use the runtime proxy")
				}
				return Report{Results: []Result{{
					URL: job.URL, Status: StatusBlocked, Err: domain.ErrBotCheck,
				}}}, nil
			}), nil
		},
	}

	dispatch := func() domain.Job {
		t.Helper()
		handled, err := d.DispatchNext(t.Context())
		if err != nil || !handled {
			t.Fatalf("dispatch: handled=%t err=%v", handled, err)
		}
		stored, err := store.Get(t.Context(), job.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		return stored
	}

	first := dispatch()
	requireRetryAt(t, first, now.Add(time.Hour+time.Second))
	if first.Options.Fetch.SleepRequests != 2*time.Second {
		t.Fatalf("first retry request sleep = %s, want 2s", first.Options.Fetch.SleepRequests)
	}
	if recovery.calls != 0 {
		t.Fatalf("recovery called on backoff step: %d", recovery.calls)
	}

	now = first.NotBefore
	second := dispatch()
	wantSecond := now.Add(2*time.Hour + time.Second)
	requireRetryAt(t, second, wantSecond)
	if recovery.calls != 1 || second.Options.Fetch.Proxy != "" {
		t.Fatalf("recovery calls=%d proxy=%q", recovery.calls, second.Options.Fetch.Proxy)
	}

	now = second.NotBefore
	third := dispatch()
	if third.State != domain.JobBlocked || third.ErrorKind != "bot_check" {
		t.Fatalf("third attempt = state %q kind %q", third.State, third.ErrorKind)
	}
	_, terminal := notifier.counts()
	requireJobStates(t, terminal, []domain.JobState{domain.JobBlocked})
}

func TestDispatcherMapsTerminalResultsAndRetriesFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		result     Result
		runErr     error
		wantState  domain.JobState
		wantKind   string
		maxAttempt int
	}{
		{
			name:      "dry-run plan",
			result:    Result{Status: StatusPlanned},
			wantState: domain.JobBlocked,
			wantKind:  "dry_run_plan",
		},
		{
			name:      "already archived",
			result:    Result{Status: StatusSkipped, Err: domain.ErrAlreadyArchived},
			wantState: domain.JobSkipped,
			wantKind:  "already_archived",
		},
		{
			name:      "age restricted",
			result:    Result{Status: StatusBlocked, Err: domain.ErrAgeRestricted},
			wantState: domain.JobBlocked,
			wantKind:  "age_restricted",
		},
		{
			name:      "data cap",
			result:    Result{Status: StatusBlocked, Err: domain.ErrDataCap},
			wantState: domain.JobBlocked,
			wantKind:  "data_cap",
		},
		{
			name:      "retryable failure",
			result:    Result{Status: StatusFailed, Err: errors.New("temporary network failure")},
			wantState: domain.JobQueued,
			wantKind:  "unknown",
		},
		{
			name:       "terminal failure",
			result:     Result{Status: StatusFailed, Err: errors.New("still failing")},
			wantState:  domain.JobFailed,
			wantKind:   "unknown",
			maxAttempt: 1,
		},
		{
			name:       "runner failure",
			runErr:     errors.New("runner unavailable"),
			wantState:  domain.JobFailed,
			wantKind:   "unknown",
			maxAttempt: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
			store := openDispatchStore(t, func() time.Time { return now })
			queued := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/" + tt.name})
			maxAttempts := 3
			if tt.maxAttempt > 0 {
				maxAttempts = tt.maxAttempt
			}
			d := Dispatcher{
				Store:       store,
				Owner:       "worker",
				LeaseTTL:    time.Minute,
				MaxAttempts: maxAttempts,
				BackoffBase: time.Minute,
				Now:         func() time.Time { return now },
				Jitter:      func(time.Duration) time.Duration { return 0 },
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
					return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
						rep := Report{}
						if tt.result.Status != "" {
							tt.result.URL = queued.URL
							rep.Results = []Result{tt.result}
						}
						return rep, tt.runErr
					}), nil
				},
			}
			handled, err := d.DispatchNext(t.Context())
			if err != nil || !handled {
				t.Fatalf("dispatch: handled=%t err=%v", handled, err)
			}
			stored, err := store.Get(t.Context(), queued.ID)
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			if stored.State != tt.wantState || stored.ErrorKind != tt.wantKind {
				t.Fatalf("stored = state %q kind %q, want %q %q",
					stored.State, stored.ErrorKind, tt.wantState, tt.wantKind)
			}
		})
	}
}

func TestDispatcherRunStopsAndReportsWaitErrors(t *testing.T) {
	t.Parallel()

	t.Run("cancel while idle", func(t *testing.T) {
		store := openDispatchStore(t, time.Now)
		ctx, cancel := context.WithCancel(t.Context())
		d := Dispatcher{
			Store: store,
			Owner: "worker",
			RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
				t.Fatal("runner called while queue is empty")
				return nil, nil
			},
			Wait: func(context.Context, time.Duration) error {
				cancel()
				return nil
			},
		}
		if err := d.Run(ctx); err != nil {
			t.Fatalf("run: %v", err)
		}
	})

	t.Run("wait failure", func(t *testing.T) {
		store := openDispatchStore(t, time.Now)
		clockErr := errors.New("clock stopped")
		d := Dispatcher{
			Store: store,
			Owner: "worker",
			RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
				return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
					return Report{}, nil
				}), nil
			},
			Wait: func(context.Context, time.Duration) error { return clockErr },
		}
		if err := d.Run(t.Context()); !errors.Is(err, clockErr) {
			t.Fatalf("run = %v, want clock error", err)
		}
	})
}

func TestDispatcherRunContinuesAfterPerJobFailure(t *testing.T) {
	t.Parallel()

	base := openDispatchStore(t, time.Now)
	for i := range 2 {
		mustDispatchEnqueue(t, base, domain.Job{
			URL: fmt.Sprintf("https://example.test/per-job/%d", i),
		})
	}
	store := &failFirstCompleteStore{JobStore: base}
	ctx, cancel := context.WithCancel(t.Context())
	runs := 0
	d := Dispatcher{
		Store: store,
		Owner: "worker",
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(_ context.Context, urls []string, _ Options) (Report, error) {
				runs++
				if runs == 2 {
					cancel()
				}
				return Report{Results: []Result{{
					URL: urls[0], Status: StatusDone,
				}}}, nil
			}), nil
		},
	}
	if err := d.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if !store.failed {
		t.Fatal("per-job complete was not exercised")
	}
	if runs != 2 {
		t.Fatalf("runner calls = %d, want 2", runs)
	}
}

type failFirstCompleteStore struct {
	ports.JobStore
	failed bool
}

func (s *failFirstCompleteStore) Complete(ctx context.Context, job domain.Job) error {
	if !s.failed {
		s.failed = true
		return fmt.Errorf("persist first result: %w", domain.ErrJobLeaseLost)
	}
	return s.JobStore.Complete(ctx, job)
}

func TestDispatcherValidatesDependencies(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	validFactory := func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
		return nil, errors.New("not used")
	}
	tests := []struct {
		name string
		make func() *Dispatcher
	}{
		{name: "store", make: func() *Dispatcher {
			return &Dispatcher{Owner: "worker", RunnerFactory: validFactory}
		}},
		{name: "factory", make: func() *Dispatcher {
			return &Dispatcher{Store: store, Owner: "worker"}
		}},
		{name: "owner", make: func() *Dispatcher {
			return &Dispatcher{Store: store, RunnerFactory: validFactory}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.make().DispatchNext(t.Context()); err == nil {
				t.Fatal("invalid dispatcher succeeded")
			}
		})
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	empty := Dispatcher{}
	if handled, err := empty.DispatchNext(cancelled); handled || err != nil {
		t.Fatalf("cancelled dispatch = handled %t err %v", handled, err)
	}
}

func TestDispatcherPausesOtherJobsForBlockedSite(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	first := mustDispatchEnqueue(t, store, domain.Job{URL: "https://www.youtube.com/watch?v=one"})
	now = now.Add(time.Second)
	second := mustDispatchEnqueue(t, store, domain.Job{URL: "https://www.youtube.com/watch?v=two"})
	runs := 0
	d := Dispatcher{
		Store:       store,
		Owner:       "worker",
		LeaseTTL:    time.Minute,
		MaxAttempts: 3,
		BackoffBase: time.Minute,
		Now:         func() time.Time { return now },
		Jitter:      func(time.Duration) time.Duration { return 0 },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
				runs++
				return Report{Results: []Result{{
					URL: first.URL, Status: StatusBlocked, Err: domain.ErrBotCheck,
				}}}, nil
			}), nil
		},
	}
	if handled, err := d.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("first dispatch: handled=%t err=%v", handled, err)
	}
	if handled, err := d.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("second dispatch: handled=%t err=%v", handled, err)
	}
	stored, err := store.Get(t.Context(), second.ID)
	if err != nil {
		t.Fatalf("get second: %v", err)
	}
	if stored.State != domain.JobQueued || !stored.NotBefore.Equal(now.Add(time.Hour)) {
		t.Fatalf("second job = state %q at %s", stored.State, stored.NotBefore)
	}
	if stored.Attempts != 0 {
		t.Fatalf("paused lease counted as attempt: %d", stored.Attempts)
	}
	if runs != 1 {
		t.Fatalf("runner calls = %d, want 1 while site is paused", runs)
	}
}

func TestDispatcherWorkersShareSiteCooldown(t *testing.T) {
	t.Parallel()

	cooldown := &SiteCooldown{}
	first := Dispatcher{Cooldown: cooldown}
	second := Dispatcher{Cooldown: cooldown}
	until := time.Date(2026, time.December, 10, 13, 0, 0, 0, time.UTC)
	first.pauseSite(t.Context(), "https://www.youtube.com/watch?v=one", until)
	if got, ok := second.pausedUntil("https://www.youtube.com/watch?v=two"); !ok || !got.Equal(until) {
		t.Fatalf("shared cooldown = %s %t, want %s", got, ok, until)
	}
}

func TestDispatcherReloadsPersistedSiteCooldown(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	first := Dispatcher{Store: store, Cooldown: &SiteCooldown{}}
	until := now.Add(2 * time.Hour)
	first.pauseSite(t.Context(), "https://www.youtube.com/watch?v=one", until)

	second := Dispatcher{Store: store, Cooldown: &SiteCooldown{}}
	got, paused, err := second.durablePausedUntil(
		t.Context(), "https://music.youtube.com/watch?v=two")
	if err != nil || !paused || !got.Equal(until) {
		t.Fatalf("reloaded cooldown = %s %t %v", got, paused, err)
	}
}

func TestDispatcherReleasesJobWhenCooldownReadFails(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancelled=%t", cancelled), func(t *testing.T) {
			now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
			store := openDispatchStore(t, func() time.Time { return now })
			job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://youtube.com/watch?v=one"})
			readErr := errors.New("cooldown unavailable")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			failing := &failingCooldownStore{JobStore: store, readErr: readErr}
			if cancelled {
				failing.cancel = cancel
			}
			var logs bytes.Buffer
			d := Dispatcher{
				Store: failing, Owner: "worker", Now: func() time.Time { return now },
				Logger: slog.New(slog.NewTextHandler(&logs, nil)),
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
					t.Fatal("runner must not start when cooldown is unknown")
					return nil, nil
				},
			}
			handled, err := d.DispatchNext(ctx)
			if !handled || !errors.Is(err, readErr) {
				t.Fatalf("dispatch: handled=%t err=%v", handled, err)
			}
			stored, err := store.Get(t.Context(), job.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := now.Add(d.pollInterval())
			if cancelled {
				want = now
			}
			if stored.State != domain.JobQueued || stored.Attempts != 0 || !stored.NotBefore.Equal(want) {
				t.Fatalf("job after cooldown read failure = %+v, want queued at %s without attempts", stored, want)
			}
			if !strings.Contains(logs.String(), "site cooldown lookup failed") {
				t.Fatalf("cooldown failure was not logged: %s", logs.String())
			}
		})
	}
}

func TestDispatcherReportsCooldownDeferralFailure(t *testing.T) {
	store := openDispatchStore(t, time.Now)
	mustDispatchEnqueue(t, store, domain.Job{URL: "https://youtube.com/watch?v=one"})
	readErr := errors.New("cooldown unavailable")
	deferErr := errors.New("deferral unavailable")
	var logs bytes.Buffer
	d := Dispatcher{
		Store: &failingCooldownStore{JobStore: store, readErr: readErr, deferErr: deferErr}, Owner: "worker",
		Wait:   noWait,
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			t.Fatal("runner must not start when cooldown is unknown")
			return nil, nil
		},
	}
	handled, err := d.DispatchNext(t.Context())
	if !handled || !errors.Is(err, readErr) || !errors.Is(err, deferErr) {
		t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
	if !strings.Contains(logs.String(), "job release failed after cooldown lookup") {
		t.Fatalf("release failure was not logged: %s", logs.String())
	}
}

func TestDispatcherResumesAfterCooldownStoreRecovers(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://youtube.com/watch?v=one"})
	readErr := errors.New("cooldown unavailable")
	failing := &failingCooldownStore{JobStore: store, readErr: readErr}
	runs := 0
	d := Dispatcher{
		Store: failing, Owner: "worker", MaxAttempts: 1, Now: func() time.Time { return now },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			runs++
			return dispatchRunnerFunc(func(_ context.Context, urls []string, _ Options) (Report, error) {
				return Report{Results: []Result{{URL: urls[0], Status: StatusDone}}}, nil
			}), nil
		},
	}
	for range 3 {
		handled, err := d.DispatchNext(t.Context())
		if !handled || !errors.Is(err, readErr) {
			t.Fatalf("dispatch during outage: handled=%t err=%v", handled, err)
		}
		now = now.Add(d.pollInterval())
	}
	failing.readErr = nil
	if handled, err := d.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("dispatch after recovery: handled=%t err=%v", handled, err)
	}
	stored, err := store.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if runs != 1 || stored.State != domain.JobDone || stored.Attempts != 1 {
		t.Fatalf("job after recovery = %+v, runs=%d", stored, runs)
	}
}

func TestDispatcherRefreshesExpiredCachedCooldown(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	first := Dispatcher{Store: store, Cooldown: &SiteCooldown{}, Now: func() time.Time { return now }}
	other := Dispatcher{Store: store, Cooldown: &SiteCooldown{}, Now: func() time.Time { return now }}
	first.pauseSite(t.Context(), "https://youtube.com/watch?v=one", now.Add(time.Hour))
	now = now.Add(2 * time.Hour)
	want := now.Add(3 * time.Hour)
	other.pauseSite(t.Context(), "https://youtube.com/watch?v=two", want)

	got, paused, err := first.durablePausedUntil(t.Context(), "https://m.youtube.com/watch?v=three")
	if err != nil || !paused || !got.Equal(want) {
		t.Fatalf("refreshed cooldown = %s %t %v, want %s", got, paused, err, want)
	}
}

func TestDispatcherHandlesHeartbeatFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		heartbeatErr error
		wantErr      bool
	}{
		{name: "lease lost", heartbeatErr: domain.ErrJobLeaseLost},
		{name: "store failure", heartbeatErr: errors.New("database unavailable"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := openDispatchStore(t, time.Now)
			recording := &recordingJobStore{JobStore: store, heartbeat: tt.heartbeatErr}
			mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/video"})
			d := Dispatcher{
				Store:          recording,
				Owner:          "worker",
				LeaseTTL:       50 * time.Millisecond,
				HeartbeatEvery: time.Millisecond,
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
					return dispatchRunnerFunc(func(ctx context.Context, _ []string, _ Options) (Report, error) {
						<-ctx.Done()
						return Report{}, ctx.Err()
					}), nil
				},
			}
			handled, err := d.DispatchNext(t.Context())
			if !handled {
				t.Fatal("no job handled")
			}
			if (err != nil) != tt.wantErr {
				t.Fatalf("dispatch error = %v, wantErr %t", err, tt.wantErr)
			}
		})
	}
}

func TestDispatcherReleasesCancelledJob(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	queued := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/video"})
	ctx, cancel := context.WithCancel(t.Context())
	d := Dispatcher{
		Store:       store,
		Owner:       "worker",
		LeaseTTL:    time.Minute,
		MaxAttempts: 3,
		Now:         func() time.Time { return now },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
				cancel()
				return Report{}, context.Canceled
			}), nil
		},
	}
	handled, err := d.DispatchNext(ctx)
	if err != nil || !handled {
		t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
	stored, err := store.Get(t.Context(), queued.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if stored.State != domain.JobQueued || stored.ErrorKind != "cancelled" ||
		!stored.NotBefore.Equal(now) || stored.Attempts != 0 {
		t.Fatalf("released job = %+v", stored)
	}
}

func TestDispatcherCapsCrashTakeoversWithoutRunning(t *testing.T) {
	now := time.Date(2026, time.December, 10, 15, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	queued := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/crash-loop"})
	for attempt := 1; attempt <= 2; attempt++ {
		job, ok, err := store.Lease(t.Context(), fmt.Sprintf("crash-%d", attempt), time.Minute)
		if err != nil || !ok {
			t.Fatalf("lease %d: ok=%t err=%v", attempt, ok, err)
		}
		job.ErrorKind = "cancelled"
		if err := store.Fail(t.Context(), job, now); err != nil {
			t.Fatal(err)
		}
	}
	runs := 0
	d := Dispatcher{
		Store: store, Owner: "worker", LeaseTTL: time.Minute, MaxAttempts: 2,
		Now: func() time.Time { return now },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			runs++
			return nil, errors.New("must not run")
		},
	}
	handled, err := d.DispatchNext(t.Context())
	if err != nil || !handled {
		t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
	stored, err := store.Get(t.Context(), queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if runs != 0 || stored.State != domain.JobFailed || stored.Attempts != 3 {
		t.Fatalf("crash cap: runs=%d job=%+v", runs, stored)
	}
}

func TestDispatcherFinalizesCompletedResultDuringShutdown(t *testing.T) {
	store := openDispatchStore(t, time.Now)
	queued := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/final"})
	ctx, cancel := context.WithCancel(t.Context())
	d := Dispatcher{
		Store: store, Owner: "worker", LeaseTTL: time.Minute,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
				cancel()
				return Report{Results: []Result{{
					URL: queued.URL, Status: StatusDone, ItemURL: "https://archive.org/details/final",
				}}}, nil
			}), nil
		},
	}
	handled, err := d.DispatchNext(ctx)
	if err != nil || !handled {
		t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
	stored, err := store.Get(t.Context(), queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != domain.JobDone || stored.ItemURL == "" {
		t.Fatalf("shutdown result = %+v", stored)
	}
}

func TestDispatcherDefersDataCapUntilReset(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	queued := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/data-cap"})
	resetAt := now.Add(12 * time.Hour)
	d := Dispatcher{
		Store: store, Owner: "worker", LeaseTTL: time.Minute,
		Now: func() time.Time { return now },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
				return Report{Results: []Result{{
					URL: queued.URL, Status: StatusBlocked,
					Err: &dataCapRetryError{retryAt: resetAt, message: "data cap reached"},
				}}}, nil
			}), nil
		},
	}
	handled, err := d.DispatchNext(t.Context())
	if err != nil || !handled {
		t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
	stored, err := store.Get(t.Context(), queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != domain.JobQueued || stored.Attempts != 0 ||
		!stored.NotBefore.Equal(resetAt) || stored.ErrorKind != "data_cap" {
		t.Fatalf("data-cap deferral = %+v", stored)
	}
}

func TestDispatcherRetriesWhenDataCapBoundaryAlreadyPassed(t *testing.T) {
	now := time.Date(2026, time.December, 11, 0, 0, 1, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/data-cap-rollover"})
	d := Dispatcher{
		Store: store, Owner: "worker", Now: func() time.Time { return now },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
				return Report{Results: []Result{{
					URL: job.URL, Status: StatusBlocked,
					Err: &dataCapRetryError{retryAt: now.Add(-time.Second), message: "data cap reached"},
				}}}, nil
			}), nil
		},
	}
	handled, err := d.DispatchNext(t.Context())
	if err != nil || !handled {
		t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
	stored, err := store.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != domain.JobQueued || stored.Attempts != 0 ||
		!stored.NotBefore.Equal(now.Add(d.pollInterval())) {
		t.Fatalf("expired-boundary deferral = %+v", stored)
	}
}

func TestDispatcherDefersUploadWhenDownloadUsesRemainingBudget(t *testing.T) {
	now := time.Date(2026, time.December, 10, 10, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
	e := newEnv()
	info := e.resolver.infos[videoURL]
	info.FilesizeApprox = 1
	info.Availability = "public"
	e.resolver.infos[videoURL] = info
	e.downloader.infos[videoURL] = info
	archiver := e.archiver(t)
	archiver.Budget = budget.New(filepath.Join(t.TempDir(), "usage.json"), 50, budget.Day,
		budget.WithClock(func() time.Time { return now }))
	d := Dispatcher{
		Store: store, Owner: "worker", Now: func() time.Time { return now },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return archiver, nil
		},
	}
	handled, err := d.DispatchNext(t.Context())
	if err != nil || !handled {
		t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
	stored, err := store.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantRetry := time.Date(2026, time.December, 11, 0, 0, 0, 0, time.UTC)
	if stored.State != domain.JobQueued || stored.Attempts != 0 || stored.ErrorKind != "data_cap" ||
		!stored.NotBefore.Equal(wantRetry) || len(e.archive.uploaded) != 0 {
		t.Fatalf("upload deferral = %+v, uploads=%d", stored, len(e.archive.uploaded))
	}
}

func TestDispatcherPausesBetweenSameSiteJobs(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	for i, raw := range []string{
		"https://www.youtube.com/watch?v=one",
		"https://m.youtube.com/watch?v=two",
		"https://vimeo.com/three",
	} {
		mustDispatchEnqueue(t, store, domain.Job{URL: raw})
		now = now.Add(time.Duration(i+1) * time.Second)
	}
	var sequence []string
	d := Dispatcher{
		Store: store, Owner: "worker", LeaseTTL: time.Minute,
		Pause: func(context.Context) error {
			sequence = append(sequence, "pause")
			return nil
		},
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(_ context.Context, urls []string, _ Options) (Report, error) {
				sequence = append(sequence, urls[0])
				return Report{Results: []Result{{URL: urls[0], Status: StatusDone}}}, nil
			}), nil
		},
	}
	for range 3 {
		handled, err := d.DispatchNext(t.Context())
		if err != nil || !handled {
			t.Fatalf("dispatch: handled=%t err=%v", handled, err)
		}
	}
	want := "https://www.youtube.com/watch?v=one,pause,https://m.youtube.com/watch?v=two,https://vimeo.com/three"
	if got := strings.Join(sequence, ","); got != want {
		t.Fatalf("dispatch order = %q, want %q", got, want)
	}
}

func TestDispatcherWorkersPauseBetweenSameSiteJobs(t *testing.T) {
	store := openDispatchStore(t, time.Now)
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	started := make(chan string, 2)
	paused := make(chan struct{}, 1)
	release := make(chan struct{})
	done := make(chan error, 2)
	factory := func(_ context.Context, _ domain.Job, _ func(Event)) (ArchiveJobRunner, error) {
		return dispatchRunnerFunc(func(ctx context.Context, urls []string, _ Options) (Report, error) {
			started <- urls[0]
			<-ctx.Done()
			return Report{}, ctx.Err()
		}), nil
	}
	pause := func(ctx context.Context) error {
		paused <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	pacer := &SitePacer{}
	first := &Dispatcher{Store: store, Owner: "first", RunnerFactory: factory, Pause: pause, Pacer: pacer}
	second := &Dispatcher{Store: store, Owner: "second", RunnerFactory: factory, Pause: pause, Pacer: pacer}
	mustDispatchEnqueue(t, store, domain.Job{URL: "https://youtube.com/watch?v=one"})
	workers.Add(1)
	go func() {
		defer workers.Done()
		_, err := first.DispatchNext(ctx)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first worker did not start")
	}
	mustDispatchEnqueue(t, store, domain.Job{URL: "https://m.youtube.com/watch?v=two"})
	workers.Add(1)
	go func() {
		defer workers.Done()
		_, err := second.DispatchNext(ctx)
		done <- err
	}()
	select {
	case <-paused:
	case url := <-started:
		t.Fatalf("second worker started %s without the shared pause", url)
	case <-time.After(5 * time.Second):
		t.Fatal("second worker did not reach the shared pause")
	}
	close(release)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("second worker did not start after the pause")
	}
	cancel()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatalf("dispatch: %v", err)
		}
	}
}

func TestSitePacerAllowsOtherSitesAndCancelsWaiters(t *testing.T) {
	pacer := &SitePacer{}
	testCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	unexpectedPause := func(context.Context) error { return errors.New("unexpected pause") }
	if err := pacer.wait(testCtx, "youtube.com", unexpectedPause); err != nil {
		t.Fatal(err)
	}
	paused := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- pacer.wait(testCtx, "youtube.com", func(ctx context.Context) error {
			close(paused)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-paused:
	case <-testCtx.Done():
		t.Fatal("same-site pause did not start")
	}
	if err := pacer.wait(testCtx, "vimeo.com", unexpectedPause); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(testCtx)
	cancel()
	if err := pacer.wait(ctx, "youtube.com", unexpectedPause); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait = %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestDispatcherRechecksCooldownAfterSharedPause(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://youtube.com/watch?v=two"})
	pacer := &SitePacer{}
	if err := pacer.wait(t.Context(), "youtube.com", func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	until := now.Add(time.Hour)
	ran := false
	d := Dispatcher{
		Store: store, Owner: "worker", Pacer: pacer, Cooldown: &SiteCooldown{},
		Now: func() time.Time { return now },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			ran = true
			return nil, errors.New("unexpected runner")
		},
	}
	d.Pause = func(ctx context.Context) error {
		d.pauseSite(ctx, job.URL, until)
		return nil
	}
	handled, err := d.DispatchNext(t.Context())
	if err != nil || !handled || ran {
		t.Fatalf("dispatch: handled=%t ran=%t err=%v", handled, ran, err)
	}
	stored, err := store.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != domain.JobQueued || stored.Attempts != 0 || !stored.NotBefore.Equal(until) {
		t.Fatalf("cooldown deferral = %+v", stored)
	}
}

func TestDispatcherRenewsLeaseDuringPause(t *testing.T) {
	store := openDispatchStore(t, time.Now)
	mustDispatchEnqueue(t, store, domain.Job{URL: "https://www.youtube.com/watch?v=two"})
	signals := &heartbeatSignalStore{JobStore: store, renewed: make(chan struct{}, 1)}
	ran := false
	d := Dispatcher{
		Store: signals, Owner: "worker", LeaseTTL: 2 * time.Second, HeartbeatEvery: 10 * time.Millisecond,
		lastSite: "youtube.com",
		Pause: func(ctx context.Context) error {
			select {
			case <-signals.renewed:
				return nil
			case <-time.After(time.Second):
				return errors.New("lease was not renewed while pausing")
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			ran = true
			return dispatchRunnerFunc(func(_ context.Context, urls []string, _ Options) (Report, error) {
				return Report{Results: []Result{{URL: urls[0], Status: StatusDone}}}, nil
			}), nil
		},
	}
	handled, err := d.DispatchNext(t.Context())
	if err != nil || !handled || !ran {
		t.Fatalf("dispatch: handled=%t ran=%t err=%v", handled, ran, err)
	}
}

func TestDispatcherReleasesJobWhenPauseIsCancelled(t *testing.T) {
	store := openDispatchStore(t, time.Now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://www.youtube.com/watch?v=two"})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ran := false
	d := Dispatcher{
		Store: store, Owner: "worker", LeaseTTL: time.Minute, lastSite: "youtube.com",
		Pause: func(ctx context.Context) error {
			cancel()
			return ctx.Err()
		},
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			ran = true
			return nil, errors.New("unexpected runner")
		},
	}
	handled, err := d.DispatchNext(ctx)
	if err != nil || !handled || ran {
		t.Fatalf("dispatch: handled=%t ran=%t err=%v", handled, ran, err)
	}
	stored, err := store.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != domain.JobQueued || stored.Attempts != 0 {
		t.Fatalf("cancelled pause left job %+v", stored)
	}
}

func TestDispatcherDefersJobWhenPauseFails(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://www.youtube.com/watch?v=two"})
	pauseErr := errors.New("pause failed")
	ran := false
	d := Dispatcher{
		Store: store, Owner: "worker", LeaseTTL: time.Minute, PollInterval: time.Minute,
		Now: func() time.Time { return now }, lastSite: "youtube.com",
		Pause: func(context.Context) error { return pauseErr },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			ran = true
			return nil, errors.New("unexpected runner")
		},
	}
	handled, err := d.DispatchNext(t.Context())
	if !errors.Is(err, pauseErr) || !handled || ran {
		t.Fatalf("dispatch: handled=%t ran=%t err=%v", handled, ran, err)
	}
	stored, err := store.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != domain.JobQueued || stored.Attempts != 0 || !stored.NotBefore.Equal(now.Add(time.Minute)) {
		t.Fatalf("failed pause left job %+v", stored)
	}
}

func TestDispatcherKeepsJobOutcomeWhenNotifierFails(t *testing.T) {
	t.Parallel()

	t.Run("progress notifier", func(t *testing.T) {
		var logs bytes.Buffer
		store := openDispatchStore(t, time.Now)
		queued := mustDispatchEnqueue(t, store, domain.Job{
			URL: "https://example.test/progress",
			Options: domain.JobOptions{Fetch: domain.FetchOptions{
				Proxy:       "socks5://proxy-user:proxy-secret@example.test:1080",
				CookiesFile: "/private/cookie-secret.txt",
			}},
		})
		notifyErr := errors.New("telegram token token-secret failed")
		d := Dispatcher{
			Store:       store,
			Owner:       "worker",
			LeaseTTL:    time.Minute,
			Notifier:    &recordingNotifier{err: notifyErr},
			Logger:      slog.New(slog.NewTextHandler(&logs, nil)),
			MaxAttempts: 3,
			RunnerFactory: func(_ context.Context, _ domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
				return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
					onEvent(Event{Kind: EventDownloading, Identifier: "video-id"})
					return Report{Results: []Result{{
						URL: queued.URL, Status: StatusDone, ItemURL: "https://archive.org/details/example",
					}}}, nil
				}), nil
			},
		}
		handled, err := d.DispatchNext(t.Context())
		if !handled || err != nil {
			t.Fatalf("dispatch: handled=%t err=%v", handled, err)
		}
		stored, err := store.Get(t.Context(), queued.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if stored.State != domain.JobDone {
			t.Fatalf("state = %q, want done", stored.State)
		}
		for _, field := range []string{queued.ID, "site=example.test", "identifier=video-id", "state=done"} {
			if !strings.Contains(logs.String(), field) {
				t.Fatalf("structured log lacks %q: %s", field, logs.String())
			}
		}
		for _, secret := range []string{"proxy-secret", "cookie-secret", "token-secret"} {
			if strings.Contains(logs.String(), secret) {
				t.Fatalf("structured log leaked %q: %s", secret, logs.String())
			}
		}
	})

	t.Run("terminal notifier", func(t *testing.T) {
		store := openDispatchStore(t, time.Now)
		queued := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/complete"})
		notifyErr := errors.New("telegram unavailable")
		d := Dispatcher{
			Store:       store,
			Owner:       "worker",
			LeaseTTL:    time.Minute,
			Notifier:    &recordingNotifier{err: notifyErr},
			MaxAttempts: 3,
			RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
				return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
					return Report{Results: []Result{{
						URL: queued.URL, Status: StatusDone, ItemURL: "https://archive.org/details/example",
					}}}, nil
				}), nil
			},
		}
		handled, err := d.DispatchNext(t.Context())
		if !handled || err != nil {
			t.Fatalf("dispatch: handled=%t err=%v", handled, err)
		}
		stored, err := store.Get(t.Context(), queued.ID)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if stored.State != domain.JobDone {
			t.Fatalf("state = %q, want done", stored.State)
		}
	})
}

func TestDispatcherRetriesRecoveryAdapterErrors(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	queued := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/recovery"})
	recoveryErr := errors.New("session store unavailable")
	d := Dispatcher{
		Store:       store,
		Owner:       "worker",
		LeaseTTL:    time.Minute,
		BackoffBase: time.Minute,
		MaxAttempts: 4,
		Recovery:    &fakeRecovery{err: recoveryErr},
		Now:         func() time.Time { return now },
		Jitter:      func(time.Duration) time.Duration { return 0 },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
				return Report{Results: []Result{{
					URL: queued.URL, Status: StatusBlocked, Err: domain.ErrBotCheck,
				}}}, nil
			}), nil
		},
	}
	if _, err := d.DispatchNext(t.Context()); err != nil {
		t.Fatalf("first dispatch: %v", err)
	}
	first, err := store.Get(t.Context(), queued.ID)
	if err != nil {
		t.Fatalf("get first: %v", err)
	}
	now = first.NotBefore
	handled, err := d.DispatchNext(t.Context())
	if !handled || !errors.Is(err, recoveryErr) {
		t.Fatalf("second dispatch: handled=%t err=%v", handled, err)
	}
	second, err := store.Get(t.Context(), queued.ID)
	if err != nil {
		t.Fatalf("get second: %v", err)
	}
	if second.State != domain.JobQueued {
		t.Fatalf("state = %q, want queued", second.State)
	}
}

func TestDispatcherRejectsMultipleVideosAndMissingResults(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		report Report
	}{
		{name: "missing"},
		{name: "multiple", report: Report{Results: []Result{{URL: "one"}, {URL: "two"}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := openDispatchStore(t, time.Now)
			queued := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/list"})
			d := Dispatcher{
				Store:       store,
				Owner:       "worker",
				LeaseTTL:    time.Minute,
				MaxAttempts: 1,
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
					return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
						return tt.report, nil
					}), nil
				},
			}
			if _, err := d.DispatchNext(t.Context()); err != nil {
				t.Fatalf("dispatch: %v", err)
			}
			stored, err := store.Get(t.Context(), queued.ID)
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			if stored.State != domain.JobFailed || stored.ErrorKind != "unknown" {
				t.Fatalf("stored = %+v", stored)
			}
		})
	}
}

func TestDispatcherBackoffAndSleep(t *testing.T) {
	t.Parallel()

	d := Dispatcher{
		BackoffBase: time.Second,
		BackoffMax:  4 * time.Second,
		Jitter:      func(maximum time.Duration) time.Duration { return maximum },
	}
	if got := d.backoff(10); got != 5*time.Second {
		t.Fatalf("backoff = %s, want 5s", got)
	}
	d.Jitter = func(time.Duration) time.Duration { return -time.Second }
	if got := d.backoff(1); got != time.Second {
		t.Fatalf("negative jitter changed backoff: %s", got)
	}
	tests := []struct {
		in   time.Duration
		want time.Duration
	}{
		{0, 2 * time.Second},
		{time.Second, 2 * time.Second},
		{time.Minute, time.Minute},
	}
	for _, tt := range tests {
		if got := slowerRequestSleep(tt.in); got != tt.want {
			t.Errorf("slowerRequestSleep(%s) = %s, want %s", tt.in, got, tt.want)
		}
	}
}

func TestDispatcherClassifiesErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		err  error
		want string
	}{
		{nil, ""},
		{domain.ErrAlreadyArchived, "already_archived"},
		{domain.ErrBotCheck, "bot_check"},
		{domain.ErrAgeRestricted, "age_restricted"},
		{domain.ErrAccessUnverified, "access_unverified"},
		{domain.ErrMembersOnly, "members_only"},
		{domain.ErrUnavailable, "unavailable"},
		{domain.ErrNeedsSpace, "needs_space"},
		{domain.ErrDataCap, "data_cap"},
		{errBusyUpload, "archive_busy"},
		{errBusyRefusal, "archive_busy"},
		{fmt.Errorf("%w: %w", domain.ErrIncompleteDownload, errBusyUpload), "archive_busy"},
		{fmt.Errorf("%w while the archive was busy: %w", domain.ErrDataCap, errBusyUpload), "data_cap"},
		{domain.ErrIncompleteDownload, "incomplete_download"},
		{domain.ErrIncompleteItem, "incomplete_item"},
		{domain.ErrItemOwnershipUnverified, "item_ownership_unverified"},
		{domain.ErrInvalidInfo, "invalid_info"},
		{domain.ErrUnsupportedURL, "unsupported_url"},
		{&domain.StreamNotStartedError{}, "stream_not_started"},
		{ErrLiveNotFinished, "live_not_finished"},
		{context.Canceled, "cancelled"},
		{errors.New("other"), "unknown"},
	}
	for _, tt := range tests {
		if got := jobErrorKind(tt.err); got != tt.want {
			t.Errorf("jobErrorKind(%v) = %q, want %q", tt.err, got, tt.want)
		}
	}
}

func TestDispatcherInjectsRuntimeFetchSecrets(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	queued := mustDispatchEnqueue(t, store, domain.Job{
		URL:        "https://example.test/runtime-fetch",
		Identifier: "persisted-item",
		ItemURL:    "https://archive.org/details/persisted-item",
		Options: domain.JobOptions{Fetch: domain.FetchOptions{
			Proxy:       "socks5://stored:stored-secret@example.test:1080",
			CookiesFile: "/stored/cookie-secret.txt",
		}},
	})
	runtimeFetch := domain.FetchOptions{
		Proxy:       "socks5://runtime:runtime-secret@example.test:1080",
		CookiesFile: "/runtime/runtime-cookie.txt",
	}
	var factorySawSecrets bool
	var runnerSawRuntime bool
	d := Dispatcher{
		Store:        store,
		Owner:        "worker",
		LeaseTTL:     time.Minute,
		MaxAttempts:  3,
		RuntimeFetch: runtimeFetch,
		RunnerFactory: func(_ context.Context, job domain.Job, _ func(Event)) (ArchiveJobRunner, error) {
			factorySawSecrets = job.Options.Fetch.Proxy != "" || job.Options.Fetch.CookiesFile != ""
			return dispatchRunnerFunc(func(_ context.Context, _ []string, options Options) (Report, error) {
				runnerSawRuntime = options.Fetch.Proxy == runtimeFetch.Proxy &&
					options.Fetch.CookiesFile == runtimeFetch.CookiesFile &&
					options.ResumeIdentifier == "" && options.UnverifiedItemIdentifier == "persisted-item"
				return Report{Results: []Result{{URL: queued.URL, Status: StatusDone}}}, nil
			}), nil
		},
	}
	handled, err := d.DispatchNext(t.Context())
	if err != nil || !handled {
		t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
	if factorySawSecrets {
		t.Fatal("runner factory received a persisted secret")
	}
	if !runnerSawRuntime {
		t.Fatal("archive runner did not receive runtime fetch secrets")
	}
}

func TestDispatcherDoesNotTrustPersistedIdentifierAsUploadOwnership(t *testing.T) {
	for _, stage := range []string{"download", "upload"} {
		t.Run(stage, func(t *testing.T) {
			now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
			store := openDispatchStore(t, func() time.Time { return now })
			job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
			e := newEnv()
			setInfo(e, func(info *domain.Info) { info.Availability = "public" })
			if stage == "download" {
				e.downloader.err = map[string]error{videoURL: errors.New("download interrupted")}
			} else {
				e.archive.uploadErr = errors.New("upload interrupted")
			}
			archiver := e.archiver(t)
			d := Dispatcher{
				Store: store, Owner: "worker", LeaseTTL: time.Minute, MaxAttempts: 3,
				Now: func() time.Time { return now },
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
					return archiver, nil
				},
			}
			handled, err := d.DispatchNext(t.Context())
			if err != nil || !handled {
				t.Fatalf("first dispatch: handled=%t err=%v", handled, err)
			}
			stored, err := store.Get(t.Context(), job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.State != domain.JobQueued || stored.Identifier != "youtube-aaaaaaaaaaa" {
				t.Fatalf("failed %s did not persist identifier: %+v", stage, stored)
			}
			e.archive.existing[stored.Identifier] = domain.ExistingItem{
				Identifier: stored.Identifier, HasMedia: true,
			}
			now = stored.NotBefore.Add(time.Second)
			handled, err = d.DispatchNext(t.Context())
			if err != nil || !handled {
				t.Fatalf("retry: handled=%t err=%v", handled, err)
			}
			stored, err = store.Get(t.Context(), job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.State != domain.JobBlocked || stored.ErrorKind != "item_ownership_unverified" ||
				len(e.downloader.downloaded) != 1 || len(e.archive.uploaded) != 0 {
				t.Fatalf("unsafe retry: job=%+v downloads=%d uploads=%d",
					stored, len(e.downloader.downloaded), len(e.archive.uploaded))
			}
		})
	}
}

func TestDispatcherBlocksMembersOnlyEvenWhenConfigured(t *testing.T) {
	for _, availability := range []string{"subscriber_only", "premium_only"} {
		t.Run(availability, func(t *testing.T) {
			store := openDispatchStore(t, time.Now)
			job := mustDispatchEnqueue(t, store, domain.Job{
				URL: videoURL, Options: domain.JobOptions{
					IncludeMembersOnly: true, Fetch: domain.FetchOptions{CookiesFile: "session.txt"},
				},
			})
			e := newEnv()
			setInfo(e, func(info *domain.Info) { info.Availability = availability })
			archiver := e.archiver(t)
			d := Dispatcher{
				Store: store, Owner: "worker", LeaseTTL: time.Minute,
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
					return archiver, nil
				},
			}
			handled, err := d.DispatchNext(t.Context())
			if err != nil || !handled {
				t.Fatalf("dispatch: handled=%t err=%v", handled, err)
			}
			stored, err := store.Get(t.Context(), job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.State != domain.JobBlocked || stored.ErrorKind != "members_only" ||
				len(e.downloader.downloaded) != 0 || len(e.archive.uploaded) != 0 {
				t.Fatalf("members-only job: %+v, downloads=%d uploads=%d",
					stored, len(e.downloader.downloaded), len(e.archive.uploaded))
			}
		})
	}
}

func TestDispatcherRequiresExplicitPublicAvailability(t *testing.T) {
	for _, tc := range []struct {
		availability string
		wantState    domain.JobState
		wantError    string
		wantUploads  int
	}{
		{availability: "", wantState: domain.JobBlocked, wantError: "access_unverified"},
		{availability: "unlisted", wantState: domain.JobBlocked, wantError: "access_unverified"},
		{availability: "unexpected", wantState: domain.JobBlocked, wantError: "access_unverified"},
		{availability: "public", wantState: domain.JobDone, wantUploads: 1},
	} {
		t.Run(fmt.Sprintf("availability=%q", tc.availability), func(t *testing.T) {
			store := openDispatchStore(t, time.Now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
			e := newEnv()
			setInfo(e, func(info *domain.Info) { info.Availability = tc.availability })
			archiver := e.archiver(t)
			d := Dispatcher{
				Store: store, Owner: "worker", LeaseTTL: time.Minute,
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
					return archiver, nil
				},
			}
			handled, err := d.DispatchNext(t.Context())
			if err != nil || !handled {
				t.Fatalf("dispatch: handled=%t err=%v", handled, err)
			}
			stored, err := store.Get(t.Context(), job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.State != tc.wantState || stored.ErrorKind != tc.wantError ||
				len(e.downloader.downloaded) != tc.wantUploads || len(e.archive.uploaded) != tc.wantUploads {
				t.Fatalf("unverified job: %+v, downloads=%d uploads=%d",
					stored, len(e.downloader.downloaded), len(e.archive.uploaded))
			}
		})
	}
}

func TestDispatcherRechecksDownloadedVideoMetadata(t *testing.T) {
	for _, tc := range []struct {
		name         string
		availability string
		id           string
		wantError    string
	}{
		{name: "private", availability: "private", wantError: "access_unverified"},
		{name: "needs auth", availability: "needs_auth", wantError: "access_unverified"},
		{name: "unlisted", availability: "unlisted", wantError: "access_unverified"},
		{name: "unknown", wantError: "access_unverified"},
		{name: "members only", availability: "subscriber_only", wantError: "members_only"},
		{name: "identity changed", availability: "public", id: "another-video", wantError: "access_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := openDispatchStore(t, time.Now)
			job := mustDispatchEnqueue(t, store, domain.Job{
				URL: videoURL, Options: domain.JobOptions{IncludeMembersOnly: true},
			})
			e := newEnv()
			setInfo(e, func(info *domain.Info) { info.Availability = "public" })
			downloadedInfo := e.downloader.infos[videoURL]
			downloadedInfo.Availability = tc.availability
			if tc.id != "" {
				downloadedInfo.ID = tc.id
			}
			e.downloader.infos[videoURL] = downloadedInfo
			archiver := e.archiver(t)
			d := Dispatcher{
				Store: store, Owner: "worker", LeaseTTL: time.Minute,
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
					return archiver, nil
				},
			}
			handled, err := d.DispatchNext(t.Context())
			if err != nil || !handled {
				t.Fatalf("dispatch: handled=%t err=%v", handled, err)
			}
			stored, err := store.Get(t.Context(), job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.State != domain.JobBlocked || stored.ErrorKind != tc.wantError ||
				len(e.downloader.downloaded) != 1 || len(e.archive.uploaded) != 0 {
				t.Fatalf("unverified download: %+v, downloads=%d uploads=%d",
					stored, len(e.downloader.downloaded), len(e.archive.uploaded))
			}
		})
	}
}

func TestDispatcherRedactsJobErrors(t *testing.T) {
	t.Parallel()

	job := domain.Job{Options: domain.JobOptions{Fetch: domain.FetchOptions{
		Proxy:       "socks5://alice:secret@203.0.113.20:1080",
		CookiesFile: "/home/alice/cookies.txt",
	}}}
	got := safeJobError(job, errors.New(
		"failed secret at /home/alice/cookies.txt\r\nand alice:secret"))
	for _, secret := range []string{"secret", "/home/alice/cookies.txt"} {
		if strings.Contains(got, secret) {
			t.Errorf("error leaked %q: %q", secret, got)
		}
	}
	runtime := domain.FetchOptions{
		Proxy:       "socks5://runtime:runtime-secret@example.test:1080",
		CookiesFile: "/runtime/runtime-cookie.txt",
	}
	runtimeError := safeJobError(domain.Job{}, errors.New(
		"failed runtime-secret at /runtime/runtime-cookie.txt"), runtime)
	for _, secret := range []string{"runtime-secret", "/runtime/runtime-cookie.txt"} {
		if strings.Contains(runtimeError, secret) {
			t.Errorf("runtime error leaked %q: %q", secret, runtimeError)
		}
	}
	if strings.ContainsAny(got, "\r\n\t") {
		t.Errorf("error kept controls: %q", got)
	}
	long := safeJobError(domain.Job{}, errors.New(strings.Repeat("x", 3000)))
	if len([]rune(long)) > 2001 {
		t.Errorf("error was not capped: %d runes", len([]rune(long)))
	}
}

func TestDispatcherDefaultsAndResultHelpers(t *testing.T) {
	t.Parallel()

	d := Dispatcher{}
	if d.now().IsZero() || d.leaseTTL() != defaultLeaseTTL ||
		d.heartbeatInterval() != defaultHeartbeatEvery ||
		d.pollInterval() != defaultPollInterval || d.maxAttempts() != defaultMaxAttempts {
		t.Fatalf("unexpected defaults: lease=%s heartbeat=%s poll=%s attempts=%d",
			d.leaseTTL(), d.heartbeatInterval(), d.pollInterval(), d.maxAttempts())
	}
	if siteKey("not a URL") != "not a URL" {
		t.Fatal("invalid URL changed")
	}
	for _, raw := range []string{
		"https://youtu.be/x", "https://music.youtube.com/watch?v=x", "https://m.youtube.com/watch?v=x",
	} {
		if got := siteKey(raw); got != "youtube.com" {
			t.Fatalf("siteKey(%q) = %q", raw, got)
		}
	}
	if got := siteKey("https://media.example.co.uk/video"); got != "example.co.uk" {
		t.Fatalf("registrable site key = %q", got)
	}
	if _, ok := progressState(EventDone); ok {
		t.Fatal("done event mapped to an active state")
	}
	if _, err := oneResult("url", Report{}); err == nil {
		t.Fatal("empty report accepted")
	}
	if _, err := oneResult("url", Report{Results: []Result{{}, {}}}); err == nil {
		t.Fatal("multiple results accepted")
	}
}

func TestDispatcherRecoversEveryActiveStateWithoutDuplicateUpload(t *testing.T) {
	t.Parallel()

	stages := []struct {
		name   string
		event  EventKind
		remote bool
	}{
		{name: "leased"},
		{name: "checking", event: EventChecking},
		{name: "downloading", event: EventDownloading},
		{name: "uploading", event: EventUploading, remote: true},
		{name: "verifying", event: EventVerifying, remote: true},
	}
	for _, stage := range stages {
		t.Run(stage.name, func(t *testing.T) {
			now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
			path := filepath.Join(t.TempDir(), "jobs.sqlite")
			store, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(func() time.Time { return now }))
			if err != nil {
				t.Fatalf("open first store: %v", err)
			}
			queued := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/" + stage.name})
			uploads := 0
			first := Dispatcher{
				Store:       store,
				Owner:       "first-owner",
				LeaseTTL:    time.Minute,
				MaxAttempts: 3,
				BackoffBase: time.Second,
				Now:         func() time.Time { return now },
				Jitter:      func(time.Duration) time.Duration { return 0 },
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
					return dispatchRunnerFunc(func(_ context.Context, _ []string, _ Options) (Report, error) {
						if stage.remote {
							uploads++
						}
						return Report{}, errors.New("process killed")
					}), nil
				},
			}
			if stage.event != "" {
				first.RunnerFactory = func(_ context.Context, _ domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
					return dispatchRunnerFunc(func(_ context.Context, _ []string, _ Options) (Report, error) {
						onEvent(Event{Kind: stage.event, URL: queued.URL})
						if stage.remote {
							uploads++
						}
						return Report{}, errors.New("process killed")
					}), nil
				}
			}
			handled, err := first.DispatchNext(t.Context())
			if err != nil || !handled {
				t.Fatalf("first dispatch: handled=%t err=%v", handled, err)
			}
			if err := store.Close(); err != nil {
				t.Fatalf("close first store: %v", err)
			}

			now = now.Add(2 * time.Second)
			reopened, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(func() time.Time { return now }))
			if err != nil {
				t.Fatalf("reopen store: %v", err)
			}
			t.Cleanup(func() { _ = reopened.Close() })
			second := Dispatcher{
				Store:       reopened,
				Owner:       "second-owner",
				LeaseTTL:    time.Minute,
				MaxAttempts: 3,
				Now:         func() time.Time { return now },
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
					return dispatchRunnerFunc(func(_ context.Context, _ []string, _ Options) (Report, error) {
						if stage.remote {
							return Report{Results: []Result{{
								URL: queued.URL, Status: StatusSkipped, Err: domain.ErrAlreadyArchived,
							}}}, nil
						}
						uploads++
						return Report{Results: []Result{{
							URL: queued.URL, Status: StatusDone, ItemURL: "https://archive.org/details/example",
						}}}, nil
					}), nil
				},
			}
			handled, err = second.DispatchNext(t.Context())
			if err != nil || !handled {
				t.Fatalf("second dispatch: handled=%t err=%v", handled, err)
			}
			if uploads != 1 {
				t.Fatalf("uploads = %d, want 1 after restart from %s", uploads, stage.name)
			}
		})
	}
}

func openDispatchStore(t *testing.T, now func() time.Time) *sqlstore.Store {
	t.Helper()
	store, err := sqlstore.Open(t.Context(), filepath.Join(t.TempDir(), "jobs.sqlite"), sqlstore.WithNow(now))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// noWait passes every pause at once.
func noWait(ctx context.Context, _ time.Duration) error { return ctx.Err() }

func mustDispatchEnqueue(t *testing.T, store ports.JobStore, job domain.Job) domain.Job {
	t.Helper()
	stored, err := store.Enqueue(t.Context(), job)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	return stored
}

func requireJobResult(t *testing.T, job domain.Job, state domain.JobState, attempts int, identifier string) {
	t.Helper()
	if job.State != state || job.Attempts != attempts {
		t.Fatalf("stored job = state %q attempt %d, want %q %d", job.State, job.Attempts, state, attempts)
	}
	if job.Identifier != identifier || job.ItemURL == "" {
		t.Fatalf("result fields = %+v", job)
	}
}

func requireJobStates(t *testing.T, got, want []domain.JobState) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("states = %v, want %v", got, want)
	}
}

func requireRetryAt(t *testing.T, job domain.Job, want time.Time) {
	t.Helper()
	if job.State != domain.JobQueued || !job.NotBefore.Equal(want) {
		t.Fatalf("retry = state %q at %s, want queued at %s", job.State, job.NotBefore, want)
	}
}
