// Package routeshare lets the programs of one user use a VPN tunnel together (ADR-0023).
// `yt2aorg jobs add` runs beside the server, and two tunnels with the same key push each
// other off the VPN server: the downloads of the first would break off.
//
// The first program takes a lock and owns the tunnel. The others reach it through the
// loopback proxy of the owner, whose address and password stand in a file that only the
// user can read. Each program still asks its own gate, by the same rules, before it uses
// a route. When the owner has ended, whoever needs the tunnel next takes the lock.
package routeshare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/filelock"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeproxy"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// howAreYou is the address at which the owner tells how the tunnel does. No site can
	// have this name.
	howAreYou = "state.route.invalid:1"
	works     = "works"
	// settle is how long a new owner has to write its note, or an old one to go.
	settle = 5 * time.Second
	again  = 50 * time.Millisecond
	// maxNote bounds what is read from another program.
	maxNote = 512
)

// Options describe a shared route.
type Options struct {
	// Name is the name of the route.
	Name string
	// Folder is where the programs find each other. Only the user may enter it; it is
	// made when it is missing.
	Folder string
	// Route is the tunnel. It must not connect before Ready.
	Route ports.RouteRuntime
	// Front opens the loopback proxy for the others.
	Front ports.RouteFront
}

// Route implements ports.RouteRuntime.
type Route struct {
	opts  Options
	plain *http.Transport

	mu     sync.Mutex
	closed bool
	// lock and leave are set while this program owns the tunnel.
	lock  *os.File
	leave func()
	// guest reaches the tunnel of another program.
	guest   *routeproxy.Proxy
	state   domain.RouteState // as the owner told last
	problem domain.RouteProblem
}

var _ ports.RouteRuntime = (*Route)(nil)

// New returns a route that shares its tunnel.
func New(opts Options) *Route {
	r := &Route{opts: opts, state: domain.RouteUnused}
	r.plain = &http.Transport{
		IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: 2 * time.Minute, DisableCompression: true,
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) { return r.Dial(ctx, address) },
	}
	return r
}

// Ready implements ports.RouteRuntime.
func (r *Route) Ready(ctx context.Context) error {
	_, err := r.ready(ctx)
	return err
}

// ready returns the way to the tunnel: the tunnel itself, or the proxy of its owner.
func (r *Route) ready(ctx context.Context) (ports.RouteRuntime, error) {
	end := time.Now().Add(settle)
	for {
		guest, err := r.find()
		if err == nil && guest == nil {
			return r.opts.Route, r.opts.Route.Ready(ctx)
		}
		if err == nil {
			var problem domain.RouteProblem
			if problem, err = ask(ctx, guest); err == nil {
				return guest, r.told(problem)
			}
			r.forget(guest)
		}
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(err, net.ErrClosed), time.Now().After(end):
			return nil, r.told(domain.RouteNotShared)
		}
		time.Sleep(again)
	}
}

// find takes the lock, or finds its owner. guest is nil for the owner itself.
func (r *Route) find() (guest *routeproxy.Proxy, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.closed:
		return nil, net.ErrClosed
	case r.lock != nil:
		return nil, nil
	case r.guest != nil:
		return r.guest, nil
	}
	if err := os.MkdirAll(r.opts.Folder, 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(r.path("lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	taken, err := filelock.TryLock(lock)
	if taken || errors.Is(err, filelock.ErrUnsupported) {
		if err := r.own(lock); err != nil {
			_ = lock.Close()
			return nil, err
		}
		return nil, nil
	}
	_ = lock.Close()
	if err != nil {
		return nil, err
	}
	r.guest, err = r.visit()
	return r.guest, err
}

// Offer makes this program the owner of the tunnel, without opening it, when there is no
// owner yet. The server does so at its start: a command beside it may lack the rights that
// the tunnel needs, and could not know that the server has them.
func (r *Route) Offer() error {
	_, err := r.find()
	return err
}

func (r *Route) path(kind string) string { return filepath.Join(r.opts.Folder, r.opts.Name+"."+kind) }

// own opens the proxy for the others and tells them where it is.
func (r *Route) own(lock *os.File) error {
	address, leave, err := r.opts.Front.Open(ports.RouteVisit{Dial: r.serve})
	if err != nil {
		return err
	}
	// The mode of a file that exists would stay as it is.
	if err = os.Remove(r.path("proxy")); err == nil || errors.Is(err, os.ErrNotExist) {
		err = os.WriteFile(r.path("proxy"), []byte(address+"\n"), 0o600)
	}
	if err != nil {
		leave()
		return fmt.Errorf("share the route: %w", err)
	}
	r.lock, r.leave = lock, leave
	return nil
}

// serve connects another program through the tunnel, or tells it how the tunnel does.
func (r *Route) serve(ctx context.Context, address string) (net.Conn, error) {
	if address != howAreYou {
		return r.opts.Route.Dial(ctx, address)
	}
	text := works
	if err := r.opts.Route.Ready(ctx); err != nil {
		text = string(problemOf(err))
	}
	near, far := net.Pipe()
	go func() {
		_, _ = io.WriteString(far, text)
		_ = far.Close()
	}()
	return near, nil
}

func problemOf(err error) domain.RouteProblem {
	var down *domain.RouteDownError
	if errors.As(err, &down) && len(down.Troubles) > 0 {
		return down.Troubles[0].Problem
	}
	return domain.RouteUnreachable
}

// visit reads where the proxy of the owner is.
func (r *Route) visit() (*routeproxy.Proxy, error) {
	file, err := os.Open(r.path("proxy"))
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	text, err := io.ReadAll(io.LimitReader(file, maxNote))
	if err != nil {
		return nil, err
	}
	address, err := url.Parse(strings.TrimSpace(string(text)))
	if err != nil || address.Scheme != "http" || address.Hostname() != "127.0.0.1" || address.User == nil {
		return nil, errors.New("the note of the other program is not complete") // err would show the password
	}
	password, _ := address.User.Password()
	return routeproxy.New(routeproxy.Options{
		Name: r.opts.Name, User: address.User.Username(), Password: password, Address: &url.URL{Scheme: "http", Host: address.Host},
	})
}

// ask asks the owner how the tunnel does; "" means that it works. An error means that
// there is no owner at this address any more.
func ask(ctx context.Context, guest *routeproxy.Proxy) (domain.RouteProblem, error) {
	conn, err := guest.Dial(ctx, howAreYou)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	text, err := io.ReadAll(io.LimitReader(conn, maxNote))
	if err != nil {
		return "", err
	}
	if string(text) == works {
		return "", nil
	}
	if problem := domain.RouteProblem(text); slices.Contains(domain.RouteProblems(), problem) {
		return problem, nil
	}
	return "", errors.New("the other program gave no answer")
}

// told keeps what the owner said, and returns it as an error when nothing works.
func (r *Route) told(problem domain.RouteProblem) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state, r.problem = domain.RouteUp, problem; problem == "" {
		return nil
	}
	r.state = domain.RouteDown
	return &domain.RouteDownError{Troubles: []domain.RouteTrouble{{Route: r.opts.Name, Problem: problem}}}
}

func (r *Route) forget(guest *routeproxy.Proxy) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.guest == guest {
		r.guest = nil
	}
}

// Dial implements ports.RouteRuntime.
func (r *Route) Dial(ctx context.Context, address string) (net.Conn, error) {
	way, err := r.ready(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := way.Dial(ctx, address)
	guest, visiting := way.(*routeproxy.Proxy)
	if err == nil || !visiting || ctx.Err() != nil {
		return conn, err
	}
	// The proxy says only that it did not work. Its owner knows whether that is the fault
	// of the tunnel or of the site.
	problem, asked := ask(ctx, guest)
	switch {
	case asked != nil:
		r.forget(guest)
		return nil, r.told(domain.RouteNotShared)
	case problem != "":
		return nil, r.told(problem)
	}
	return nil, errors.New("the VPN did not reach the site")
}

// Plain implements ports.RouteRuntime.
func (r *Route) Plain() http.RoundTripper { return r.plain }

// State implements ports.RouteRuntime.
func (r *Route) State() (domain.RouteState, domain.RouteProblem) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lock != nil {
		return r.opts.Route.State()
	}
	return r.state, r.problem
}

// Close implements ports.RouteRuntime. The next program that needs the tunnel opens it
// again.
func (r *Route) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed, r.guest = true, nil
	r.plain.CloseIdleConnections()
	if r.lock == nil {
		return r.opts.Route.Close()
	}
	_ = os.Remove(r.path("proxy"))
	r.leave()
	err := r.opts.Route.Close()
	err = errors.Join(err, r.lock.Close()) // this gives the lock back
	r.lock = nil
	return err
}
