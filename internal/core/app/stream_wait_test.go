package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// waitingRun is one run of a job whose stream is not ready.
type waitingRun func(ctx context.Context, onEvent func(Event)) error

// waitingDispatcher runs next for every run of a job.
func waitingDispatcher(t *testing.T, clock *testClock, next func() waitingRun) (*Dispatcher, domain.Job) {
	t.Helper()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/stream"})
	return &Dispatcher{Store: store, Owner: "worker", Now: clock.now, Cooldown: &SiteCooldown{}, MaxAttempts: 3,
		Jitter: func(time.Duration) time.Duration { return 0 },
		RunnerFactory: func(_ context.Context, _ domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(ctx context.Context, urls []string, _ Options) (Report, error) {
				return Report{Results: []Result{ResultFor(urls[0], next()(ctx, onEvent))}}, nil
			}), nil
		}}, job
}

func stillLive(context.Context, func(Event)) error {
	return fmt.Errorf("%w (is_live)", ErrLiveNotFinished)
}

// runWhileQueued runs the job when it is due, at most once an hour, until limit
// has passed or the job is no longer queued.
func runWhileQueued(t *testing.T, d *Dispatcher, clock *testClock, id string, limit time.Duration) domain.Job {
	t.Helper()
	end := clock.now().Add(limit)
	for {
		mustDispatch(t, d)
		job := mustGetJob(t, d.Store, id)
		if job.State != domain.JobQueued || !clock.now().Before(end) {
			return job
		}
		clock.advance(max(job.NotBefore.Sub(clock.now()), time.Hour))
	}
}

func TestStreamWaitGoesOnAfterInterruptions(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		interrupt func(d *Dispatcher, clock *testClock, stop context.CancelFunc) error
	}{
		{name: "network error", interrupt: func(*Dispatcher, *testClock, context.CancelFunc) error {
			return errors.New("network unreachable")
		}},
		{name: "bot check", interrupt: func(*Dispatcher, *testClock, context.CancelFunc) error {
			return domain.ErrBotCheck
		}},
		{name: "server stop", interrupt: func(_ *Dispatcher, _ *testClock, stop context.CancelFunc) error {
			stop()
			return context.Canceled
		}},
		{name: "paused site", interrupt: func(d *Dispatcher, clock *testClock, _ context.CancelFunc) error {
			// The next run finds the site paused by another job.
			d.Cooldown.pause(siteKey("https://example.test/stream"), clock.now().Add(3*time.Hour))
			return fmt.Errorf("%w (is_live)", ErrLiveNotFinished)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			var (
				d    *Dispatcher
				stop context.CancelFunc
				runs int
			)
			d, job := waitingDispatcher(t, clock, func() waitingRun {
				if runs++; runs%5 == 0 {
					return func(context.Context, func(Event)) error { return tt.interrupt(d, clock, stop) }
				}
				return stillLive
			})
			began := clock.now()
			stored := job
			for stored.State == domain.JobQueued && clock.now().Sub(began) < 100*time.Hour {
				var ctx context.Context
				ctx, stop = context.WithCancel(t.Context())
				if _, err := d.DispatchNext(ctx); err != nil {
					t.Fatal(err)
				}
				stop()
				if stored = mustGetJob(t, d.Store, job.ID); stored.State == domain.JobQueued {
					clock.advance(max(stored.NotBefore.Sub(clock.now()), 2*time.Hour))
				}
			}
			waited := clock.now().Sub(began)
			if stored.State != domain.JobBlocked || stored.ErrorKind != "live_not_finished" {
				t.Fatalf("after %s and %d runs: %s, %d attempts, %s: %s; want blocked after 72 hours",
					waited, runs, stored.State, stored.Attempts, stored.ErrorKind, stored.ErrorMessage)
			}
			if waited < 72*time.Hour || waited > 78*time.Hour {
				t.Fatalf("gave up after %s, want 72 hours", waited)
			}
		})
	}
}

func TestStreamWaitEndsWhenTheVideoIsReady(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	run := waitingRun(stillLive)
	d, job := waitingDispatcher(t, clock, func() waitingRun { return run })
	runWhileQueued(t, d, clock, job.ID, 46*time.Hour)
	run = func(_ context.Context, onEvent func(Event)) error {
		onEvent(Event{Kind: EventDownloading})
		return errors.New("network unreachable")
	}
	clock.advance(time.Hour)
	mustDispatch(t, d)
	if stored := mustGetJob(t, d.Store, job.ID); stored.State != domain.JobQueued || stored.ErrorKind != "unknown" ||
		stored.Attempts != 1 {
		t.Fatalf("failed download = %+v, want an ordinary retry", stored)
	}
	// The site takes the video away again: that is a new wait.
	run = stillLive
	clock.advance(time.Hour)
	if stored := runWhileQueued(t, d, clock, job.ID, 40*time.Hour); stored.State != domain.JobQueued {
		t.Fatalf("job in a new wait = %+v", stored)
	}
}

func TestStreamWaitFailsAfterRepeatedInterruptions(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	run := waitingRun(stillLive)
	d, job := waitingDispatcher(t, clock, func() waitingRun { return run })
	mustDispatch(t, d)
	run = func(context.Context, func(Event)) error { return errors.New("network unreachable") }
	clock.advance(time.Hour)
	stored := runWhileQueued(t, d, clock, job.ID, 10*time.Hour)
	if stored.State != domain.JobFailed || stored.ErrorKind != "unknown" || stored.Attempts != d.MaxAttempts {
		t.Fatalf("job = %+v, want it to fail with the network error", stored)
	}
}

func TestStreamWaitStartsAgainAfterRetry(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	notStarted := &domain.StreamNotStartedError{StartsAt: clock.now().Add(time.Hour)}
	d, job := waitingDispatcher(t, clock, func() waitingRun {
		return func(context.Context, func(Event)) error { return fmt.Errorf("probe: %w", notStarted) }
	})
	if stored := runWhileQueued(t, d, clock, job.ID, 30*time.Hour); stored.State != domain.JobBlocked ||
		!clock.now().Equal(notStarted.StartsAt.Add(24*time.Hour)) {
		t.Fatalf("job at %s = %+v, want blocked 24 hours after the scheduled start", clock.now(), stored)
	}
	if err := d.Store.Retry(t.Context(), job.ID, clock.now()); err != nil {
		t.Fatal(err)
	}
	retried := clock.now()
	stored := runWhileQueued(t, d, clock, job.ID, 30*time.Hour)
	if waited := clock.now().Sub(retried); stored.State != domain.JobBlocked || waited != 24*time.Hour {
		t.Fatalf("retried job after %s = %+v, want another 24 hours of waiting", waited, stored)
	}
}
