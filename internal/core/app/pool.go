package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// runAll processes entries with a.Workers workers (at least one) and returns
// the results in entry order. A bot check stops new work: entries not yet
// started are reported as blocked. A failing Pause (cancelled context) stops
// new work and is returned.
func (a *Archiver) runAll(ctx context.Context, entries []ports.Entry, opts Options) (Report, error) {
	results := make([]*Result, len(entries))
	var (
		blocked  atomic.Bool
		stopErr  error
		stopOnce sync.Once
		stopped  = make(chan struct{})
		wg       sync.WaitGroup
	)
	stop := func(err error) {
		stopOnce.Do(func() { stopErr = err; close(stopped) })
	}
	jobs := make(chan int)
	for range min(max(a.Workers, 1), len(entries)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			started := 0
			for i := range jobs {
				if blocked.Load() {
					results[i] = notAttempted(entries[i])
					continue
				}
				if started > 0 && a.Pause != nil {
					if err := a.Pause(ctx); err != nil {
						stop(err)
						continue
					}
				}
				started++
				res := a.archiveOne(ctx, entries[i], opts)
				results[i] = &res
				// A bot check applies to the whole address: stop instead of hammering.
				if errors.Is(res.Err, domain.ErrBotCheck) {
					blocked.Store(true)
				}
			}
		}()
	}
feed:
	for i := range entries {
		select {
		case jobs <- i:
		case <-ctx.Done():
			break feed
		case <-stopped:
			break feed
		}
	}
	close(jobs)
	wg.Wait()

	var rep Report
	for _, r := range results {
		if r != nil {
			rep.Results = append(rep.Results, *r)
		}
	}
	if err := ctx.Err(); err != nil {
		return rep, err
	}
	return rep, stopErr
}

// notAttempted reports an entry skipped because an earlier video hit a bot check.
func notAttempted(e ports.Entry) *Result {
	return &Result{URL: e.URL, Status: StatusBlocked,
		Err: fmt.Errorf("not attempted after an earlier block: %w", domain.ErrBotCheck)}
}
