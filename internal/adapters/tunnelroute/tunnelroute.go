// Package tunnelroute is what the routes through a VPN have in common (ADR-0023): when a
// tunnel is opened, left alone and given up, and how a site is reached through it. How the
// tunnel itself works is the business of routewg and routeovpn.
package tunnelroute

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/tunneldns"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

const (
	dialTimeout = 30 * time.Second
	// A tunnel that is down is tried again after firstWait, then twice as long, up to
	// longestWait.
	firstWait   = 5 * time.Second
	longestWait = 5 * time.Minute
	// refusedWait is the pause after a refused login: some servers lock an account that
	// tries too often, and others refuse only because the last session has not ended yet.
	refusedWait = time.Hour
	// deadTargets is how many different sites in a row must fail before the VPN is to
	// blame and not the site.
	deadTargets = 3
)

// Link is a tunnel that is open.
type Link interface {
	// Dial connects to an address through the tunnel.
	Dial(ctx context.Context, address netip.AddrPort) (net.Conn, error)
	// Lookup asks the DNS servers in the tunnel for IPv4 or IPv6 addresses.
	Lookup(ctx context.Context, host string, six bool) ([]netip.Addr, error)
	// Has reports whether the tunnel carries IPv4 or IPv6.
	Has(six bool) bool
	// Reaches reports whether packets to an address have a way through the tunnel.
	Reaches(address netip.Addr) bool
	// Watch returns the reason when the tunnel is lost, or "" when ctx ends.
	Watch(ctx context.Context) domain.RouteProblem
	// Close ends the tunnel. Nothing of it runs any more afterwards.
	Close()
}

// Options describe a route.
type Options struct {
	// Name is the name of the route.
	Name string
	// Open opens the tunnel, or says why it cannot. failed counts the starts that failed
	// before.
	Open func(ctx context.Context, failed int) (Link, domain.RouteProblem)
	// Limit is how long that may take.
	Limit time.Duration
	// Now is for tests.
	Now func() time.Time
}

// Route implements ports.RouteRuntime.
type Route struct {
	opts  Options
	plain *http.Transport
	ctx   context.Context // ends with Close
	stop  context.CancelFunc
	work  sync.WaitGroup

	mu       sync.Mutex
	state    domain.RouteState
	problem  domain.RouteProblem
	until    time.Time // when it is tried again
	wait     time.Duration
	failed   int // starts that failed
	running  *tunnel
	starting chan struct{}   // closed when a start has ended; nil when there is none
	dead     map[string]bool // sites that failed since the last success
}

var _ ports.RouteRuntime = (*Route)(nil)

// New returns a route. It opens nothing yet.
func New(opts Options) *Route {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	t := &Route{opts: opts, state: domain.RouteUnused}
	t.ctx, t.stop = context.WithCancel(context.Background())
	t.plain = &http.Transport{
		IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: 2 * time.Minute, DisableCompression: true,
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) { return t.Dial(ctx, address) },
	}
	return t
}

// Plain implements ports.RouteRuntime.
func (t *Route) Plain() http.RoundTripper { return t.plain }

// State implements ports.RouteRuntime.
func (t *Route) State() (domain.RouteState, domain.RouteProblem) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state, t.problem
}

// Ready implements ports.RouteRuntime. It opens the tunnel when there is none, and leaves
// one that did not work alone for a while.
func (t *Route) Ready(ctx context.Context) error {
	_, err := t.ready(ctx)
	return err
}

func (t *Route) ready(ctx context.Context) (*tunnel, error) {
	for {
		t.mu.Lock()
		switch {
		case t.ctx.Err() != nil:
			defer t.mu.Unlock()
			return nil, t.down(domain.RouteUnreachable)
		case t.problem != "" && t.opts.Now().Before(t.until):
			defer t.mu.Unlock()
			return nil, t.down(t.problem)
		case t.running != nil:
			defer t.mu.Unlock()
			if t.problem != "" { // its pause is over, so it gets another chance
				t.state, t.problem, t.dead = domain.RouteUp, "", nil
			}
			return t.running, nil
		case t.starting == nil:
			t.starting = make(chan struct{})
			t.work.Add(1)
			go t.start(t.starting)
		}
		started := t.starting
		t.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-started:
		}
	}
}

// start opens a tunnel for everybody who waits for it, also when one of them gives up.
func (t *Route) start(done chan struct{}) {
	defer t.work.Done()
	ctx, cancel := context.WithTimeout(t.ctx, t.opts.Limit)
	defer cancel()
	t.mu.Lock()
	failed := t.failed
	t.mu.Unlock()
	link, problem := t.opts.Open(ctx, failed)
	t.mu.Lock()
	defer t.mu.Unlock()
	defer close(done)
	t.starting = nil
	if problem != "" {
		t.failed++
		_ = t.fail(problem) // whoever waits asks again and gets it
		return
	}
	opened := &tunnel{Link: link, conns: map[*connection]bool{}}
	t.state, t.problem, t.dead, t.running = domain.RouteUp, "", nil, opened
	t.work.Add(1)
	go t.guard(opened)
}

// guard closes a tunnel that is lost, or when the route is closed.
func (t *Route) guard(opened *tunnel) {
	defer t.work.Done()
	problem := opened.Watch(t.ctx)
	t.mu.Lock()
	t.running = nil
	if problem != "" {
		_ = t.fail(problem) // the next request gets it
	}
	t.mu.Unlock()
	t.plain.CloseIdleConnections()
	opened.close()
}

// Close implements ports.RouteRuntime. Nothing of the tunnel runs any more afterwards.
func (t *Route) Close() error {
	t.mu.Lock()
	t.stop() // under the lock, so that nothing starts after the wait
	t.mu.Unlock()
	t.work.Wait()
	t.plain.CloseIdleConnections()
	return nil
}

// Dial implements ports.RouteRuntime.
func (t *Route) Dial(ctx context.Context, address string) (net.Conn, error) {
	running, err := t.ready(ctx)
	if err != nil {
		return nil, err
	}
	limited, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	opened, err := t.through(limited, running, address)
	switch {
	case err == nil:
		t.worked()
		return opened, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, tunneldns.ErrNoAddress), errors.Is(err, errNotPublic), errors.Is(err, errNoWay):
		return nil, fmt.Errorf("the VPN did not reach the site: %w", err) // no fault of the VPN
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.running != running { // it broke meanwhile
		return nil, t.down(cmp.Or(t.problem, domain.RouteUnreachable))
	}
	if t.dead == nil {
		t.dead = map[string]bool{}
	}
	if t.dead[address] = true; len(t.dead) < deadTargets {
		return nil, fmt.Errorf("the VPN did not reach the site: %w", err)
	}
	problem := domain.RouteCarriesNothing
	if errors.Is(err, tunneldns.ErrSilent) {
		problem = domain.RouteDNSSilent
	}
	return nil, t.fail(problem)
}

var (
	errNotPublic = errors.New("the name leads to an address that is not on the public Internet")
	errNoWay     = errors.New("the settings of the tunnel have no way to its address")
)

// through connects to a site by IPv4 when that is possible. The addresses of media are
// often bound to the address that asked for them, so the family must not change by chance.
func (t *Route) through(ctx context.Context, running *tunnel, address string) (net.Conn, error) {
	host, service, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errNoWay
	}
	port, err := strconv.ParseUint(service, 10, 16)
	if err != nil {
		return nil, errNoWay
	}
	failure := errNoWay
	for _, six := range []bool{false, true} {
		if !running.Has(six) {
			continue
		}
		opened, err := t.family(ctx, running, host, uint16(port), six)
		if err == nil {
			return opened, nil
		}
		// A name with addresses of one family only is normal.
		if failure == errNoWay || !errors.Is(err, tunneldns.ErrNoAddress) && !errors.Is(err, errNoWay) {
			failure = err
		}
	}
	return nil, failure
}

// family connects by IPv4 or by IPv6. IPv4 leaves half of the time to IPv6.
func (t *Route) family(ctx context.Context, running *tunnel, host string, port uint16, six bool) (net.Conn, error) {
	if end, ok := ctx.Deadline(); ok && !six && running.Has(true) {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Until(end)/2)
		defer cancel()
	}
	found, err := resolve(ctx, running, host, six)
	if err != nil {
		return nil, err
	}
	return t.first(ctx, running, found, port)
}

func resolve(ctx context.Context, running *tunnel, host string, six bool) ([]netip.Addr, error) {
	if written, err := netip.ParseAddr(host); err == nil {
		if written = written.Unmap(); written.Is6() == six {
			return []netip.Addr{written}, nil
		}
		return nil, errNoWay
	}
	return running.Lookup(ctx, host, six)
}

// first connects to the first address that answers, and gives each its share of the time.
func (t *Route) first(ctx context.Context, running *tunnel, found []netip.Addr, port uint16) (net.Conn, error) {
	failure := errNoWay
	for i, address := range found {
		if !route.PublicAddress(address) {
			failure = errNotPublic
			continue
		}
		if !running.Reaches(address) {
			continue
		}
		limited, cancel := ctx, context.CancelFunc(func() {})
		if end, ok := ctx.Deadline(); ok {
			limited, cancel = context.WithTimeout(ctx, time.Until(end)/time.Duration(len(found)-i))
		}
		opened, err := running.dial(limited, netip.AddrPortFrom(address, port))
		cancel()
		if err == nil {
			return opened, nil
		}
		failure = err
	}
	return nil, failure
}

func (t *Route) worked() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.running != nil {
		t.state, t.problem, t.dead, t.wait = domain.RouteUp, "", nil, 0
	}
}

// fail leaves the route alone for a while. t.mu must be held.
func (t *Route) fail(problem domain.RouteProblem) error {
	t.wait = min(max(2*t.wait, firstWait), longestWait)
	wait := t.wait
	if problem == domain.RouteLoginRefused {
		wait = refusedWait
	}
	t.until = t.opts.Now().Add(wait + rand.N(wait/5+1)) // #nosec G404 -- jitter, not security
	t.state, t.problem = domain.RouteDown, problem
	if problem.Lasting() {
		t.state = domain.RouteBroken // looked at again, because the owner may repair it
	}
	return t.down(problem)
}

func (t *Route) down(problem domain.RouteProblem) error {
	return &domain.RouteDownError{Troubles: []domain.RouteTrouble{{Route: t.opts.Name, Problem: problem}}}
}

// tunnel is an open tunnel with its connections.
type tunnel struct {
	Link
	mu    sync.Mutex
	conns map[*connection]bool // nil when the tunnel is closed
}

// dial connects to an address through the tunnel. The connection ends with it.
func (t *tunnel) dial(ctx context.Context, address netip.AddrPort) (net.Conn, error) {
	opened, err := t.Dial(ctx, address)
	if err != nil {
		return nil, err
	}
	c := &connection{Conn: opened, tunnel: t}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conns == nil {
		_ = opened.Close()
		return nil, net.ErrClosed
	}
	t.conns[c] = true
	return c, nil
}

// close ends all connections, too: nothing else would tell them that the tunnel is gone.
func (t *tunnel) close() {
	t.mu.Lock()
	conns := t.conns
	t.conns = nil
	t.mu.Unlock()
	for c := range conns {
		_ = c.Conn.Close()
	}
	t.Close()
}

type connection struct {
	net.Conn
	tunnel *tunnel
}

// Close implements net.Conn.
func (c *connection) Close() error {
	c.tunnel.mu.Lock()
	delete(c.tunnel.conns, c)
	c.tunnel.mu.Unlock()
	return c.Conn.Close()
}

// CloseWrite tells the other side that nothing more comes.
func (c *connection) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return nil
}
