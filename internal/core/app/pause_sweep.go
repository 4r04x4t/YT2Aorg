package app

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// sweepAgain is how long the archive's answer about a waiting video counts. Its
	// job looks once more before it contacts the site.
	sweepAgain = 24 * time.Hour
	// pausedKind and pausedMessage are what a job carries that waits for a paused site.
	pausedKind    = "bot_check"
	pausedMessage = "site requests are paused"
	// rateLimitedKind is the kind of a job whose site wants fewer requests. The
	// others of the site wait as pausedKind.
	rateLimitedKind = "rate_limited"
)

// PauseSweep deals with all videos of a paused site together. archive.org is searched
// for them once, a hundred at a time, and those that it does not have wait for the end
// of the pause. Otherwise every waiting job would ask archive.org two questions at
// every pause, which are thousands for a large channel. The dispatchers of a process
// share one instance. A nil PauseSweep leaves every job to itself.
type PauseSweep struct {
	Archived ArchivedVideos

	mu sync.Mutex
	// answers holds what the archive said about a video, by its address.
	answers map[string]sweepAnswer
}

type sweepAnswer struct {
	at       time.Time
	archived bool
}

// postpone lets the videos of the site of job that archive.org does not have wait
// until the end of the pause. done is true when job is one of them, so that nothing is
// left to ask.
func (d *Dispatcher) postpone(ctx context.Context, job domain.Job, until time.Time) (done bool) {
	store, ok := d.Store.(ports.JobPostpone)
	if d.Sweep == nil || !ok || !sweepable(job) {
		return false
	}
	p, now, site := d.Sweep, d.now(), siteKey(job.URL)
	p.mu.Lock()
	defer p.mu.Unlock()
	waiting, err := queuedJobs(ctx, d.Store, func(other domain.Job) bool {
		return sweepable(other) && siteKey(other.URL) == site && !other.NotBefore.After(now)
	})
	if err != nil {
		d.logStoreFailure("cannot look for the videos of a paused site", err)
		return false
	}
	p.search(ctx, append(waiting, job), now)
	if ctx.Err() != nil {
		return false
	}
	var ids []string
	for _, other := range waiting {
		if !p.answers[other.URL].archived {
			ids = append(ids, other.ID)
		}
	}
	if len(ids) > 0 {
		moved, err := store.PostponeJobs(ctx, ids, until, pausedKind, pausedMessage)
		if err != nil {
			d.logStoreFailure("cannot postpone the videos of a paused site", err)
		} else if d.Logger != nil {
			d.Logger.Info("videos wait for a paused site", "site", site, "jobs", moved, "until", until.UTC().Format(time.RFC3339))
		}
	}
	return !p.answers[job.URL].archived
}

// sweepable reports a job that has nothing to do but to wait for its site. One that
// has sent files asks archive.org about its own item, and a stream is not archived yet.
func sweepable(job domain.Job) bool { return job.Kind != domain.JobLive && !hasItem(job) }

// search looks for the videos that the archive was not asked about lately. What stays
// without an answer counts as not archived for now. p.mu must be held.
func (p *PauseSweep) search(ctx context.Context, jobs []domain.Job, now time.Time) {
	if p.answers == nil {
		p.answers = make(map[string]sweepAnswer)
	}
	maps.DeleteFunc(p.answers, func(_ string, answer sweepAnswer) bool { return now.Sub(answer.at) >= sweepAgain })
	var entries []ports.Entry
	for _, job := range jobs {
		entry, known := KnownLink(job.URL)
		if _, asked := p.answers[job.URL]; known && !asked {
			entries = append(entries, entry)
		}
	}
	if len(entries) == 0 {
		return
	}
	items, err := p.Archived.Among(ctx, entries)
	for i, entry := range entries {
		if _, archived := items[i]; archived || err == nil {
			p.answers[entry.URL] = sweepAnswer{at: now, archived: archived}
		}
	}
}
