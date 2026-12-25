package ytdlp

import (
	"context"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

// Pace keeps the runs for one site apart. yt-dlp pauses between the requests of
// one run, but never before the first one, so several short runs in a row would
// reach the site without any pause. The runners of one process share one, because the
// site does not know which of them asks. The zero value is ready to use.
type Pace struct {
	mu sync.Mutex
	// last is when a run for the site began or ended most recently.
	last map[string]time.Time
}

// begin waits until gap has passed since a run for the site of url began or
// ended. The caller calls end when its own run is over.
func (p *Pace) begin(ctx context.Context, url string, gap time.Duration) (end func(), err error) {
	site := links.Site(url)
	for {
		wait := p.reserve(site, gap)
		if wait <= 0 {
			return func() { p.note(site) }, nil
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// reserve takes the site for a run that begins now, or returns how long to wait
// before the next try.
func (p *Pace) reserve(site string, gap time.Duration) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if last, known := p.last[site]; known {
		if wait := gap - now.Sub(last); wait > 0 {
			return wait
		}
	}
	p.set(site, now)
	return 0
}

func (p *Pace) note(site string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.set(site, time.Now())
}

func (p *Pace) set(site string, at time.Time) {
	if p.last == nil {
		p.last = map[string]time.Time{}
	}
	p.last[site] = at
}

// gap is the pause before a run: the one between the requests of that run.
func (r *Runner) gap(perCall time.Duration) time.Duration {
	if perCall > 0 {
		return perCall
	}
	return r.opts.SleepRequests
}
