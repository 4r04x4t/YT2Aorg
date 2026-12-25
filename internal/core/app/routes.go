package app

import (
	"context"
	"errors"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// routeDownKind is the error kind of a job that waits because no route to the video
	// sites works.
	routeDownKind = "route_down"
	// routeNotAllowedKind is the kind of a job that is blocked because none of the
	// routes may carry its requests.
	routeNotAllowedKind = "route_not_allowed"
	// routesForbiddenKind is the kind of a job on a computer that must not use proxies.
	routesForbiddenKind = "routes_forbidden"

	routeDownPause = time.Minute
	// maxRouteTries bounds how many routes one request is sent through, also when the
	// rests of the routes cannot be stored.
	maxRouteTries = 8
)

// SiteRoutes knows the routes to the video sites (ADR-0023). *route.Gate implements it.
// Where it is nil, a bot check concerns the whole site, as with one proxy or none.
type SiteRoutes interface {
	// AfterBotCheck lets the route of ticket rest for site and tells whether another
	// one may be used now. Otherwise until is when the first rest ends, or zero.
	AfterBotCheck(ctx context.Context, ticket *domain.RouteTicket, site string) (until time.Time, free bool)
}

// RouteRest returns how long a route rests for a site after so many bot checks in a row.
// It is the pause that the site gets without routes.
func RouteRest(site string, strikes int) time.Duration {
	d := &Dispatcher{}
	return min(time.Until(d.botCheckRetryAt("https://"+site, strikes)), maxSiteCooldown)
}

// afterBotCheck returns until when the site behind url has to be left alone. planned is
// the answer without routes. free reports that another route may be used, so that only
// the pauses between two videos count.
func afterBotCheck(
	ctx context.Context, routes SiteRoutes, ticket *domain.RouteTicket, url string, planned time.Time,
) (until time.Time, free bool) {
	if routes == nil {
		return planned, false
	}
	until, free = routes.AfterBotCheck(context.WithoutCancel(ctx), ticket, siteKey(url))
	if until.IsZero() {
		until = planned
	}
	return until, free
}

// anotherRoute reports whether a request that met a bot check may be sent once more,
// through another route. It keeps the pause between two videos first.
func (a *Archiver) anotherRoute(ctx context.Context, url string, ticket *domain.RouteTicket, err error) bool {
	if a.Routes == nil || !errors.Is(err, domain.ErrBotCheck) || errors.As(err, new(*domain.RoutesRestError)) || ctx.Err() != nil {
		return false
	}
	if _, free := afterBotCheck(ctx, a.Routes, ticket, url, time.Time{}); !free {
		return false
	}
	return a.Pause == nil || a.Pause(ctx) == nil
}

// siteLeft reports whether videos of the site behind url may still be asked for after a
// bot check.
func (a *Archiver) siteLeft(ctx context.Context, url string) bool {
	if a.Routes == nil {
		return false
	}
	_, free := afterBotCheck(ctx, a.Routes, nil, url, time.Time{})
	return free
}

// ticketFor returns the route of a video: that of the job, that with which its page was
// read a moment ago, or none yet.
func ticketFor(opts Options) *domain.RouteTicket {
	switch {
	case opts.Fetch.Route != nil:
		return opts.Fetch.Route
	case opts.probed.fresh() && opts.probed.login.Route != nil:
		return opts.probed.login.Route
	}
	return domain.NewRouteTicket()
}

// archiveByRoutes archives a video. A command that is no job of the queue tries it again
// itself when another route is left after a bot check; the queue does that with its jobs.
func (a *Archiver) archiveByRoutes(ctx context.Context, job job, opts Options) Result {
	queued := opts.Fetch.Route != nil
	opts.Fetch.Route = ticketFor(opts)
	for try := 1; ; try++ {
		result := a.archiveOne(ctx, job.entry, opts)
		if queued || try == maxRouteTries || !a.anotherRoute(ctx, job.entry.URL, opts.Fetch.Route, result.Err) {
			return result
		}
		opts.Fetch.Route, opts.probed = domain.NewRouteTicket(), nil
	}
}
