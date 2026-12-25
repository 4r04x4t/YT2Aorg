package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// job is one unit of a run: a video to archive, or a link that already has
// its result (it could not be resolved).
type job struct {
	entry ports.Entry
	link  string // see linkOf
	// probed is the metadata of the video when the listing had to read it.
	probed *probedInfo
	done   *Result
	// position is the number of the video among all videos of a longer run.
	position int
}

// newJob returns the job for an entry that url led to, one of listed. login is
// what the site was asked with.
func newJob(url string, e ports.Entry, login domain.FetchOptions, listed int) job {
	j := job{entry: e, link: linkOf(url, e, listed)}
	if e.Info != nil {
		j.probed = &probedInfo{info: *e.Info, at: time.Now(), login: login}
	}
	return j
}

// lookAfterBlock is how many videos are still looked up in the archive after a
// block, one by one. Those of a long run were all searched for at its start.
const lookAfterBlock = 50

// runAll processes entries with a.Workers workers (at least one).
func (a *Archiver) runAll(
	ctx context.Context, url string, entries []ports.Entry, login domain.FetchOptions, opts Options,
) (Report, error) {
	jobs := make([]job, len(entries))
	for i, e := range entries {
		jobs[i] = newJob(url, e, login, len(entries))
	}
	return a.runJobs(ctx, jobs, nil, opts)
}

// runJobs processes jobs with a.Workers workers (at least one) and returns
// the results in job order. A bot check stops new work, and so does a refusal
// by the Internet Archive that every later video would meet, or a refused upload: videos not yet
// started are reported as blocked, unless they are archived already. blocked is
// such a reason when the run begins with it. A failing Pause (cancelled context)
// stops new work and is returned.
func (a *Archiver) runJobs(ctx context.Context, jobs []job, blocked error, opts Options) (Report, error) {
	opts.Visit = a.visit(opts)
	if len(jobs) != 1 {
		opts.Proof = nil
		for i := range jobs {
			if jobs[i].done == nil { // not a link without videos
				opts.of++
				jobs[i].position = opts.of
			}
		}
		if opts.Limit == 0 { // with a limit, resolveAll has looked for all of them
			a.skipArchived(ctx, jobs, opts)
		}
	}
	listed := a.planFromListing(jobs, opts)
	r := &run{a: a, jobs: jobs, opts: opts, results: make([]*Result, len(jobs)), stopped: make(chan struct{})}
	if blocked != nil {
		r.blocked.Store(&blocked)
	}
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

	rep := Report{FromListing: listed}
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

// planFromListing plans the videos of a large dry run without a look at their pages,
// all but the first one that is not archived. It returns how many. Reading every page
// costs as many requests as archiving, and sites answer only so many. A stream that
// still runs, as the listing says, is no video yet.
func (a *Archiver) planFromListing(jobs []job, opts Options) (planned int) {
	open := 0
	for _, j := range jobs {
		if j.done == nil {
			open++
		}
	}
	if !opts.DryRun || opts.PlanDetails || open <= fewVideos {
		return 0
	}
	first := true
	for i := range jobs {
		j := &jobs[i]
		if j.done != nil {
			continue
		}
		if j.entry.Kind == domain.JobLive {
			res := runningStream(j.entry)
			j.done = &res
			continue
		}
		if first {
			first = false
			continue
		}
		res := Result{URL: j.entry.URL, Title: j.entry.Title, Status: StatusPlanned, StartedAt: j.entry.StartedAt,
			Listed: true, Duration: j.entry.Duration}
		if info, ok := knownVideo(j.entry); ok && checkName(a.Items, info) == nil {
			res.Identifier = a.Items.Identifier(info)
		}
		j.done = &res
		planned++
	}
	return planned
}

// refusalOf returns the refusal of an upload that err reports, or nil.
func refusalOf(err error) error {
	switch {
	case errors.Is(err, domain.ErrArchiveSpam): // it wraps ErrArchiveRefused
		return domain.ErrArchiveSpam
	case errors.Is(err, domain.ErrArchiveRefused):
		return domain.ErrArchiveRefused
	}
	return nil
}

func (o Options) noteRefusal(err error) {
	if cause := refusalOf(err); cause != nil && o.refusal != nil {
		o.refusal.CompareAndSwap(nil, &cause)
	}
}

func (o Options) refusedInRun() error {
	if o.refusal == nil {
		return nil
	}
	if cause := o.refusal.Load(); cause != nil {
		return *cause
	}
	return nil
}

// run is the shared state of one runJobs call.
type run struct {
	a        *Archiver
	jobs     []job
	opts     Options
	results  []*Result
	blocked  atomic.Pointer[error] // why videos not yet started are left out
	refusal  atomic.Pointer[error] // see Options.refusal
	stopErr  error
	stopOnce sync.Once
	stopped  chan struct{}
	looks    atomic.Int64 // videos looked up after a block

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
	contacted := false
	for i := range queue {
		if done := r.jobs[i].done; done != nil {
			r.results[i] = done
			continue
		}
		opts := r.opts
		opts.link, opts.probed, opts.position = r.jobs[i].link, r.jobs[i].probed, r.jobs[i].position
		if cause := r.blocked.Load(); cause != nil {
			r.results[i] = r.leaveOut(ctx, r.jobs[i].entry, opts, *cause)
			continue
		}
		if ctx.Err() != nil {
			continue // the user stopped the run before this video began
		}
		v := &visit{run: r, first: !contacted}
		opts.approach, opts.refusal = v.approach, &r.refusal
		res := r.a.archiveByRoutes(ctx, r.jobs[i], opts)
		contacted = contacted || v.contacted
		switch {
		case v.interrupted:
			continue // r.stopErr says why
		case v.blocked != nil:
			res = *notAttempted(r.jobs[i].entry.URL, v.blocked)
		default:
			left := res.botChecked() && r.a.siteLeft(ctx, r.jobs[i].entry.URL)
			if cause := r.end(res, v.contacted); cause != nil && (!left || !errors.Is(cause, domain.ErrBotCheck)) {
				r.blocked.Store(&cause)
			}
		}
		r.results[i] = &res
	}
}

// visit is the contact of one video with its site.
type visit struct {
	run *run
	// first means that this worker has not contacted any site yet.
	first, contacted, interrupted bool
	// blocked is why the site must not be contacted any more.
	blocked error
}

// approach keeps the pause between two videos. It is not called for a video that
// the archive has already.
func (v *visit) approach(ctx context.Context) error {
	if v.contacted {
		return nil
	}
	if !v.first && v.run.a.Pause != nil {
		if err := v.run.a.Pause(ctx); err != nil {
			v.interrupted = true
			v.run.stop(err)
			return err
		}
	}
	if cause := v.run.blocked.Load(); cause != nil {
		v.blocked = *cause
		return *cause
	}
	v.contacted = true
	v.run.begin()
	return nil
}

// leaveOut returns the result of a video that is not started because of cause. The
// archive may still have it.
func (r *run) leaveOut(ctx context.Context, entry ports.Entry, opts Options, cause error) *Result {
	if r.looks.Add(1) <= lookAfterBlock && ctx.Err() == nil {
		if res, ok := r.a.archived(ctx, entry, opts); ok {
			return &res
		}
	}
	return notAttempted(entry.URL, cause)
}

// begin counts a video in progress.
func (r *run) begin() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active++
}

// end counts a finished video and returns why the rest of the run cannot
// succeed either, or nil. A bot check applies to the whole address: stop
// instead of hammering. Rejected keys apply to every upload, a full disk and
// a missing route to every download. A refusal to
// create an item can concern that item or the whole collection. It is taken
// for the collection when nothing in this run speaks against it: no video was
// archived, and none that is still in progress may yet be. A second refusal
// settles it without waiting for those. begun tells whether begin counted it.
func (r *run) end(res Result, begun bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if begun {
		r.active--
	}
	r.uploaded = r.uploaded || res.Status == StatusDone
	switch {
	case res.botChecked():
		return domain.ErrBotCheck
	case errors.Is(res.Err, domain.ErrArchiveKeys):
		return domain.ErrArchiveKeys
	case errors.Is(res.Err, domain.ErrRouteDown):
		return domain.ErrRouteDown
	case errors.Is(res.Err, domain.ErrDiskFull):
		return domain.ErrDiskFull
	case errors.Is(res.Err, domain.ErrUploadsHeld):
		return res.Err
	case refusalOf(res.Err) != nil:
		// Sending more after a refusal can make it worse.
		return refusalOf(res.Err)
	case errors.Is(res.Err, errCreateRefused):
		r.refusals++
		if !r.uploaded && (r.active == 0 || r.refusals > 1) {
			return fmt.Errorf("%w: %w", domain.ErrArchiveAccess, errCreateRefused)
		}
	}
	return nil
}

// ErrNotAttempted marks a video or link that was left out because of what an earlier
// one met. The error also wraps that reason.
var ErrNotAttempted = errors.New("not attempted after an earlier block")

func notAttempted(url string, cause error) *Result {
	return &Result{URL: url, Status: StatusBlocked, Err: fmt.Errorf("%w: %w", ErrNotAttempted, cause)}
}
