package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// SitePausedError reports a site that is left alone after a bot check. It wraps
// domain.ErrBotCheck.
type SitePausedError struct {
	Site  string
	Until time.Time
	// Cause is the refusal that has just begun the pause, or nil.
	Cause error
}

// Error implements error.
func (e *SitePausedError) Error() string {
	text := fmt.Sprintf("%s asked for a bot check, so it is not contacted before %s", e.Site, e.Until.UTC().Format(time.RFC3339))
	if e.Cause != nil {
		text += ": " + e.Cause.Error()
	}
	return text
}

// Unwrap returns domain.ErrBotCheck.
func (e *SitePausedError) Unwrap() error { return domain.ErrBotCheck }

// pausingResolver answers every lookup of a site that is left alone after a bot check
// with a *SitePausedError, without a request. A lookup that meets a bot check begins
// such a pause, for the jobs as well: whoever goes on asking is blocked for longer.
type pausingResolver struct {
	next  ports.Resolver
	store any
	// routes, when set, tells whether another route is left after a bot check.
	routes SiteRoutes
	now    func() time.Time
}

// keepPauses makes resolver leave the sites alone that store calls paused. A store that
// knows no pauses changes nothing.
func keepPauses(resolver ports.Resolver, store any, routes SiteRoutes, now func() time.Time) ports.Resolver {
	if _, ok := store.(siteCooldownStore); !ok || resolver == nil {
		return resolver
	}
	if now == nil {
		now = time.Now
	}
	return pausingResolver{next: resolver, store: store, routes: routes, now: now}
}

// Entries implements ports.Resolver.
func (r pausingResolver) Entries(ctx context.Context, url string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	if err := r.paused(ctx, url); err != nil {
		return nil, err
	}
	entries, err := r.next.Entries(ctx, url, fetch)
	return entries, r.met(ctx, url, err)
}

// Probe implements ports.Resolver.
func (r pausingResolver) Probe(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
	if err := r.paused(ctx, url); err != nil {
		return domain.Info{}, err
	}
	info, err := r.next.Probe(ctx, url, fetch)
	return info, r.met(ctx, url, err)
}

func (r pausingResolver) paused(ctx context.Context, url string) error {
	return pausedSite(ctx, r.store, url, r.now())
}

// pausedSite returns a *SitePausedError when store says that the site of url is left alone
// at the time now, and otherwise nil. When the store cannot tell, the lookup goes on.
func pausedSite(ctx context.Context, store any, url string, now time.Time) error {
	pauses, ok := store.(siteCooldownStore)
	if !ok {
		return nil
	}
	site := siteKey(url)
	until, paused, err := pauses.PausedUntil(ctx, site)
	if err != nil || !paused || !until.After(now) {
		return nil
	}
	return &SitePausedError{Site: site, Until: until}
}

// met begins a pause when a lookup ended with a bot check.
func (r pausingResolver) met(ctx context.Context, url string, err error) error {
	if !errors.Is(err, domain.ErrBotCheck) || ctx.Err() != nil {
		return err
	}
	site := siteKey(url)
	until, free := afterBotCheck(ctx, r.routes, nil, url, LinkGate{Now: r.now}.dispatcher().botCheckRetryAt(url, 1))
	if free {
		return err // the next lookup takes the other route
	}
	if err := r.store.(siteCooldownStore).PauseSite(ctx, site, until); err != nil {
		return err
	}
	return &SitePausedError{Site: site, Until: until, Cause: err}
}
