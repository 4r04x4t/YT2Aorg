// Package routeovpn is a route through an OpenVPN server (ADR-0023). It runs the openvpn
// program of the computer as a child, which only gets a file that this package has written
// from the parts of the profile it understood. openvpn sets no address, route or DNS and
// runs no other program; connections enter the tunnel because their sockets are bound to
// its device.
package routeovpn

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/tunneldns"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/tunnelroute"
	"github.com/4r04x4t/YT2Aorg/internal/childenv"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// deviceLimit is the size of packets, one below the smallest that IPv6 works with, so
	// the kernel keeps IPv6 off the device. Otherwise the VPN server could give the whole
	// computer an IPv6 default route with one router advertisement.
	deviceLimit = 1279
	leastMTU    = 576
	// mostRemotes is how many servers openvpn takes.
	mostRemotes = 64
	// devicePrefix begins the names of the devices. The digit in it matters: without one
	// openvpn would add a number of its own.
	devicePrefix = "yt2aorg-"
	// startFor is how long the servers have for a tunnel, about four of them. Another
	// program that shares the route waits for 30 seconds.
	startFor = 25 * time.Second
	// stopFor is how long openvpn has to say goodbye to the server.
	stopFor = 5 * time.Second
	// lookEvery is how often the device of an open tunnel is looked at.
	lookEvery = 2 * time.Second
	// connectionWait is how long a connection of an openvpn that has ended may need.
	connectionWait = 200 * time.Millisecond
	// maxSocketPath is what fits into the address of a unix socket everywhere.
	maxSocketPath = 100
)

// Options describe a route.
type Options struct {
	// Name is the name of the route.
	Name string
	// File is the text of the OpenVPN profile.
	File string
	// Read reads a file that the profile names; secret says that it holds a key or a
	// password.
	Read func(name string, secret bool) ([]byte, domain.RouteProblem)
	// User and Password, when set, replace those of the profile.
	User, Password string
	// DNS, when set, replaces the DNS servers of the profile and of the VPN server.
	DNS []netip.Addr

	// The rest is for tests.
	now             func() time.Time
	start, stop     time.Duration
	program         string
	programSettings []string
	system          system
}

// system is what the package needs of the operating system.
type system interface {
	// missing says what the computer lacks for a tunnel, or "".
	missing() domain.RouteProblem
	// prepare gives openvpn, and only it, the right to make a device.
	prepare(cmd *exec.Cmd)
	// taken reports whether an address of the VPN would cut off others.
	taken(address netip.Addr) bool
	raise(device string, address netip.Addr, mtu int) error
	exists(device string) bool
	dial(ctx context.Context, device, network string, address netip.AddrPort) (net.Conn, error)
}

// VPN implements ports.RouteRuntime.
type VPN struct {
	*tunnelroute.Route
	opts    Options
	profile *profile
	first   int // the server that comes first at the next start
}

var _ ports.RouteRuntime = (*VPN)(nil)

// New reads the profile of a route. It starts nothing yet. The error is a *Refusal.
func New(opts Options) (*VPN, error) {
	parsed, err := parse(opts.File, opts.Read)
	if err != nil {
		return nil, err
	}
	opts.File = ""
	if opts.User != "" {
		parsed.login, parsed.user, parsed.pass = true, opts.User, opts.Password
	}
	if parsed.login && parsed.user == "" {
		return nil, &Refusal{Problem: domain.RouteLoginMissing}
	}
	if len(opts.DNS) > 0 {
		parsed.dns = opts.DNS
	}
	if opts.start == 0 {
		opts.start = startFor
	}
	if opts.stop == 0 {
		opts.stop = stopFor
	}
	if opts.system == nil {
		opts.system = thisSystem{}
	}
	v := &VPN{opts: opts, profile: parsed}
	v.Route = tunnelroute.New(tunnelroute.Options{Name: opts.Name, Open: v.open, Limit: opts.start, Now: opts.now})
	return v, nil
}

// Via returns the host, and the port when the profile names it there, of the first server.
func (v *VPN) Via() string { return v.profile.via }

// Ignored returns the names of the settings in the profile that have no effect, such as
// redirect-gateway.
func (v *VPN) Ignored() []string { return v.profile.ignored }

// open starts openvpn and waits for the tunnel. tunnelroute calls it once at a time.
func (v *VPN) open(ctx context.Context, _ int) (tunnelroute.Link, domain.RouteProblem) {
	if problem := v.opts.system.missing(); problem != "" {
		return nil, problem
	}
	program, version, problem := v.find(ctx)
	if problem != "" {
		return nil, problem
	}
	var random [3]byte
	_, _ = rand.Read(random[:]) // it never fails, see its documentation
	device := devicePrefix + hex.EncodeToString(random[:])
	child, problem := v.launch(ctx, program, version, device)
	if problem != "" {
		return nil, problem
	}
	address, problem := child.connected(ctx)
	v.first += max(child.talk.attempts()-1, 0) // the next start begins with the server after those
	if problem == "" {
		problem = v.furnish(device, address)
	}
	l := &link{child: child, system: v.opts.system, device: device, address: address}
	if problem == "" {
		l.dns, problem = l.resolver(v.profile.dns)
	}
	if problem != "" {
		l.Close()
		if problem == domain.RouteUnreachable {
			v.first++
		}
		return nil, problem
	}
	return l, ""
}

// furnish gives the device its address, after a look at what the server chose. The kernel
// takes packets to an address of its own for itself, whoever they are meant for: a bad
// server could so cut off a site on the Internet, or a computer of the owner's network.
func (v *VPN) furnish(device string, address netip.Addr) domain.RouteProblem {
	shared := netip.MustParsePrefix("100.64.0.0/10")
	if !address.Is4() || !address.IsPrivate() && !shared.Contains(address) || v.opts.system.taken(address) {
		return domain.RouteVPNAddress
	}
	if err := v.opts.system.raise(device, address, v.profile.mtu); err != nil {
		return domain.RouteDeviceFailed
	}
	return ""
}

// places are where distributions keep openvpn, besides PATH, which often lacks them for
// users who are not root.
var places = []string{"/usr/sbin/openvpn", "/usr/local/sbin/openvpn", "/sbin/openvpn"}

// find returns the openvpn program with its version.
func (v *VPN) find(ctx context.Context) (path string, version [2]int, problem domain.RouteProblem) {
	path = v.opts.program
	if path == "" {
		var err error
		if path, err = exec.LookPath("openvpn"); err != nil {
			for _, place := range places {
				if info, err := os.Stat(place); err == nil && info.Mode().IsRegular() {
					path = place
				}
			}
		}
	}
	if path == "" {
		return "", version, domain.RouteOpenVPNMissing
	}
	cmd := exec.CommandContext(ctx, path, append(v.opts.programSettings, "--version")...) // #nosec G204 -- the installed openvpn
	cmd.Env = childenv.Environment(nil)
	text, _ := cmd.Output() // old versions end with 1 after this
	version, ok := readVersion(string(text))
	if !ok {
		return "", version, domain.RouteOpenVPNMissing
	}
	if version[0] < 2 || version[0] == 2 && version[1] < 5 {
		return "", version, domain.RouteOpenVPNOld
	}
	return path, version, ""
}

var versionText = regexp.MustCompile(`^OpenVPN ([0-9]{1,3})\.([0-9]{1,3})`)

func readVersion(text string) (version [2]int, ok bool) {
	found := versionText.FindStringSubmatch(text)
	if found == nil {
		return version, false
	}
	for i := range version {
		version[i], _ = strconv.Atoi(found[i+1]) // up to three digits
	}
	return version, true
}

// arguments are what openvpn gets on its command line, where every user of the computer
// can read it: no secret, and no text of the profile. They come after the file, so they
// win over it.
func arguments(version [2]int, device, socket string) []string {
	list := []string{
		"--config", "/dev/stdin",
		"--dev", device, "--dev-type", "tun",
		// openvpn runs no other program, and leaves addresses, routes and DNS alone.
		"--script-security", "0", "--ifconfig-noexec", "--route-noexec", "--route-nopull",
		"--allow-compression", "no",
		"--auth-nocache", "--auth-retry", "none",
		"--connect-timeout", "5", "--connect-retry", "1", "5", "--resolv-retry", "5",
		"--verb", "3", // at this level it tells what the server pushed
		"--management", socket, "unix", "--management-client", "--management-hold", "--management-query-passwords",
	}
	newer := func(minor int) bool { return version[0] > 2 || version[1] >= minor }
	if newer(6) {
		list = append(list, "--disable-dco") // it would take the device out of the reach of the options above
	}
	if newer(7) {
		list = append(list, "--dns-updown", "disable") // a script that changes the DNS of the computer
	}
	return list
}

// launch starts openvpn and lets it connect to the management socket. Files are gone from
// the disk as soon as it has, and openvpn ends by itself when this program does.
func (v *VPN) launch(ctx context.Context, program string, version [2]int, device string) (*child, domain.RouteProblem) {
	folder, listener, err := listen()
	if err != nil {
		return nil, domain.RouteVPNStopped
	}
	defer func() {
		_ = listener.Close()
		_ = os.RemoveAll(folder)
	}()
	socket := listener.Addr().String()
	cmd := exec.Command(program, append(v.opts.programSettings, arguments(version, device, socket)...)...) //nolint:gosec,noctx // the installed openvpn; it outlives ctx and is ended by Close
	cmd.Env = childenv.Environment(nil)
	cmd.Dir = folder
	cmd.Stdin = strings.NewReader(v.profile.settings(v.first))
	v.opts.system.prepare(cmd)
	if err := cmd.Start(); err != nil {
		return nil, domain.RouteVPNStopped
	}
	c := &child{cmd: cmd, ended: make(chan struct{}), patience: v.opts.stop}
	go func() {
		_ = cmd.Wait()
		close(c.ended)
	}()
	accepted := make(chan net.Conn, 1)
	go func() {
		defer close(accepted)
		if conn, err := listener.Accept(); err == nil {
			accepted <- conn
		}
	}()
	select {
	case <-ctx.Done():
		c.stop()
		return nil, domain.RouteVPNStopped
	case <-c.ended:
		// It reads the whole file before it connects. If it has, the connection waits here.
		_ = listener.SetDeadline(time.Now().Add(connectionWait))
	case conn, ok := <-accepted:
		return c.begin(conn, ok, v.profile)
	}
	conn, ok := <-accepted
	return c.begin(conn, ok, v.profile)
}

// begin starts the conversation. Without a connection openvpn did not take the file.
func (c *child) begin(conn net.Conn, connected bool, p *profile) (*child, domain.RouteProblem) {
	if !connected {
		c.stop()
		return nil, domain.RouteProfileRefused
	}
	c.talk = converse(conn, p.user, p.pass)
	return c, ""
}

// listen opens a socket that only the user can reach.
func listen() (folder string, listener *net.UnixListener, err error) {
	for _, parent := range []string{"", "/tmp"} { // TMPDIR may be too long for a socket
		if folder, err = os.MkdirTemp(parent, "yt2aorg-vpn-"); err != nil {
			continue
		}
		path := filepath.Join(folder, "m")
		if err = errors.New("the path is too long"); len(path) <= maxSocketPath {
			if listener, err = net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"}); err == nil {
				return folder, listener, nil
			}
		}
		_ = os.RemoveAll(folder)
	}
	return "", nil, err
}

// child is a running openvpn.
type child struct {
	cmd      *exec.Cmd
	ended    chan struct{}
	talk     *talk
	patience time.Duration
}

// connected waits until the VPN server has given an address.
func (c *child) connected(ctx context.Context) (netip.Addr, domain.RouteProblem) {
	select {
	case <-c.talk.up:
		return c.talk.given(), ""
	case <-c.talk.over:
		return netip.Addr{}, c.talk.reason()
	case <-ctx.Done():
		return netip.Addr{}, c.talk.late()
	}
}

// stop ends openvpn, and returns when it has gone.
func (c *child) stop() {
	if c.talk == nil { // there is nothing to say goodbye to
		_ = c.cmd.Process.Kill()
		<-c.ended
		return
	}
	c.talk.send("signal SIGTERM")
	select {
	case <-c.ended:
	case <-time.After(c.patience):
		_ = c.cmd.Process.Kill()
		<-c.ended
	}
	c.talk.close()
}

// link implements tunnelroute.Link.
type link struct {
	child   *child
	system  system
	device  string
	address netip.Addr
	dns     *tunneldns.Resolver
}

// resolver asks the DNS servers of the settings, or else those that the server pushed.
// One that the computer would answer itself does not count: names would leave the tunnel.
func (l *link) resolver(known []netip.Addr) (*tunneldns.Resolver, domain.RouteProblem) {
	if len(known) == 0 {
		known = l.child.talk.pushed()
	}
	var servers []netip.Addr
	for _, server := range known {
		if l.Reaches(server) && !server.IsLoopback() && !server.IsUnspecified() && !server.IsMulticast() {
			servers = append(servers, server)
		}
	}
	if len(servers) == 0 {
		return nil, domain.RouteDNSMissing
	}
	return &tunneldns.Resolver{Servers: servers, Dial: l.dial}, ""
}

func (l *link) dial(ctx context.Context, network string, address netip.AddrPort) (net.Conn, error) {
	return l.system.dial(ctx, l.device, network, address)
}

// Dial implements tunnelroute.Link.
func (l *link) Dial(ctx context.Context, address netip.AddrPort) (net.Conn, error) {
	return l.dial(ctx, "tcp", address)
}

// Lookup implements tunnelroute.Link.
func (l *link) Lookup(ctx context.Context, host string, six bool) ([]netip.Addr, error) {
	return l.dns.Lookup(ctx, host, six)
}

// Has implements tunnelroute.Link. For IPv6 the kernel would want a route.
func (l *link) Has(six bool) bool { return !six }

// Reaches implements tunnelroute.Link. The own address leads to this computer.
func (l *link) Reaches(address netip.Addr) bool { return address.Is4() && address != l.address }

// Watch implements tunnelroute.Link.
func (l *link) Watch(ctx context.Context) domain.RouteProblem {
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ""
		case <-l.child.talk.over:
			return l.child.talk.reason()
		case <-tick.C:
			if !l.system.exists(l.device) {
				return domain.RouteVPNStopped
			}
		}
	}
}

// Close implements tunnelroute.Link.
func (l *link) Close() { l.child.stop() }
