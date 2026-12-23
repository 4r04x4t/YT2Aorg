package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var errDatabaseLocked = errors.New("database is locked (5) (SQLITE_BUSY)")

// testClock is a clock that waiting moves forward.
type testClock struct {
	mu    sync.Mutex
	time  time.Time
	waits []time.Duration
}

func newTestClock() *testClock {
	return &testClock{time: time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)}
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.time
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.time = c.time.Add(d)
}

func (c *testClock) wait(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.time = c.time.Add(d)
	c.waits = append(c.waits, d)
	return nil
}

func (c *testClock) recorded() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.waits...)
}

// flakyStore fails the first calls of each named operation.
type flakyStore struct {
	ports.JobStore
	mu       sync.Mutex
	failures map[string]int
	calls    map[string]int
}

func (s *flakyStore) fail(operation string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls == nil {
		s.calls = map[string]int{}
	}
	s.calls[operation]++
	if s.calls[operation] <= s.failures[operation] {
		return errDatabaseLocked
	}
	return nil
}

func (s *flakyStore) count(operation string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[operation]
}

func (s *flakyStore) Lease(
	ctx context.Context, owner string, ttl time.Duration, filter ...ports.LeaseFilter,
) (domain.Job, bool, error) {
	if err := s.fail("lease"); err != nil {
		return domain.Job{}, false, err
	}
	return s.JobStore.Lease(ctx, owner, ttl, filter...)
}

func (s *flakyStore) Heartbeat(ctx context.Context, id, owner string, ttl time.Duration) error {
	if err := s.fail("heartbeat"); err != nil {
		return err
	}
	return s.JobStore.Heartbeat(ctx, id, owner, ttl)
}

func (s *flakyStore) Update(ctx context.Context, job domain.Job) error {
	if err := s.fail("update"); err != nil {
		return err
	}
	return s.JobStore.Update(ctx, job)
}

func (s *flakyStore) Complete(ctx context.Context, job domain.Job) error {
	if err := s.fail("complete"); err != nil {
		return err
	}
	return s.JobStore.Complete(ctx, job)
}

// runnerFactory builds the same runner for every job.
func runnerFactory(run func(ctx context.Context, url string) (Report, error)) JobRunnerFactory {
	return func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
		return dispatchRunnerFunc(func(ctx context.Context, urls []string, _ Options) (Report, error) {
			return run(ctx, urls[0])
		}), nil
	}
}

func doneReport(url string) Report {
	return Report{Results: []Result{{URL: url, Status: StatusDone, ItemURL: "https://archive.org/details/x"}}}
}

func mustDispatch(t *testing.T, d *Dispatcher) {
	t.Helper()
	if handled, err := d.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
}

func mustGetJob(t *testing.T, store ports.JobStore, id string) domain.Job {
	t.Helper()
	job, err := store.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func TestDispatcherRunSurvivesQueueOutage(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	base := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, base, domain.Job{URL: "https://example.test/outage"})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var logs bytes.Buffer
	d := Dispatcher{
		Store: &flakyStore{JobStore: base, failures: map[string]int{"lease": 8}}, Owner: "worker", Now: clock.now,
		Logger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError})),
		Wait: func(ctx context.Context, delay time.Duration) error {
			if len(clock.recorded()) == 8 { // the queue is empty after the outage
				cancel()
			}
			return clock.wait(ctx, delay)
		},
		RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) { return doneReport(url), nil }),
	}
	if err := d.Run(ctx); err != nil {
		t.Fatalf("a failing queue stopped the dispatcher: %v", err)
	}
	if stored := mustGetJob(t, base, job.ID); stored.State != domain.JobDone {
		t.Fatalf("job after the outage = %+v", stored)
	}
	want := "[1s 2s 4s 8s 16s 32s 1m0s 1m0s]"
	if got := fmt.Sprint(clock.recorded()); got != want {
		t.Fatalf("retry delays = %s, want %s", got, want)
	}
	if got := strings.Count(logs.String(), "SQLITE_BUSY"); got != 8 {
		t.Fatalf("outage was logged %d times, want 8:\n%s", got, logs.String())
	}
}

func TestDispatcherKeepsJobThroughShortHeartbeatOutage(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	base := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, base, domain.Job{URL: "https://example.test/busy"})
	store := &flakyStore{JobStore: base, failures: map[string]int{"heartbeat": 3, "update": 2, "complete": 2}}
	renewed := make(chan struct{})
	var once sync.Once
	d := Dispatcher{
		Store: store, Owner: "worker", Now: clock.now,
		Wait: func(ctx context.Context, delay time.Duration) error {
			if store.count("heartbeat") > 3 {
				once.Do(func() { close(renewed) })
			}
			return clock.wait(ctx, delay)
		},
		RunnerFactory: func(_ context.Context, _ domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(ctx context.Context, urls []string, _ Options) (Report, error) {
				onEvent(Event{Kind: EventUploading, Identifier: "example-1"})
				select {
				case <-renewed:
					return doneReport(urls[0]), nil
				case <-ctx.Done():
					return Report{}, ctx.Err()
				}
			}), nil
		},
	}
	mustDispatch(t, &d)
	stored := mustGetJob(t, base, job.ID)
	if stored.State != domain.JobDone || stored.Attempts != 1 || stored.Identifier != "example-1" {
		t.Fatalf("job after a short outage = %+v", stored)
	}
}

func TestDispatcherStopsBeforeUnrenewedLeaseExpires(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	base := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, base, domain.Job{URL: "https://example.test/expiring"})
	started := clock.now()
	var stopped time.Time
	d := Dispatcher{
		Store: &flakyStore{JobStore: base, failures: map[string]int{"heartbeat": 1000}},
		Owner: "worker", Now: clock.now, Wait: clock.wait,
		RunnerFactory: runnerFactory(func(ctx context.Context, _ string) (Report, error) {
			<-ctx.Done()
			stopped = clock.now()
			return Report{}, ctx.Err()
		}),
	}
	handled, err := d.DispatchNext(t.Context())
	if !handled || !errors.Is(err, errDatabaseLocked) {
		t.Fatalf("dispatch: handled=%t err=%v, want the store error", handled, err)
	}
	ran := stopped.Sub(started)
	if ran <= defaultHeartbeatEvery || ran > defaultLeaseTTL-leaseSafetyMargin {
		t.Fatalf("run stopped after %s; want several renewals and a stop before the lease of %s ends", ran, defaultLeaseTTL)
	}
	stored := mustGetJob(t, base, job.ID)
	if stored.State != domain.JobQueued || stored.Attempts != 0 || stored.ErrorKind != "lease_renewal_failed" {
		t.Fatalf("job after the lost lease = %+v", stored)
	}
}

// blindHeartbeatStore renews every lease, also one that was taken away, so
// that only the ownership check can notice the loss.
type blindHeartbeatStore struct{ ports.JobStore }

func (blindHeartbeatStore) Heartbeat(context.Context, string, string, time.Duration) error {
	return nil
}

func TestDispatcherNoticesCancellationFromAnotherProcess(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/remote-cancel"})
	var longest atomic.Int64
	d := Dispatcher{
		Store: blindHeartbeatStore{store}, Owner: "worker",
		Wait: func(ctx context.Context, delay time.Duration) error {
			longest.Store(max(longest.Load(), int64(delay)))
			time.Sleep(time.Millisecond)
			return ctx.Err()
		},
		RunnerFactory: runnerFactory(func(ctx context.Context, url string) (Report, error) {
			if err := store.Cancel(t.Context(), job.ID); err != nil {
				return Report{}, err
			}
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
				t.Error("the worker did not look at its job")
			}
			return doneReport(url), nil
		}),
	}
	mustDispatch(t, &d)
	if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobCancelled {
		t.Fatalf("job = %+v, want cancelled", stored)
	}
	if got := time.Duration(longest.Load()); got > 5*time.Second {
		t.Fatalf("worker waited %s before it looked at its job, want a few seconds", got)
	}
}

// failingRecovery reports an error that quotes a signed URL.
type failingRecovery struct{}

func (failingRecovery) Prepare(context.Context, domain.Job) (domain.JobOptions, bool, error) {
	return domain.JobOptions{}, false, errors.New("open https://media.example.test/signed?sig=INVENTED: refused")
}

func TestDispatcherLogsJobErrorsByTypeOnly(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/signed"})
	failJob(t, store, 1, clock.now())
	var logs bytes.Buffer
	d := Dispatcher{Store: store, Owner: "worker", Now: clock.now, Recovery: failingRecovery{},
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
		RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
			return Report{Results: []Result{{URL: url, Status: StatusBlocked, Err: domain.ErrBotCheck}}}, nil
		})}
	if _, err := d.DispatchNext(t.Context()); err == nil {
		t.Fatal("the recovery error was lost")
	}
	if text := logs.String(); !strings.Contains(text, "job processing failed") || !strings.Contains(text, "error_type=") ||
		strings.Contains(text, "media.example.test") {
		t.Fatalf("log must name the error type without its text:\n%s", text)
	}
}

func TestLiveWorkersRunBesideVideoWorkers(t *testing.T) {
	t.Parallel()

	for _, downloads := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d video workers", downloads), func(t *testing.T) {
			t.Parallel()
			store := openDispatchStore(t, time.Now)
			const videos = 5
			for i := range videos {
				mustDispatchEnqueue(t, store, domain.Job{URL: fmt.Sprintf("https://example.test/video/%d", i)})
			}
			live := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/live", Kind: domain.JobLive})
			liveStarted, endStream := make(chan struct{}), make(chan struct{})
			videoStarted := make(chan struct{}, videos)
			endVideos := make(chan struct{})
			factory := func(_ context.Context, job domain.Job, _ func(Event)) (ArchiveJobRunner, error) {
				return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
					if job.Kind == domain.JobLive {
						close(liveStarted)
						<-endStream
					} else {
						videoStarted <- struct{}{}
						<-endVideos
					}
					return doneReport(job.URL), nil
				}), nil
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var workers sync.WaitGroup
			running := &RunningJobs{}
			start := func(owner string, kind domain.JobKind) {
				d := &Dispatcher{Store: store, Owner: owner, Kinds: []domain.JobKind{kind}, Running: running,
					PollInterval: 5 * time.Millisecond, RunnerFactory: factory}
				workers.Go(func() {
					if err := d.Run(ctx); err != nil {
						t.Errorf("%s: %v", owner, err)
					}
				})
			}
			for i := range downloads {
				start(fmt.Sprintf("video-%d", i), domain.JobVideo)
			}
			for range downloads {
				awaitSignal(t, videoStarted, "a video")
			}
			// Every video worker is busy and more videos wait.
			start("live", domain.JobLive)
			awaitSignal(t, liveStarted, "the live stream")
			// The stream goes on while all videos finish.
			close(endVideos)
			awaitState(t, store, domain.JobDone, videos)
			if stored := mustGetJob(t, store, live.ID); stored.State != domain.JobLeased {
				t.Errorf("live job = %q while the stream runs", stored.State)
			}
			close(endStream)
			awaitState(t, store, domain.JobDone, videos+1)
			cancel()
			workers.Wait()
		})
	}
}

func awaitSignal(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not start", what)
	}
}

func awaitState(t *testing.T, store ports.JobStore, state domain.JobState, count int64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		stats, err := store.Stats(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if stats.ByState[state] >= count {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d jobs are %s, want %d", stats.ByState[state], state, count)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
