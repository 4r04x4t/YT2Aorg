// Package routewg is a route through a WireGuard server (ADR-0023). WireGuard and the
// network behind it run inside the program: it needs no rights and changes neither the
// routes nor the DNS nor the firewall of the computer. It reads a normal wg-quick file
// and never runs the commands in it.
package routewg

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/tunnelroute"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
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
	probe = 30 * time.Second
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
	*tunnelroute.Route
	opts    Options
	profile *profile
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
	t := &Tunnel{opts: opts, profile: parsed}
	t.Route = tunnelroute.New(tunnelroute.Options{Name: opts.Name, Open: t.open, Limit: opts.Greet, Now: opts.Now})
	return t, nil
}

// Via returns the host and port of the first VPN server.
func (t *Tunnel) Via() string {
	return net.JoinHostPort(t.profile.peers[0].host, t.profile.peers[0].port)
}

// Ignored returns the names of the settings in the file that have no effect, such as
// PostUp.
func (t *Tunnel) Ignored() []string { return t.profile.ignored }

func (t *Tunnel) open(ctx context.Context, failed int) (tunnelroute.Link, domain.RouteProblem) {
	servers, err := t.servers(ctx, failed)
	if err != nil {
		return nil, domain.RouteUnreachable
	}
	opened, err := open(t.profile, servers, t.opts.Probe, t.opts.Patience)
	if err != nil {
		return nil, domain.RouteUnreachable
	}
	if err := opened.greet(ctx, t.profile); err != nil {
		opened.Close()
		return nil, domain.RouteNoHandshake
	}
	return opened, ""
}

// servers finds the addresses of the VPN servers. The computer tells which ones it has a
// way to; no packet is sent for that. A server with several gets its turns one after
// another.
func (t *Tunnel) servers(ctx context.Context, try int) ([]netip.AddrPort, error) {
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
