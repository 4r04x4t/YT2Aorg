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
	link  string // see linkOf
	done  *Result
}

// runAll processes entries with a.Workers workers (at least one).
func (a *Archiver) runAll(ctx context.Context, url string, entries []ports.Entry, opts Options) (Report, error) {
	jobs := make([]job, len(entries))
	for i, e := range entries {
		jobs[i] = job{entry: e, link: linkOf(url, e, len(entries))}
	}
	return a.runJobs(ctx, jobs, opts)
}

// runJobs processes jobs with a.Workers workers (at least one) and returns
// the results in job order. A bot check stops new work, and so does a refusal
// by the Internet Archive that every later video would meet: videos not yet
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
	blocked  atomic.Pointer[error] // why videos not yet started are left out
	stopErr  error
	stopOnce sync.Once
	stopped  chan struct{}

	mu       sync.Mutex
	active   int  // videos in progress
	refusals int  // refused attempts to create an item
	uploaded bool // whether any video was archived
}

// stop ends the run early with err.
func (r *run) stop(err error) {
	r.stopOnce.Do(func() { r.stopErr = err; close(r.stopped) })
}

// work is one worker: it takes job indices from queue until it is closed.
func (r *run) work(ctx context.Context, queue <-chan int) {
	started := 0
	for i := range queue {
		if done := r.jobs[i].done; done != nil {
			r.results[i] = done
			continue
		}
		if started > 0 && r.a.Pause != nil && r.blocked.Load() == nil {
			if err := r.a.Pause(ctx); err != nil {
				r.stop(err)
				continue
			}
		}
		if cause := r.blocked.Load(); cause != nil {
			r.results[i] = notAttempted(r.jobs[i].entry.URL, *cause)
			continue
		}
		started++
		r.begin()
		opts := r.opts
		opts.link = r.jobs[i].link
		res := r.a.archiveOne(ctx, r.jobs[i].entry, opts)
		r.results[i] = &res
		if cause := r.end(res); cause != nil {
			r.blocked.Store(&cause)
		}
	}
}

// begin counts a video in progress.
func (r *run) begin() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active++
}

// end counts a finished video and returns why the rest of the run cannot
// succeed either, or nil. A bot check applies to the whole address: stop
// instead of hammering. Rejected keys apply to every upload. A refusal to
// create an item can concern that item or the whole collection. It is taken
// for the collection when nothing in this run speaks against it: no video was
// archived, and none that is still in progress may yet be. A second refusal
// settles it without waiting for those.
func (r *run) end(res Result) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active--
	r.uploaded = r.uploaded || res.Status == StatusDone
	switch {
	case errors.Is(res.Err, domain.ErrBotCheck):
		return domain.ErrBotCheck
	case errors.Is(res.Err, domain.ErrArchiveKeys):
		return domain.ErrArchiveKeys
	case errors.Is(res.Err, errCreateRefused):
		r.refusals++
		if !r.uploaded && (r.active == 0 || r.refusals > 1) {
			return fmt.Errorf("%w: %w", domain.ErrArchiveAccess, errCreateRefused)
		}
	}
	return nil
}

// notAttempted reports a video or link left out because of what an earlier
// one met.
func notAttempted(url string, cause error) *Result {
	return &Result{URL: url, Status: StatusBlocked,
		Err: fmt.Errorf("not attempted after an earlier block: %w", cause)}
}
