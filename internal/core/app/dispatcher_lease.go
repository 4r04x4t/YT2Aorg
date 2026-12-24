package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// ownershipCheckEvery is how soon a worker notices that another process,
	// such as `yt2aorg jobs cancel`, took its job away. The check only reads.
	ownershipCheckEvery = 2 * time.Second
	// leaseRetryDelay separates renewals while the store fails.
	leaseRetryDelay = 5 * time.Second
	// leaseSafetyMargin ends a run this long before its lease expires. It is
	// longer than the store's own wait for a locked database.
	leaseSafetyMargin = 10 * time.Second

	storeRetryDelay = time.Second
	storeRetries    = 4
)

// keepLease renews the lease of job until ctx ends. It stops the run when the
// lease is lost, or when it is about to expire because the store keeps
// failing. The returned channel closes once the renewal has ended.
func (d *Dispatcher) keepLease(
	ctx context.Context,
	stop context.CancelCauseFunc,
	job domain.Job,
) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := d.renewLease(ctx, job); err != nil {
			stop(err)
		}
	}()
	return done
}

func (d *Dispatcher) renewLease(ctx context.Context, job domain.Job) error {
	interval, ttl := d.heartbeatInterval(), d.leaseTTL()
	safety := min(ttl/4, leaseSafetyMargin)
	expires := d.wallClock().Add(ttl)
	next := interval
	for {
		step := min(next, ownershipCheckEvery)
		if err := d.wait(ctx, step); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("wait to renew job lease: %w", err)
		}
		if next -= step; next > 0 {
			if d.disowned(ctx, job) {
				return domain.ErrJobLeaseLost
			}
			continue
		}
		started := d.wallClock()
		err := d.Store.Heartbeat(ctx, job.ID, job.LeaseOwner, ttl)
		retry := min(interval, leaseRetryDelay)
		switch {
		case err == nil:
			expires, next = started.Add(ttl), interval
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, domain.ErrJobLeaseLost):
			return err
		case !d.wallClock().Add(retry).Before(expires.Add(-safety)):
			return fmt.Errorf("renew job lease: %w", err)
		default:
			d.logStoreFailure("job lease renewal failed; retrying", err, "job_id", job.ID)
			next = retry
		}
	}
}

// disowned reports whether the store no longer names this worker as the owner
// of job. A failed read proves nothing; the next renewal decides.
func (d *Dispatcher) disowned(ctx context.Context, job domain.Job) bool {
	current, err := d.Store.Get(ctx, job.ID)
	if err != nil {
		return errors.Is(err, domain.ErrJobNotFound)
	}
	return current.LeaseOwner != job.LeaseOwner
}

// leaseFailure returns why the lease ended the run early, or nil when the run
// ended by itself or because the server stops.
func leaseFailure(ctx, runCtx context.Context) error {
	cause := context.Cause(runCtx)
	if errors.Is(cause, domain.ErrJobLeaseLost) {
		return cause
	}
	if ctx.Err() != nil || errors.Is(cause, context.Canceled) {
		return nil
	}
	return cause
}

// wallClock is the time the store compares leases with. The monotonic reading
// is dropped because it stands still while the machine sleeps.
func (d *Dispatcher) wallClock() time.Time {
	return d.now().Round(0)
}

// persist writes one state change and repeats it while the store fails, for
// example because another process locks the database. A lost result would make
// the next run find its own finished item and block. A lost lease is final.
func (d *Dispatcher) persist(ctx context.Context, write func(context.Context) error) error {
	delay := storeRetryDelay
	for attempt := 0; ; attempt++ {
		err := write(ctx)
		if err == nil || attempt == storeRetries || ctx.Err() != nil ||
			errors.Is(err, domain.ErrJobLeaseLost) {
			return err
		}
		if waitErr := d.wait(ctx, delay); waitErr != nil {
			return errors.Join(err, waitErr)
		}
		delay *= 2
	}
}

// outcomeContext lets an outcome reach the store and the notifier although the
// server is stopping, for shutdownPersistTimeout after the stop signal.
func outcomeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	outcome, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(shutdownPersistTimeout, cancel) })
	return outcome, func() {
		stop()
		cancel()
	}
}
