package ports

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// RouteRuntime carries the connections of one route. It is safe for concurrent use.
// Its errors that concern the route itself are *domain.RouteDownError.
type RouteRuntime interface {
	// Ready makes sure that the route can be used, and starts it when necessary. It
	// asks no video site.
	Ready(ctx context.Context) error
	// Dial connects to address, a host and port. The route resolves the name; the
	// computer never does.
	Dial(ctx context.Context, address string) (net.Conn, error)
	// Plain carries single requests that use no TLS.
	Plain() http.RoundTripper
	// State tells how it does, without asking anybody.
	State() (domain.RouteState, domain.RouteProblem)
	// Close ends its connections.
	Close() error
}

// RouteVisit is what one permitted use of a route may do.
type RouteVisit struct {
	Dial func(ctx context.Context, address string) (net.Conn, error)
	// Plain is nil when requests without TLS are not allowed.
	Plain http.RoundTripper
	// OnlyPort, when set, is the only port that may be connected to.
	OnlyPort string
}

// RouteFront is a proxy on this computer for programs such as yt-dlp. Whoever does
// not know the address of an open visit gets nothing from it.
type RouteFront interface {
	// Open returns the address of a proxy, with a login of its own, that serves visit
	// until done is called. done also ends its connections.
	Open(visit RouteVisit) (address string, done func(), err error)
}

// RouteStore keeps what has to be known after a restart, and by other processes.
type RouteStore interface {
	// RouteRests returns every rest that is noted, also those that are over.
	RouteRests(ctx context.Context) ([]domain.RouteRest, error)
	// SaveRouteRest replaces the rest of a route for a site.
	SaveRouteRest(ctx context.Context, rest domain.RouteRest) error
	// ForgetRouteRest deletes it.
	ForgetRouteRest(ctx context.Context, route, site string) error
	// EndRouteRests deletes the rests that began before a time.
	EndRouteRests(ctx context.Context, before time.Time) error
	// SwitchedOffRoutes returns the names of the routes that are switched off.
	SwitchedOffRoutes(ctx context.Context) ([]string, error)
	// SwitchRoute switches a route on or off.
	SwitchRoute(ctx context.Context, route string, on bool) error
}
