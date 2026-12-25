// Package routewg is a route through a WireGuard server (ADR-0023). WireGuard and the
// network behind it run inside the program: it needs no rights and changes neither the
// routes nor the DNS nor the firewall of the computer. It reads a normal wg-quick file
// and never runs the commands in it.
package routewg

import (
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
	// greetFor is how long the server has for its first answer: three tries.
	greetFor = 15 * time.Second
	// patience is how long the server may be silent after a packet. It leaves time for
	// two new handshakes.
	patience = 25 * time.Second
	// probe is how long a connection may be silent before TCP asks whether the other side
	// is there. Otherwise nobody would notice that the server has gone while a program
	// only waits.
	probe       = 30 * time.Second
	dialTimeout = 30 * time.Second
	// A tunnel that is down is tried again after firstWait, then twice as long, up to
	// longestWait.
	firstWait   = 5 * time.Second
	longestWait = 5 * time.Minute
	// deadTargets is how many different sites in a row must fail before the VPN is to
	// blame and not the site.
	deadTargets = 3
)

// Options describe a route.
type Options struct {
	// Name is the name of the route.
	Name string
	// File is the text of the wg-quick file.
	File string
	// DNS, when set, replaces the DNS servers of the file.
	DNS []netip.Addr

	// Now, Greet, Patience and Probe are for tests.
	Now                    func() time.Time
	Greet, Patience, Probe time.Duration
	// Lookup finds the VPN server itself; nil asks the computer, because there is no
	// tunnel yet that could be asked.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
}

// Tunnel implements ports.RouteRuntime.
type Tunnel struct {
	opts    Options
	profile *profile
	plain   *http.Transport
	ctx     context.Context // ends with Close
	stop    context.CancelFunc
	work    sync.WaitGroup

	mu       sync.Mutex
	state    domain.RouteState
	problem  domain.RouteProblem
	until    time.Time // when it is tried again
	wait     time.Duration
	tries    int // starts that failed
	running  *tunnel
	starting chan struct{}   // closed when a start has ended; nil when there is none
	dead     map[string]bool // sites that failed since the last success
}

var _ ports.RouteRuntime = (*Tunnel)(nil)

// New reads the file of a route. It connects to nothing yet. The error is a *Refusal.
func New(opts Options) (*Tunnel, error) {
	parsed, err := parse(opts.File)
	if err != nil {
		return nil, err
	}
	if err := parsed.narrow(opts.DNS); err != nil {
		return nil, err
	}
	opts.File = ""
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Greet == 0 {
		opts.Greet = greetFor
	}
	if opts.Patience == 0 {
		opts.Patience = patience
	}
	if opts.Probe == 0 {
		opts.Probe = probe
	}
	if opts.Lookup == nil {
		opts.Lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	t := &Tunnel{opts: opts, profile: parsed, state: domain.RouteUnused}
	t.ctx, t.stop = context.WithCancel(context.Background())
	t.plain = &http.Transport{
		IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: 2 * time.Minute, DisableCompression: true,
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) { return t.Dial(ctx, address) },
	}
	return t, nil
}

// Via returns the host and port of the first VPN server.
func (t *Tunnel) Via() string {
	return net.JoinHostPort(t.profile.peers[0].host, t.profile.peers[0].port)
}

// Ignored returns the names of the settings in the file that have no effect, such as
// PostUp.
func (t *Tunnel) Ignored() []string { return t.profile.ignored }

// Plain implements ports.RouteRuntime.
func (t *Tunnel) Plain() http.RoundTripper { return t.plain }

// State implements ports.RouteRuntime.
func (t *Tunnel) State() (domain.RouteState, domain.RouteProblem) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state, t.problem
}

// Ready implements ports.RouteRuntime. It opens the tunnel when there is none, and leaves
// a server that did not answer alone for a while.
func (t *Tunnel) Ready(ctx context.Context) error {
	_, err := t.ready(ctx)
	return err
}

func (t *Tunnel) ready(ctx context.Context) (*tunnel, error) {
	for {
		t.mu.Lock()
		switch {
		case t.ctx.Err() != nil:
			defer t.mu.Unlock()
			return nil, t.down(domain.RouteUnreachable)
		case t.state == domain.RouteDown && t.opts.Now().Before(t.until):
			defer t.mu.Unlock()
			return nil, t.down(t.problem)
		case t.running != nil:
			defer t.mu.Unlock()
			t.state, t.problem, t.dead = domain.RouteUp, "", nil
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
func (t *Tunnel) start(done chan struct{}) {
	defer t.work.Done()
	ctx, cancel := context.WithTimeout(t.ctx, t.opts.Greet)
	defer cancel()
	opened, problem := t.connect(ctx)
	t.mu.Lock()
	defer t.mu.Unlock()
	defer close(done)
	t.starting = nil
	if problem != "" {
		t.tries++
		_ = t.fail(problem) // whoever waits asks again and gets it
		return
	}
	t.state, t.problem, t.dead, t.running = domain.RouteUp, "", nil, opened
	t.work.Add(1)
	go t.guard(opened)
}

func (t *Tunnel) connect(ctx context.Context) (*tunnel, domain.RouteProblem) {
	servers, err := t.servers(ctx)
	if err != nil {
		return nil, domain.RouteUnreachable
	}
	opened, err := open(t.profile, servers, t.opts.Probe)
	if err != nil {
		return nil, domain.RouteUnreachable
	}
	if err := opened.greet(ctx, t.profile); err != nil {
		opened.close()
		return nil, domain.RouteNoHandshake
	}
	return opened, ""
}

// servers finds the addresses of the VPN servers. The computer tells which ones it has a
// way to; no packet is sent for that. A server with several gets its turns one after
// another.
func (t *Tunnel) servers(ctx context.Context) ([]netip.AddrPort, error) {
	t.mu.Lock()
	try := t.tries
	t.mu.Unlock()
	var servers []netip.AddrPort
	for _, one := range t.profile.peers {
		found, err := t.opts.Lookup(ctx, one.host)
		if err != nil {
			return nil, err
		}
		port, err := strconv.ParseUint(one.port, 10, 16)
		if err != nil {
			return nil, err
		}
		var usable []netip.AddrPort
		for _, address := range found {
			place := netip.AddrPortFrom(address.Unmap(), uint16(port))
			if probe, err := (&net.Dialer{}).DialContext(ctx, "udp", place.String()); err == nil {
				_ = probe.Close()
				usable = append(usable, place)
			}
		}
		if len(usable) == 0 {
			return nil, errors.New("no way to the VPN server")
		}
		servers = append(servers, usable[try%len(usable)])
	}
	return servers, nil
}

// guard closes a tunnel whose server has gone, or when the route is closed.
func (t *Tunnel) guard(opened *tunnel) {
	defer t.work.Done()
	lost := opened.watch(t.ctx, t.opts.Patience)
	t.mu.Lock()
	t.running = nil
	if lost {
		_ = t.fail(domain.RouteNoHandshake) // the next request gets it
	}
	t.mu.Unlock()
	t.plain.CloseIdleConnections()
	opened.close()
}

// Close implements ports.RouteRuntime. Nothing of the tunnel runs any more afterwards.
func (t *Tunnel) Close() error {
	t.mu.Lock()
	t.stop() // under the lock, so that nothing starts after the wait
	t.mu.Unlock()
	t.work.Wait()
	t.plain.CloseIdleConnections()
	return nil
}

// Dial implements ports.RouteRuntime.
func (t *Tunnel) Dial(ctx context.Context, address string) (net.Conn, error) {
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
		return nil, t.down(domain.RouteNoHandshake)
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
func (t *Tunnel) through(ctx context.Context, running *tunnel, address string) (net.Conn, error) {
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
		if !t.profile.has(six) {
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
func (t *Tunnel) family(ctx context.Context, running *tunnel, host string, port uint16, six bool) (net.Conn, error) {
	if end, ok := ctx.Deadline(); ok && !six && t.profile.has(true) {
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
	return running.dns.Lookup(ctx, host, six)
}

// first connects to the first address that answers, and gives each its share of the time.
func (t *Tunnel) first(ctx context.Context, running *tunnel, found []netip.Addr, port uint16) (net.Conn, error) {
	failure := errNoWay
	for i, address := range found {
		if !route.PublicAddress(address) {
			failure = errNotPublic
			continue
		}
		if !t.profile.reaches(address) {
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

func (t *Tunnel) worked() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.running != nil {
		t.state, t.problem, t.dead, t.wait = domain.RouteUp, "", nil, 0
	}
}

// fail leaves the route alone for a while. t.mu must be held.
func (t *Tunnel) fail(problem domain.RouteProblem) error {
	t.wait = min(max(2*t.wait, firstWait), longestWait)
	t.until = t.opts.Now().Add(t.wait + rand.N(t.wait/5+1)) // #nosec G404 -- jitter, not security
	t.state, t.problem = domain.RouteDown, problem
	return t.down(problem)
}

func (t *Tunnel) down(problem domain.RouteProblem) error {
	return &domain.RouteDownError{Troubles: []domain.RouteTrouble{{Route: t.opts.Name, Problem: problem}}}
}
