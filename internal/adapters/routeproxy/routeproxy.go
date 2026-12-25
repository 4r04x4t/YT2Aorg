// Package routeproxy is a route through one proxy of the owner: http, https, socks5 or
// socks5h (ADR-0023). The proxy always gets the name of a site and never an address
// that this computer has looked up, so socks5 means the same as socks5h here.
package routeproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	dialTimeout = 15 * time.Second
	// freshFor is how long a connection proves that the proxy answers.
	freshFor = time.Minute
	// A proxy that is down is tried again after firstWait, then twice as long, up to
	// longestWait.
	firstWait   = 5 * time.Second
	longestWait = 5 * time.Minute
	// deadTargets is how many different sites in a row must fail before the proxy is
	// to blame and not the site.
	deadTargets = 3
	// maxReply bounds the headers with which a proxy answers.
	maxReply = 64 << 10
)

// Options describe a proxy.
type Options struct {
	// Name is the name of the route.
	Name string
	// Address is scheme://host:port, without a login.
	Address *url.URL
	// User and Password are the login, or empty.
	User, Password string
	// Now, and TLS for tests with a certificate authority of their own.
	Now func() time.Time
	TLS *tls.Config
}

// Proxy implements ports.RouteRuntime.
type Proxy struct {
	opts   Options
	host   string // with the port
	dialer net.Dialer
	plain  *http.Transport

	mu      sync.Mutex
	state   domain.RouteState
	problem domain.RouteProblem
	checked time.Time // when it answered last
	until   time.Time // when it is tried again
	wait    time.Duration
	dead    map[string]bool // sites that failed since the last success
}

var _ ports.RouteRuntime = (*Proxy)(nil)

// New returns the route through a proxy. It connects to nothing yet.
func New(opts Options) (*Proxy, error) {
	if opts.Address == nil || opts.Address.Hostname() == "" || opts.Address.User != nil {
		return nil, errors.New("the address of a proxy needs a host and no login")
	}
	port, known := map[string]string{"http": "80", "https": "443", "socks5": "1080", "socks5h": "1080"}[opts.Address.Scheme]
	if !known {
		return nil, errors.New("a proxy must be http, https, socks5 or socks5h")
	}
	if given := opts.Address.Port(); given != "" {
		port = given
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	p := &Proxy{
		opts: opts, host: net.JoinHostPort(opts.Address.Hostname(), port), state: domain.RouteUnused,
		dialer: net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second},
	}
	p.plain = &http.Transport{IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: 2 * time.Minute, DisableCompression: true}
	if p.socks() {
		p.plain.DialContext = func(ctx context.Context, _, address string) (net.Conn, error) { return p.Dial(ctx, address) }
	} else {
		// Many http proxies allow CONNECT to port 443 only, so a request without TLS goes
		// to them as a whole.
		p.plain.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: p.host, User: p.login()})
		p.plain.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) { return p.reach(ctx) }
	}
	return p, nil
}

// Via returns the host and port of the proxy.
func (p *Proxy) Via() string { return p.host }

func (p *Proxy) socks() bool { return strings.HasPrefix(p.opts.Address.Scheme, "socks5") }

func (p *Proxy) login() *url.Userinfo {
	if p.opts.User == "" && p.opts.Password == "" {
		return nil
	}
	return url.UserPassword(p.opts.User, p.opts.Password)
}

// Ready implements ports.RouteRuntime. It connects to the proxy when the last answer is
// too old to count, and leaves one that is down alone for a while.
func (p *Proxy) Ready(ctx context.Context) error {
	p.mu.Lock()
	now := p.opts.Now()
	switch {
	case p.state == domain.RouteDown && now.Before(p.until):
		defer p.mu.Unlock()
		return p.down(p.problem)
	case p.state == domain.RouteUp && now.Sub(p.checked) < freshFor:
		p.mu.Unlock()
		return nil
	}
	p.mu.Unlock()
	conn, err := p.reach(ctx)
	if err != nil {
		return err
	}
	_ = conn.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state, p.problem, p.dead = domain.RouteUp, "", nil
	return nil
}

// State implements ports.RouteRuntime.
func (p *Proxy) State() (domain.RouteState, domain.RouteProblem) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state, p.problem
}

// Close implements ports.RouteRuntime.
func (p *Proxy) Close() error {
	p.plain.CloseIdleConnections()
	return nil
}

// Plain implements ports.RouteRuntime.
func (p *Proxy) Plain() http.RoundTripper { return plain{p} }

type plain struct{ proxy *Proxy }

// RoundTrip implements http.RoundTripper. An answer of the proxy that it wants a login
// is no answer of the site.
func (r plain) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := r.proxy.plain.RoundTrip(request)
	switch {
	case err == nil && response.StatusCode == http.StatusProxyAuthRequired:
		_ = response.Body.Close()
		return nil, r.proxy.failed(domain.RouteLoginRefused)
	case err == nil:
		r.proxy.worked()
	}
	return response, err
}

// Dial implements ports.RouteRuntime.
func (p *Proxy) Dial(ctx context.Context, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*dialTimeout)
	defer cancel()
	conn, err := p.through(ctx, address)
	if err == nil {
		p.worked()
		return conn, nil
	}
	if errors.Is(err, domain.ErrRouteDown) || errors.Is(err, context.Canceled) {
		return nil, err
	}
	if strings.Contains(err.Error(), "authentication") {
		return nil, p.failed(domain.RouteLoginRefused)
	}
	if p.targetFailed(address) {
		return nil, p.failed(domain.RouteCarriesNothing)
	}
	return nil, fmt.Errorf("the proxy did not reach the site: %w", err)
}

// through asks the proxy for a connection to address.
func (p *Proxy) through(ctx context.Context, address string) (net.Conn, error) {
	if !p.socks() {
		return p.connect(ctx, address)
	}
	var login *proxy.Auth
	if p.login() != nil {
		login = &proxy.Auth{User: p.opts.User, Password: p.opts.Password}
	}
	dialer, err := proxy.SOCKS5("tcp", p.host, login, reacher{p})
	if err != nil {
		return nil, err
	}
	return dialer.(proxy.ContextDialer).DialContext(ctx, "tcp", address)
}

// reacher lets the SOCKS client connect to the proxy as everything else does.
type reacher struct{ proxy *Proxy }

func (r reacher) Dial(string, string) (net.Conn, error) { return r.proxy.reach(context.Background()) }

func (r reacher) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	return r.proxy.reach(ctx)
}

// reach connects to the proxy itself. A proxy that does not answer is down at once.
func (p *Proxy) reach(ctx context.Context) (net.Conn, error) {
	conn, err := p.dialer.DialContext(ctx, "tcp", p.host)
	if err != nil {
		return nil, p.unreached(ctx, domain.RouteUnreachable)
	}
	if p.opts.Address.Scheme == "https" {
		settings := p.opts.TLS.Clone()
		if settings == nil {
			settings = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		settings.ServerName, settings.NextProtos = p.opts.Address.Hostname(), []string{"http/1.1"}
		secure := tls.Client(conn, settings)
		ctx, cancel := context.WithTimeout(ctx, dialTimeout)
		defer cancel()
		if err := secure.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			if errors.As(err, new(*tls.CertificateVerificationError)) || errors.As(err, new(x509.HostnameError)) {
				return nil, p.failed(domain.RouteCertificate)
			}
			return nil, p.unreached(ctx, domain.RouteUnreachable)
		}
		conn = secure
	}
	p.mu.Lock()
	p.checked = p.opts.Now()
	p.mu.Unlock()
	return conn, nil
}

// unreached blames the proxy, unless the caller has just stopped.
func (p *Proxy) unreached(ctx context.Context, problem domain.RouteProblem) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	return p.failed(problem)
}

// connect asks an http proxy for a tunnel.
func (p *Proxy) connect(ctx context.Context, address string) (net.Conn, error) {
	conn, err := p.reach(ctx)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	reader := bufio.NewReader(io.LimitReader(conn, maxReply))
	err = p.askTunnel(conn, reader, address)
	if !stop() && err == nil {
		err = context.Cause(ctx)
	}
	if err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, err
	}
	early, _ := reader.Peek(reader.Buffered())
	return &tunnel{Conn: conn, early: early}, nil
}

func (p *Proxy) askTunnel(conn net.Conn, reader *bufio.Reader, address string) error {
	request := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: address}, Host: address, Header: http.Header{}}
	if p.login() != nil {
		login := base64.StdEncoding.EncodeToString([]byte(p.opts.User + ":" + p.opts.Password))
		request.Header.Set("Proxy-Authorization", "Basic "+login)
	}
	if err := request.Write(conn); err != nil {
		return errors.New("the proxy ended the connection")
	}
	response, err := http.ReadResponse(reader, request) //nolint:bodyclose // the tunnel follows, there is no body
	switch {
	case err != nil:
		return errors.New("the proxy did not answer as an http proxy does")
	case response.StatusCode == http.StatusProxyAuthRequired:
		return p.failed(domain.RouteLoginRefused)
	case response.StatusCode/100 != 2:
		return fmt.Errorf("status %d", response.StatusCode)
	}
	return nil
}

// tunnel is a connection of which the first bytes were read already.
type tunnel struct {
	net.Conn
	early []byte
}

// Read implements net.Conn.
func (t *tunnel) Read(b []byte) (int, error) {
	if len(t.early) > 0 {
		n := copy(b, t.early)
		t.early = t.early[n:]
		return n, nil
	}
	return t.Conn.Read(b)
}

// CloseWrite tells the other side that nothing more comes.
func (t *tunnel) CloseWrite() error {
	if half, ok := t.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return t.Close()
}

func (p *Proxy) worked() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state, p.problem, p.dead, p.wait, p.checked = domain.RouteUp, "", nil, 0, p.opts.Now()
}

// targetFailed notes a site that the proxy did not reach, and reports whether so many
// did not in a row that the proxy is to blame.
func (p *Proxy) targetFailed(address string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dead == nil {
		p.dead = map[string]bool{}
	}
	p.dead[address] = true
	return len(p.dead) >= deadTargets
}

// failed leaves the proxy alone for a while.
func (p *Proxy) failed(problem domain.RouteProblem) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.opts.Now()
	if p.state != domain.RouteDown || !now.Before(p.until) { // several connections may fail at once
		p.wait = min(max(2*p.wait, firstWait), longestWait)
		p.until = now.Add(p.wait + rand.N(p.wait/5+1)) // #nosec G404 -- jitter, not security
	}
	p.state, p.problem = domain.RouteDown, problem
	return p.down(problem)
}

func (p *Proxy) down(problem domain.RouteProblem) error {
	return &domain.RouteDownError{Troubles: []domain.RouteTrouble{{Route: p.opts.Name, Problem: problem}}}
}
