package app

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestDispatcherCancelStopsWorkerAndRetryRunsOnce(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/cancel-retry"})
	running := &RunningJobs{}
	jobs := running.Store(store)
	started, stopped, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var active, most, runs atomic.Int32
	factory := runnerFactory(func(ctx context.Context, url string) (Report, error) {
		most.Store(max(most.Load(), active.Add(1)))
		defer active.Add(-1)
		if runs.Add(1) > 1 {
			return doneReport(url), nil
		}
		close(started)
		<-ctx.Done()
		close(stopped)
		<-release // winding down
		return Report{}, ctx.Err()
	})
	// Neither the heartbeat nor the ownership check can end this run.
	never := func(ctx context.Context, _ time.Duration) error { <-ctx.Done(); return ctx.Err() }
	first := &Dispatcher{Store: jobs, Owner: "first", Running: running, Wait: never, RunnerFactory: factory}
	second := &Dispatcher{Store: jobs, Owner: "second", Running: running, Wait: never, RunnerFactory: factory}
	done := make(chan error, 1)
	go func() {
		_, err := first.DispatchNext(t.Context())
		done <- err
	}()
	<-started
	if err := jobs.Cancel(t.Context(), job.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not reach the running worker")
	}
	if err := jobs.Retry(t.Context(), job.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if handled, err := second.DispatchNext(t.Context()); handled || err != nil {
		t.Fatalf("second worker took a job that is still winding down: handled=%t err=%v", handled, err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mustDispatch(t, second)
	stored := mustGetJob(t, store, job.ID)
	if stored.State != domain.JobDone || stored.Attempts != 1 || most.Load() != 1 || runs.Load() != 2 {
		t.Fatalf("job = %+v after %d runs, %d at the same time", stored, runs.Load(), most.Load())
	}
}

func TestDispatcherCancelThenAddAgainRunsOneAtATime(t *testing.T) {
	t.Parallel()

	const url = "https://example.test/cancel-add"
	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: url})
	running := &RunningJobs{}
	jobs := running.Store(store)
	started, release := make(chan struct{}), make(chan struct{})
	var active, most, runs atomic.Int32
	factory := runnerFactory(func(ctx context.Context, url string) (Report, error) {
		most.Store(max(most.Load(), active.Add(1)))
		defer active.Add(-1)
		if runs.Add(1) > 1 {
			return doneReport(url), nil
		}
		close(started)
		<-ctx.Done()
		<-release // winding down
		return Report{}, ctx.Err()
	})
	never := func(ctx context.Context, _ time.Duration) error { <-ctx.Done(); return ctx.Err() }
	first := &Dispatcher{Store: jobs, Owner: "first", Running: running, Now: clock.now, Wait: never, RunnerFactory: factory}
	second := &Dispatcher{Store: jobs, Owner: "second", Running: running, Now: clock.now, Wait: never, RunnerFactory: factory}
	done := make(chan error, 1)
	go func() {
		_, err := first.DispatchNext(t.Context())
		done <- err
	}()
	<-started
	if err := jobs.Cancel(t.Context(), job.ID); err != nil {
		t.Fatal(err)
	}
	again := mustDispatchEnqueue(t, jobs, domain.Job{URL: url})
	if again.ID == job.ID {
		t.Fatal("the cancelled job was returned for a new request")
	}
	mustDispatch(t, second)
	if stored := mustGetJob(t, store, again.ID); runs.Load() != 1 || stored.State != domain.JobQueued || stored.Attempts != 0 {
		t.Errorf("%d runs while the cancelled job winds down, new job = %+v", runs.Load(), stored)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	clock.advance(time.Minute)
	if _, err := second.DispatchNext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if stored := mustGetJob(t, store, again.ID); stored.State != domain.JobDone || most.Load() != 1 || runs.Load() != 2 {
		t.Fatalf("new job = %+v after %d runs, %d at the same time", stored, runs.Load(), most.Load())
	}
}

func TestDispatcherDefersJobThatStillRunsHere(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/registered"})
	running := &RunningJobs{}
	d := Dispatcher{Store: store, Owner: "worker", Running: running, Now: clock.now,
		RunnerFactory: runnerFactory(func(context.Context, string) (Report, error) {
			t.Error("job started twice")
			return Report{}, nil
		})}
	leased, ok, err := store.Lease(t.Context(), "worker", time.Minute)
	if err != nil || !ok || !running.start(job, func(error) {}) {
		t.Fatalf("prepare: ok=%t err=%v", ok, err)
	}
	if err := d.process(t.Context(), leased, time.Time{}); err != nil {
		t.Fatal(err)
	}
	stored := mustGetJob(t, store, job.ID)
	if stored.State != domain.JobQueued || stored.Attempts != 0 || !stored.NotBefore.Equal(clock.now().Add(time.Second)) {
		t.Fatalf("job = %+v, want deferred", stored)
	}
}

func TestSleepingMachineKeepsJobWithItsWorker(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/sleep"})
	running := &RunningJobs{}
	never := func(ctx context.Context, _ time.Duration) error { <-ctx.Done(); return ctx.Err() }
	other := &Dispatcher{Store: store, Owner: "other", Running: running, Now: clock.now, Wait: never,
		RunnerFactory: runnerFactory(func(context.Context, string) (Report, error) {
			return Report{}, errors.New("a second worker took the job")
		})}
	worker := &Dispatcher{Store: store, Owner: "worker", Running: running, Now: clock.now, Wait: never,
		RunnerFactory: runnerFactory(func(ctx context.Context, url string) (Report, error) {
			clock.advance(time.Hour)
			if handled, err := other.DispatchNext(ctx); handled || err != nil {
				return Report{}, fmt.Errorf("other worker: handled=%t err=%w", handled, err)
			}
			return doneReport(url), nil
		})}
	mustDispatch(t, worker)
	if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobDone || stored.Attempts != 1 {
		t.Fatalf("job after the sleep = %+v", stored)
	}
}
