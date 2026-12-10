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

// job is one unit of a run: a video to archive, or a link that already has
// its result (it could not be resolved).
type job struct {
	entry ports.Entry
	done  *Result
}

// runAll processes entries with a.Workers workers (at least one).
func (a *Archiver) runAll(ctx context.Context, entries []ports.Entry, opts Options) (Report, error) {
	jobs := make([]job, len(entries))
	for i, e := range entries {
		jobs[i] = job{entry: e}
	}
	return a.runJobs(ctx, jobs, opts)
}

// runJobs processes jobs with a.Workers workers (at least one) and returns
// the results in job order. A bot check stops new work: videos not yet
// started are reported as blocked. A failing Pause (cancelled context) stops
// new work and is returned.
func (a *Archiver) runJobs(ctx context.Context, jobs []job, opts Options) (Report, error) {
	r := &run{a: a, jobs: jobs, opts: opts, results: make([]*Result, len(jobs)), stopped: make(chan struct{})}
	queue := make(chan int)
	var wg sync.WaitGroup
	for range min(max(a.Workers, 1), max(len(jobs), 1)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.work(ctx, queue)
		}()
	}
feed:
	for i := range jobs {
		select {
		case queue <- i:
		case <-ctx.Done():
			break feed
		case <-r.stopped:
			break feed
		}
	}
	close(queue)
	wg.Wait()

	var rep Report
	for _, res := range r.results {
		if res != nil {
			rep.Results = append(rep.Results, *res)
		}
	}
	if err := ctx.Err(); err != nil {
		return rep, err
	}
	return rep, r.stopErr
}

// run is the shared state of one runJobs call.
type run struct {
	a        *Archiver
	jobs     []job
	opts     Options
	results  []*Result
	blocked  atomic.Bool
	stopErr  error
	stopOnce sync.Once
	stopped  chan struct{}
}

// stop ends the run early with err.
func (r *run) stop(err error) {
	r.stopOnce.Do(func() { r.stopErr = err; close(r.stopped) })
}

// work is one worker: it takes job indices from queue until it is closed.
func (r *run) work(ctx context.Context, queue <-chan int) {
	started := 0
	for i := range queue {
		switch {
		case r.jobs[i].done != nil:
			r.results[i] = r.jobs[i].done
			continue
		case r.blocked.Load():
			r.results[i] = notAttempted(r.jobs[i].entry.URL)
			continue
		}
		if started > 0 && r.a.Pause != nil {
			if err := r.a.Pause(ctx); err != nil {
				r.stop(err)
				continue
			}
		}
		started++
		res := r.a.archiveOne(ctx, r.jobs[i].entry, r.opts)
		r.results[i] = &res
		// A bot check applies to the whole address: stop instead of hammering.
		if errors.Is(res.Err, domain.ErrBotCheck) {
			r.blocked.Store(true)
		}
	}
}

// notAttempted reports a video or link skipped because an earlier one hit a
// bot check.
func notAttempted(url string) *Result {
	return &Result{URL: url, Status: StatusBlocked,
		Err: fmt.Errorf("not attempted after an earlier block: %w", domain.ErrBotCheck)}
}
