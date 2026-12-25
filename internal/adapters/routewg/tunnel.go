package routewg

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/tunneldns"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/tunnelroute"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/userstack"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// lookEvery is how often a starting tunnel looks for the answer of its server.
const lookEvery = 20 * time.Millisecond

// tunnel is a WireGuard device that runs, with its own network behind it.
type tunnel struct {
	stack  *userstack.Stack
	device *device.Device
	dns    *tunneldns.Resolver
	// unanswered is since when, in nanoseconds after born, packets left without anything
	// coming back, or 0.
	unanswered atomic.Int64
	born       time.Time
	patience   time.Duration
	profile    *profile
}

var _ tunnelroute.Link = (*tunnel)(nil)

// open starts a tunnel. It has no contact with a server yet.
func open(p *profile, servers []netip.AddrPort, probe, patience time.Duration) (*tunnel, error) {
	t := &tunnel{born: time.Now(), patience: patience, profile: p}
	var err error
	if t.stack, err = userstack.New(p.addresses, p.mtu, userstack.Options{OnSend: t.sent, Probe: probe}); err != nil {
		return nil, err
	}
	// The log of the library names keys and servers, and nothing in it helps an owner.
	silent := &device.Logger{Verbosef: device.DiscardLogf, Errorf: device.DiscardLogf}
	t.device = device.NewDevice(t.stack, &listener{Bind: conn.NewDefaultBind(), heard: t.heard}, silent)
	t.dns = &tunneldns.Resolver{Servers: p.dns, Dial: t.dialServer}
	if t.device.IpcSet(p.settings(servers)) != nil || t.device.Up() != nil {
		t.Close()
		return nil, errors.New("WireGuard did not take the settings")
	}
	return t, nil
}

// greet waits until every server has answered, which proves the keys of both sides.
func (t *tunnel) greet(ctx context.Context, p *profile) error {
	for _, one := range p.peers {
		var key device.NoisePublicKey
		if err := key.FromHex(string(one.public)); err != nil {
			return errors.New("invalid key")
		}
		if known := t.device.LookupPeer(key); known != nil {
			_ = known.SendHandshakeInitiation(false) // sent again by itself
		}
	}
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	for {
		if t.answered() == len(p.peers) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// answered returns how many servers have answered so far.
func (t *tunnel) answered() (servers int) {
	text, err := t.device.IpcGet()
	if err != nil {
		return 0
	}
	for line := range strings.SplitSeq(text, "\n") {
		if value, found := strings.CutPrefix(line, "last_handshake_time_sec="); found && value != "0" {
			servers++
		}
	}
	return servers
}

func (t *tunnel) sent() { t.unanswered.CompareAndSwap(0, int64(time.Since(t.born))) }

func (t *tunnel) heard() { t.unanswered.Store(0) }

// Watch implements tunnelroute.Link. The tunnel is lost when nothing came back for longer
// than patience although something was sent. WireGuard answers everything within ten
// seconds, if only with an empty packet, and tries new handshakes after fifteen. A
// connection that only waits sends the probes of TCP, so this side never stays without a
// question.
func (t *tunnel) Watch(ctx context.Context) domain.RouteProblem {
	tick := time.NewTicker(min(time.Second, t.patience/4))
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ""
		case <-tick.C:
		}
		if since := t.unanswered.Load(); since != 0 && time.Since(t.born)-time.Duration(since) > t.patience {
			return domain.RouteNoHandshake
		}
	}
}

// dialServer connects to a DNS server of the tunnel.
func (t *tunnel) dialServer(ctx context.Context, network string, address netip.AddrPort) (net.Conn, error) {
	if network == "udp" {
		return t.stack.DialUDP(address)
	}
	return t.stack.DialTCP(ctx, address)
}

// Dial implements tunnelroute.Link.
func (t *tunnel) Dial(ctx context.Context, address netip.AddrPort) (net.Conn, error) {
	opened, err := t.stack.DialTCP(ctx, address)
	if err != nil {
		return nil, err // not opened, which would be a nil in an interface
	}
	return opened, nil
}

// Lookup implements tunnelroute.Link.
func (t *tunnel) Lookup(ctx context.Context, host string, six bool) ([]netip.Addr, error) {
	return t.dns.Lookup(ctx, host, six)
}

// Has implements tunnelroute.Link.
func (t *tunnel) Has(six bool) bool { return t.profile.has(six) }

// Reaches implements tunnelroute.Link.
func (t *tunnel) Reaches(address netip.Addr) bool { return t.profile.reaches(address) }

// Close implements tunnelroute.Link.
func (t *tunnel) Close() { t.device.Close() } // closes the stack, too

// listener is the socket of WireGuard. It notes when a server is heard, exactly in the
// order in which packets come and go; the counters of the library do not tell that.
//
// The library opens a netlink socket for its own kind of socket, to learn when the network
// of the computer changes. The systemd unit of this program forbids netlink, and WireGuard
// would not start. It does not do so for this one, and finds a new way with the next
// handshake.
type listener struct {
	conn.Bind
	heard func()
}

// The types of packets that a server sends when the keys are right.
const (
	handshakeResponse = 2
	transportData     = 4
)

// Open implements conn.Bind.
func (l *listener) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	receivers, actual, err := l.Bind.Open(port)
	for i, receive := range receivers {
		receivers[i] = func(packets [][]byte, sizes []int, from []conn.Endpoint) (int, error) {
			n, err := receive(packets, sizes, from)
			for at := range n {
				if kind := packets[at][0]; sizes[at] > 0 && (kind == handshakeResponse || kind == transportData) {
					l.heard()
					break
				}
			}
			return n, err
		}
	}
	return receivers, actual, err
}
