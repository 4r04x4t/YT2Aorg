package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// LinkGate decides which links may be opened now. After a bot check a site is
// left alone, and looking up a channel or making a plan disturbs it as much as a
// download. The pause is kept with the queue, so it also holds for the next run.
type LinkGate struct {
	// Store keeps the pauses when it is able to.
	Store ports.JobStore
	// Routes, when set, tells after a bot check when the first route may be used again.
	Routes SiteRoutes
	// MaxWait is the longest pause that is waited for.
	MaxWait time.Duration
	// OnWait, when set, is told until when the gate waits.
	OnWait func(until time.Time)

	// Now, Wait and Jitter are replaceable for tests.
	Now    func() time.Time
	Wait   func(context.Context, time.Duration) error
	Jitter func(time.Duration) time.Duration
}

// ClosedLinks are links and videos that were not looked at, because their site is
// left alone.
type ClosedLinks struct {
	Count int
	// Until is when the first of these sites may be asked again. It is zero when
	// no site is left alone, and set without a count when the only link met the
	// bot check itself.
	Until time.Time

	sites []string
}

// of reports whether the site of url is one of those that are left alone.
func (c ClosedLinks) of(url string) bool { return slices.Contains(c.sites, siteKey(url)) }

func (c *ClosedLinks) add(url string, until time.Time) {
	c.Count++
	c.leave(siteKey(url), until)
}

func (c *ClosedLinks) leave(site string, until time.Time) {
	if !slices.Contains(c.sites, site) {
		c.sites = append(c.sites, site)
	}
	if c.Until.IsZero() || until.Before(c.Until) {
		c.Until = until
	}
}

// open returns the links whose site may be asked now. asks reports whether
// opening a link sends a request to its site at all.
func (g LinkGate) open(ctx context.Context, urls []string, asks func(url string) bool) ([]string, ClosedLinks, error) {
	store, ok := g.Store.(siteCooldownStore)
	if !ok {
		return urls, ClosedLinks{}, nil
	}
	var (
		opened []string
		closed ClosedLinks
	)
	for _, url := range urls {
		if !asks(url) {
			opened = append(opened, url)
			continue
		}
		until, paused, err := store.PausedUntil(ctx, siteKey(url))
		if err != nil {
			return nil, ClosedLinks{}, err
		}
		switch pause := until.Sub(g.dispatcher().now()); {
		case !paused || pause <= 0:
		case pause > g.MaxWait:
			closed.add(url, until)
			continue
		default:
			if g.OnWait != nil {
				g.OnWait(until)
			}
			if err := g.dispatcher().wait(ctx, pause); err != nil {
				return nil, ClosedLinks{}, err
			}
		}
		opened = append(opened, url)
	}
	return opened, closed, nil
}

// note begins a pause for every site that asked for a bot check while links were
// opened. It moves what was not looked at after that from report to closed.
func (g LinkGate) note(ctx context.Context, report *Report, closed *ClosedLinks) error {
	store, ok := g.Store.(siteCooldownStore)
	var until time.Time
	for _, result := range report.Results {
		if !errors.Is(result.Err, domain.ErrBotCheck) || errors.Is(result.Err, ErrNotAttempted) {
			continue
		}
		d := g.dispatcher()
		until, _ = afterBotCheck(ctx, g.Routes, nil, result.URL, d.botCheckRetryAt(result.URL, 1))
		closed.leave(siteKey(result.URL), until)
		if ok {
			if err := store.PauseSite(ctx, siteKey(result.URL), until); err != nil {
				return err
			}
		}
	}
	if until.IsZero() {
		return nil
	}
	report.Results = slices.DeleteFunc(report.Results, func(r Result) bool {
		if !errors.Is(r.Err, ErrNotAttempted) {
			return false
		}
		closed.Count++
		return true
	})
	return nil
}

// dispatcher lends its clock and its rule for the length of a pause.
func (g LinkGate) dispatcher() *Dispatcher {
	return &Dispatcher{Now: g.Now, Wait: g.Wait, Jitter: g.Jitter}
}

// asksSite reports whether finding out what is behind url takes a request to its
// site. A link that names its video takes none.
func asksSite(url string) bool {
	_, known := KnownLink(url)
	return !known
}
