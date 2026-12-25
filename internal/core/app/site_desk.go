package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// maxSiteName is the length of the longest host name.
const maxSiteName = 253

// ErrSite reports a text that is no host name.
var ErrSite = errors.New("this is not the name of a site")

// SiteDesk shows the sites that are left alone after a bot check, and ends such
// a pause early.
type SiteDesk struct {
	Store ports.SiteResumeStore
	// Cooldown is the pause that the workers of this process share.
	Cooldown *SiteCooldown
	// Notices, when set, forgets the pause, so that the next one is told again.
	Notices *PauseNotices
	// OnResume, when set, is told which jobs go on.
	OnResume func(jobs []string)
	Now      func() time.Time
}

func (d *SiteDesk) paused(ctx context.Context) ([]domain.SitePause, error) {
	pauses, err := d.Store.SitePauses(ctx)
	if err != nil {
		return nil, fmt.Errorf("list paused sites: %w", err)
	}
	return pauses, nil
}

// PausedFor returns the pauses of the sites that the links lead to.
func (d *SiteDesk) PausedFor(ctx context.Context, urls []string) ([]domain.SitePause, error) {
	if len(urls) == 0 {
		return nil, nil
	}
	pauses, err := d.paused(ctx)
	if err != nil || len(pauses) == 0 {
		return nil, err
	}
	sites := make(map[string]bool)
	for _, url := range urls {
		sites[SiteOf(url)] = true
	}
	return slices.DeleteFunc(pauses, func(pause domain.SitePause) bool { return !sites[pause.Site] }), nil
}

// Resume ends the pause of the site that host belongs to, and returns how many
// jobs go on. The next bot check pauses it again.
func (d *SiteDesk) Resume(ctx context.Context, actor Actor, host string) (int, error) {
	if err := actor.checkAdmin(); err != nil {
		return 0, err
	}
	if host == "" || len(host) > maxSiteName || strings.Trim(strings.ToLower(host), "abcdefghijklmnopqrstuvwxyz0123456789.-") != "" {
		return 0, ErrSite
	}
	return d.resume(ctx, siteKey("https://"+host))
}

func (d *SiteDesk) resume(ctx context.Context, site string) (int, error) {
	if err := d.Store.ResumeSite(ctx, site); err != nil {
		return 0, fmt.Errorf("end the pause of a site: %w", err)
	}
	if d.Cooldown != nil {
		d.Cooldown.resume(site)
	}
	d.Notices.forget(site)
	jobs, err := d.Store.StartWaitingJobs(ctx, d.now(), func(url string) bool { return siteKey(url) == site })
	if err != nil {
		return 0, fmt.Errorf("start the waiting jobs of a site: %w", err)
	}
	if d.OnResume != nil {
		d.OnResume(jobs)
	}
	return len(jobs), nil
}

// ResumeAfterChange ends the pauses that are older than the cookies or the proxy
// that the server uses now: they say nothing about the new ones.
func (d *SiteDesk) ResumeAfterChange(ctx context.Context, changed time.Time) error {
	pauses, err := d.paused(ctx)
	if err != nil {
		return err
	}
	pauses = slices.DeleteFunc(pauses, func(pause domain.SitePause) bool { return !pause.Since.Before(changed) })
	for _, pause := range pauses {
		if _, err := d.resume(ctx, pause.Site); err != nil {
			return err
		}
	}
	return nil
}

func (d *SiteDesk) now() time.Time {
	if d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

// resume forgets the pause of a site.
func (c *SiteCooldown) resume(site string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.until, site)
}
