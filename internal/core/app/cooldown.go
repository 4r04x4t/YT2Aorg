package app

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

// SiteCooldown is a concurrency-safe pause shared by all local dispatchers.
// A bot check from one worker therefore stops the rest of the pool from
// contacting the same site.
type SiteCooldown struct {
	mu    sync.Mutex
	until map[string]time.Time
}

// SitePacer coordinates pauses between jobs for the same site in one process.
type SitePacer struct {
	mu    sync.Mutex
	sites map[string]*sitePace
}

type sitePace struct {
	gate    chan struct{}
	started bool
}

func (p *SitePacer) wait(ctx context.Context, site string, pause func(context.Context) error) error {
	p.mu.Lock()
	if p.sites == nil {
		p.sites = make(map[string]*sitePace)
	}
	state := p.sites[site]
	if state == nil {
		state = &sitePace{gate: make(chan struct{}, 1)}
		state.gate <- struct{}{}
		p.sites[site] = state
	}
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-state.gate:
	}
	defer func() { state.gate <- struct{}{} }()
	if err := ctx.Err(); err != nil {
		return err
	}
	if state.started {
		if err := pause(ctx); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	state.started = true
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

func siteKey(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Hostname() != "" {
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		switch host {
		case "youtu.be", "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
			return "youtube.com"
		}
		labels := strings.Split(host, ".")
		if len(labels) <= 2 {
			return host
		}
		multiLabel := map[string]bool{
			"co.uk": true, "org.uk": true, "com.au": true,
			"co.jp": true, "co.nz": true, "com.br": true,
		}
		if multiLabel[strings.Join(labels[len(labels)-2:], ".")] && len(labels) >= 3 {
			return strings.Join(labels[len(labels)-3:], ".")
		}
		return strings.Join(labels[len(labels)-2:], ".")
	}
	return raw
}
