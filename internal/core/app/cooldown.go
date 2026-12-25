package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

// twitchCooldown is the first pause after Twitch refused a request. It does not take
// a server for a robot for hours, as YouTube does, and a stream that begins during
// the pause is not recorded.
const twitchCooldown = 5 * time.Minute

// siteRest returns the first pause of a site after a bot check.
func siteRest(site string) time.Duration {
	if site == "twitch.tv" {
		return twitchCooldown
	}
	return defaultSiteCooldown
}

// SiteCooldown is a concurrency-safe pause shared by all local dispatchers.
// A bot check from one worker therefore stops the rest of the pool from
// contacting the same site.
type SiteCooldown struct {
	mu    sync.Mutex
	until map[string]time.Time
}

// SitePacer coordinates pauses between jobs for the same site in one process.
type SitePacer struct {
	// Pauses replaces the dispatchers' pause for single sites. The keys are those
	// of SiteKey. It must not change once a job runs.
	Pauses map[string]func(context.Context) error

	mu    sync.Mutex
	sites map[string]*sitePace
}

type sitePace struct {
	gate chan struct{}
	// started means that the site was contacted before.
	started atomic.Bool
}

// site returns the state of a site.
func (p *SitePacer) site(site string) *sitePace {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sites == nil {
		p.sites = make(map[string]*sitePace)
	}
	state := p.sites[site]
	if state == nil {
		state = &sitePace{gate: make(chan struct{}, 1)}
		state.gate <- struct{}{}
		p.sites[site] = state
	}
	return state
}

// pass records a contact that cannot wait for its turn. The next one keeps the
// pause.
func (p *SitePacer) pass(site string) { p.site(site).started.Store(true) }

func (p *SitePacer) wait(ctx context.Context, site string, pause func(context.Context) error) error {
	state := p.site(site)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-state.gate:
	}
	defer func() { state.gate <- struct{}{} }()
	if err := ctx.Err(); err != nil {
		return err
	}
	if own := p.Pauses[site]; own != nil {
		pause = own
	}
	if state.started.Load() {
		if err := pause(ctx); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	state.started.Store(true)
	return nil
}

type siteCooldownStore interface {
	PauseSite(context.Context, string, time.Time) error
	PausedUntil(context.Context, string) (time.Time, bool, error)
}

func (d *Dispatcher) pauseSite(ctx context.Context, raw string, until time.Time) {
	key := siteKey(raw)
	d.cacheSitePause(key, until)
	if store, ok := d.Store.(siteCooldownStore); ok {
		ctx, cancel := outcomeContext(ctx)
		defer cancel()
		if err := store.PauseSite(ctx, key, until); err != nil && d.Logger != nil {
			d.Logger.Warn("site cooldown persistence failed", "site", key, "error_type", fmt.Sprintf("%T", err))
		}
	}
}

func (d *Dispatcher) cacheSitePause(key string, until time.Time) {
	if d.Cooldown != nil {
		d.Cooldown.pause(key, until)
	} else {
		d.siteMu.Lock()
		if d.sitePaused == nil {
			d.sitePaused = make(map[string]time.Time)
		}
		if current := d.sitePaused[key]; until.After(current) {
			d.sitePaused[key] = until
		}
		d.siteMu.Unlock()
	}
}

func (d *Dispatcher) pausedUntil(raw string) (time.Time, bool) {
	if d.Cooldown != nil {
		return d.Cooldown.paused(siteKey(raw))
	}
	d.siteMu.Lock()
	defer d.siteMu.Unlock()
	until, ok := d.sitePaused[siteKey(raw)]
	return until, ok
}

func (d *Dispatcher) durablePausedUntil(
	ctx context.Context,
	raw string,
) (time.Time, bool, error) {
	until, ok := d.pausedUntil(raw)
	if ok && until.After(d.now()) {
		return until, true, nil
	}
	store, ok := d.Store.(siteCooldownStore)
	if !ok {
		return time.Time{}, false, nil
	}
	until, ok, err := store.PausedUntil(ctx, siteKey(raw))
	if err != nil || !ok {
		return until, ok, err
	}
	d.cacheSitePause(siteKey(raw), until)
	return until, true, nil
}

func (c *SiteCooldown) pause(site string, until time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.until == nil {
		c.until = make(map[string]time.Time)
	}
	if current := c.until[site]; until.After(current) {
		c.until[site] = until
	}
}

func (c *SiteCooldown) paused(site string) (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.until[site]
	return until, ok
}

// SiteKey returns the name under which pauses of the site behind a link, or of a
// domain, are kept. All addresses of one site have the same one.
func SiteKey(site string) string {
	if !strings.Contains(site, "://") {
		site = "https://" + site
	}
	return siteKey(site)
}

func siteKey(raw string) string { return links.Site(raw) }
