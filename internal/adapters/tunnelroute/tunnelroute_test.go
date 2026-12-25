package tunnelroute

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/tunneldns"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// tunnelOf is a Link of a test.
type tunnelOf struct {
	names  map[string][2]string // IPv4 and IPv6
	six    bool
	dead   map[string]bool
	silent bool
	lost   chan domain.RouteProblem
	closed chan struct{}
	asked  []string
}

func newLink() *tunnelOf {
	return &tunnelOf{lost: make(chan domain.RouteProblem, 1), closed: make(chan struct{}), dead: map[string]bool{}, six: true, names: map[string][2]string{
		"both.test": {"11.0.0.1", "2a00::1"}, "six.test": {"", "2a00::2"}, "private.test": {"10.0.0.1", ""}, "narrow.test": {"11.0.0.99", ""},
	}}
}

func (l *tunnelOf) Dial(_ context.Context, address netip.AddrPort) (net.Conn, error) {
	l.asked = append(l.asked, address.String())
	if l.dead[address.Addr().String()] {
		return nil, errors.New("no answer")
	}
	near, _ := net.Pipe()
	return near, nil
}

func (l *tunnelOf) Lookup(_ context.Context, host string, six bool) ([]netip.Addr, error) {
	if l.silent {
		return nil, tunneldns.ErrSilent
	}
	at := 0
	if six {
		at = 1
	}
	if text := l.names[host][at]; text != "" {
		return []netip.Addr{netip.MustParseAddr(text)}, nil
	}
	return nil, tunneldns.ErrNoAddress
}

func (l *tunnelOf) Has(six bool) bool { return !six || l.six }

func (l *tunnelOf) Reaches(address netip.Addr) bool { return address.String() != "11.0.0.99" }

func (l *tunnelOf) Watch(ctx context.Context) domain.RouteProblem {
	select {
	case problem := <-l.lost:
		return problem
	case <-ctx.Done():
		return ""
	}
}

func (l *tunnelOf) Close() { close(l.closed) }

// opener gives out links and problems one after another.
type opener struct {
	links    []*tunnelOf
	problems []domain.RouteProblem
	failed   []int
	now      time.Time
}

func (o *opener) route(t *testing.T) *Route {
	t.Helper()
	o.now = time.Now()
	r := New(Options{Name: "home", Limit: time.Second, Now: func() time.Time { return o.now }, Open: func(_ context.Context, failed int) (Link, domain.RouteProblem) {
		o.failed = append(o.failed, failed)
		if len(o.problems) > 0 {
			problem := o.problems[0]
			o.problems = o.problems[1:]
			return nil, problem
		}
		link := o.links[0]
		o.links = o.links[1:]
		return link, ""
	}})
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func problemOf(err error) domain.RouteProblem {
	var down *domain.RouteDownError
	if errors.As(err, &down) {
		return down.Troubles[0].Problem
	}
	return ""
}

// TestPauses: a server is asked less and less often, and a mistake of the owner shows as
// one, though it is looked at again.
func TestPauses(t *testing.T) {
	t.Parallel()
	o := &opener{problems: []domain.RouteProblem{
		domain.RouteUnreachable, domain.RouteUnreachable, domain.RouteTunMissing, domain.RouteLoginRefused,
	}, links: []*tunnelOf{newLink()}}
	r := o.route(t)
	for i, tt := range []struct {
		problem   domain.RouteProblem
		state     domain.RouteState
		too, long time.Duration
	}{
		{domain.RouteUnreachable, domain.RouteDown, 4 * time.Second, 7 * time.Second},
		{domain.RouteUnreachable, domain.RouteDown, 9 * time.Second, 13 * time.Second},
		{domain.RouteTunMissing, domain.RouteBroken, 19 * time.Second, 25 * time.Second},
		{domain.RouteLoginRefused, domain.RouteDown, 59 * time.Minute, 73 * time.Minute},
	} {
		began := o.now
		for _, after := range []time.Duration{0, tt.too} {
			o.now = began.Add(after)
			if err := r.Ready(t.Context()); problemOf(err) != tt.problem {
				t.Fatalf("%d after %s: %v", i, after, err)
			}
		}
		if state, _ := r.State(); state != tt.state || len(o.failed) != i+1 {
			t.Errorf("%d: %s after %v", i, state, o.failed)
		}
		o.now = began.Add(tt.long)
	}
	if err := r.Ready(t.Context()); err != nil || o.failed[4] != 4 {
		t.Errorf("at last: %v, %v", err, o.failed)
	}
}

func TestTheWayToASite(t *testing.T) {
	t.Parallel()
	link := newLink()
	r := (&opener{links: []*tunnelOf{link}}).route(t)
	for _, target := range []string{"both.test:80", "six.test:80", "12.0.0.1:80", "[2a00::9]:80"} {
		conn, err := r.Dial(t.Context(), target)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		_ = conn.Close()
	}
	for _, target := range []string{"private.test:80", "narrow.test:80", "none.test:80", "10.0.0.1:80", "x", "both.test:http"} {
		if _, err := r.Dial(t.Context(), target); err == nil || errors.Is(err, domain.ErrRouteDown) {
			t.Errorf("%s: %v", target, err)
		}
	}
	link.dead["11.0.0.1"] = true
	if conn, err := r.Dial(t.Context(), "both.test:80"); err != nil {
		t.Errorf("by IPv6 instead: %v", err)
	} else {
		_ = conn.Close()
	}
	want := []string{"11.0.0.1:80", "[2a00::2]:80", "12.0.0.1:80", "[2a00::9]:80", "11.0.0.1:80", "[2a00::1]:80"}
	for i, one := range want {
		if i >= len(link.asked) || link.asked[i] != one {
			t.Fatalf("asked %v, want %v", link.asked, want)
		}
	}
}

// TestDeadSites: one site that does not answer is to blame itself, three in a row are the
// fault of the VPN, also when they are asked one after another.
func TestDeadSites(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]domain.RouteProblem{"dead": domain.RouteCarriesNothing, "silent": domain.RouteDNSSilent} {
		link := newLink()
		link.six, link.silent = false, name == "silent"
		link.dead["11.0.0.1"], link.dead["12.0.0.1"], link.dead["12.0.0.2"], link.dead["12.0.0.3"] = true, true, true, true
		o := &opener{links: []*tunnelOf{link}}
		r := o.route(t)
		targets := []string{"12.0.0.1:80", "12.0.0.1:80", "12.0.0.2:80", "12.0.0.3:80"}
		if name == "silent" {
			targets = []string{"a.test:80", "a.test:80", "b.test:80", "c.test:80"}
		}
		for i, target := range targets {
			_, err := r.Dial(t.Context(), target)
			if last := i == len(targets)-1; err == nil || errors.Is(err, domain.ErrRouteDown) != last {
				t.Errorf("%s, %d: %v", name, i, err)
			}
		}
		if state, why := r.State(); state != domain.RouteDown || why != want {
			t.Errorf("%s: %s, %s", name, state, why)
		}
		o.now = o.now.Add(time.Minute)
		if err := r.Ready(t.Context()); err != nil {
			t.Errorf("%s, another chance: %v", name, err)
		}
	}
}

func TestALostTunnel(t *testing.T) {
	t.Parallel()
	first, second := newLink(), newLink()
	o := &opener{links: []*tunnelOf{first, second}}
	r := o.route(t)
	conn, err := r.Dial(t.Context(), "both.test:80")
	if err != nil {
		t.Fatal(err)
	}
	first.lost <- domain.RouteVPNStopped
	<-first.closed
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Error("the connection lives without its tunnel")
	}
	if _, err := r.Dial(t.Context(), "both.test:80"); problemOf(err) != domain.RouteVPNStopped {
		t.Errorf("the next one: %v", err)
	}
	o.now = o.now.Add(time.Minute)
	if err := r.Ready(t.Context()); err != nil {
		t.Errorf("a new tunnel: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Error(err)
	}
	<-second.closed
	if err := r.Ready(t.Context()); !errors.Is(err, domain.ErrRouteDown) {
		t.Errorf("a closed route: %v", err)
	}
}
