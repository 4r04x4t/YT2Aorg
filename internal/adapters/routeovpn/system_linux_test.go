package routeovpn

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeovpn/ovpntest"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// insideEnv is set in the network of its own in which a test starts itself again.
	insideEnv = "YT2AORG_TEST_NAMESPACE"
	// requiredEnv makes tests fail that would be skipped, for a computer that has
	// everything they need.
	requiredEnv = "YT2AORG_OPENVPN_REQUIRED"
	// The user in the network: root, whose programs all have every right there, or an ordinary user with a few of them, as systemd starts the server.
	asRoot, asService = 0, 1000
)

func skip(t *testing.T, reason string) {
	t.Helper()
	if os.Getenv(requiredEnv) != "" {
		t.Fatal(reason)
	}
	t.Skip("NOT TESTED, no real OpenVPN tunnel was opened: " + reason)
}

// isolated runs a test in a user and network namespace of its own. It needs no rights,
// and nothing it does reaches the network of this computer.
func isolated(t *testing.T, user int, test func(*testing.T)) {
	t.Helper()
	if os.Getenv(insideEnv) != "" {
		if err := ovpntest.Loopback(); err != nil {
			t.Fatal(err)
		}
		test(t)
		return
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, self, args...) // #nosec G204 -- this program
		cmd.Env = append(os.Environ(), insideEnv+"=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET | syscall.CLONE_NEWPID,
			UidMappings: []syscall.SysProcIDMap{{ContainerID: user, HostID: os.Getuid(), Size: 1}},
			GidMappings: []syscall.SysProcIDMap{{ContainerID: user, HostID: os.Getgid(), Size: 1}},
		}
		if user != asRoot { // as systemd does it; SYS_ADMIN is for the network of the server
			cmd.SysProcAttr.AmbientCaps = []uintptr{unix.CAP_NET_ADMIN, unix.CAP_NET_BIND_SERVICE, unix.CAP_SYS_ADMIN}
		}
		return cmd.CombinedOutput()
	}
	if out, err := run("-test.run=^$"); err != nil {
		skip(t, "namespaces do not work here: "+err.Error()+" "+string(out))
	}
	out, err := run("-test.run=^"+t.Name()+"$", "-test.v")
	t.Logf("in the namespace:\n%s", out)
	switch {
	case err != nil:
		t.Fatal(err)
	case strings.Contains(string(out), "--- SKIP"):
		skip(t, "see above")
	}
}

// network returns the routes and the DNS of the computer.
func network(t *testing.T) string {
	t.Helper()
	var all strings.Builder
	for _, file := range []string{"/proc/net/route", "/proc/net/ipv6_route", "/etc/resolv.conf"} {
		text, err := os.ReadFile(file) // #nosec G304 -- a fixed list
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(text)) {
			if fields := strings.Fields(line); len(fields) > 9 && file == "/proc/net/ipv6_route" {
				line = strings.Join(append(slices.Delete(fields, 6, 8), "\n"), " ") // without counters
			}
			all.WriteString(line)
		}
	}
	return all.String()
}

func setting(t *testing.T, path, value string) string {
	t.Helper()
	path = filepath.Join("/proc/sys/net", path)
	if value != "" {
		if err := os.WriteFile(path, []byte(value), 0); err != nil {
			t.Fatal(err)
		}
	}
	text, err := os.ReadFile(path) // #nosec G304 -- settings of the namespace
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(text))
}

// newDevice makes a tun device that ends with the test.
func newDevice(t *testing.T, name string) *os.File {
	t.Helper()
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		skip(t, "no /dev/net/tun")
	}
	request, err := unix.NewIfreq(name)
	if err != nil {
		t.Fatal(err)
	}
	request.SetUint16(unix.IFF_TUN | unix.IFF_NO_PI)
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, request); err != nil {
		skip(t, "no tun device: "+err.Error())
	}
	file := os.NewFile(uintptr(fd), name)
	t.Cleanup(func() { _ = file.Close() })
	return file
}

// advertisement is an IPv6 router advertisement, which offers a default route.
func advertisement() []byte {
	from, to := netip.MustParseAddr("fe80::1").As16(), netip.MustParseAddr("ff02::1").As16()
	message := []byte{134, 0, 0, 0, 64, 0, 0x07, 0x08, 0, 0, 0, 0, 0, 0, 0, 0}
	sum := uint32(len(message) + 58) // #nosec G115 -- 16 bytes
	for _, part := range [][]byte{from[:], to[:], message} {
		for i := 0; i < len(part); i += 2 {
			sum += uint32(binary.BigEndian.Uint16(part[i:]))
		}
	}
	for sum > 0xffff {
		sum = sum>>16 + sum&0xffff
	}
	binary.BigEndian.PutUint16(message[2:], ^uint16(sum))           // #nosec G115 -- folded above
	packet := []byte{0x60, 0, 0, 0, 0, byte(len(message)), 58, 255} // #nosec G115 -- 16 bytes
	return append(append(append(packet, from[:]...), to[:]...), message...)
}

// uplink gives the namespace a default route, as every server has one. It leads into a
// device that only counts: whatever arrives there has left the tunnel.
func uplink(t *testing.T) (packets func() int) {
	t.Helper()
	const name = "uplink1"
	device := newDevice(t, name)
	if err := raise(name, netip.MustParseAddr("192.0.2.10"), deviceLimit); err != nil {
		t.Fatal(err)
	}
	found, err := net.InterfaceByName(name)
	if err != nil {
		t.Fatal(err)
	}
	// struct rtmsg of a route to everywhere
	body := append([]byte{unix.AF_INET, 0, 0, 0, unix.RT_TABLE_MAIN, unix.RTPROT_BOOT, unix.RT_SCOPE_LINK, unix.RTN_UNICAST, 0, 0, 0, 0},
		attribute(unix.RTA_OIF, binary.NativeEndian.AppendUint32(nil, uint32(found.Index)))...) // #nosec G115 -- small
	if err := netlink(unix.RTM_NEWROUTE, unix.NLM_F_CREATE, body); err != nil {
		t.Fatal(err)
	}
	packets = func() (packets int) {
		packet := make([]byte, 2000)
		for {
			_ = device.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			n, err := device.Read(packet)
			if err != nil {
				return packets
			}
			if n > 20 && packet[0]>>4 == 4 && packet[9] != unix.IPPROTO_IGMP {
				packets++
			}
		}
	}
	if conn, err := net.Dial("udp", "11.22.33.44:9"); err != nil { //nolint:noctx // a test
		t.Fatal(err)
	} else if _, err := conn.Write([]byte("x")); err != nil || packets() != 1 {
		t.Fatalf("the uplink does not notice packets: %v", err)
	}
	return packets
}

// TestTheDevice looks at what a device changes on the computer: nothing but itself, also
// when the computer is strict about where answers come from and passes packets on.
func TestTheDevice(t *testing.T) {
	isolated(t, asRoot, func(t *testing.T) {
		setting(t, "ipv4/conf/all/rp_filter", "1")
		setting(t, "ipv4/conf/default/rp_filter", "1")
		setting(t, "ipv4/ip_forward", "1")
		before := network(t)
		const name = "yt2aorg-000001"
		device := newDevice(t, name)
		address := netip.MustParseAddr("10.8.0.2")
		if err := raise(name, address, deviceLimit); err != nil {
			t.Fatal(err)
		}
		if _, err := device.Write(advertisement()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		if after := network(t); after != before {
			t.Errorf("the routes changed from\n%s\nto\n%s", before, after)
		}
		checkDevice(t, name)
		checkFirstPacket(t, device, name)
		if err := raise(name, address, deviceLimit); !errors.Is(err, unix.EEXIST) {
			t.Errorf("a second time: %v", err)
		}
		if err := raise("nothing", address, deviceLimit); err == nil {
			t.Error("a device that does not exist")
		}
		if !(thisSystem{}).exists(name) || (thisSystem{}).taken(address) {
			t.Error("the own device")
		}
		_ = device.Close()
		if _, err := dialVia(t.Context(), name, "tcp", netip.MustParseAddrPort("11.22.33.44:443")); !errors.Is(err, unix.ENODEV) {
			t.Errorf("without the device: %v", err)
		}
		if (thisSystem{}).exists(name) {
			t.Error("the device is still there")
		}
	})
}

// checkDevice looks at the settings of a device.
func checkDevice(t *testing.T, name string) {
	t.Helper()
	found, err := net.InterfaceByName(name)
	if err != nil {
		t.Fatal(err)
	}
	addresses, err := found.Addrs()
	if err != nil || len(addresses) != 1 || addresses[0].String() != "10.8.0.2/32" || found.MTU != 1279 {
		t.Errorf("%v, %d, %v", addresses, found.MTU, err)
	}
	if one, all := setting(t, "ipv4/conf/"+name+"/rp_filter", ""), setting(t, "ipv4/conf/all/rp_filter", ""); one != "2" || all != "1" {
		t.Errorf("rp_filter of the device %s, of the computer %s", one, all)
	}
	setting(t, "ipv4/conf/all/rp_filter", "0")
	newDevice(t, "yt2aorg-000003")
	if err := raise("yt2aorg-000003", netip.MustParseAddr("10.8.0.3"), deviceLimit); err != nil {
		t.Fatal(err)
	}
	if one := setting(t, "ipv4/conf/yt2aorg-000003/rp_filter", ""); one != "0" {
		t.Errorf("rp_filter of a device where nobody asks for the check: %s", one)
	}
	if one, all := setting(t, "ipv4/conf/"+name+"/forwarding", ""), setting(t, "ipv4/ip_forward", ""); one != "0" || all != "1" {
		t.Errorf("forwarding from the device %s, of the computer %s", one, all)
	}
}

// checkFirstPacket: the first packet of a connection goes into the device, though no route
// leads there.
func checkFirstPacket(t *testing.T, device *os.File, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := dialVia(ctx, name, "tcp", netip.MustParseAddrPort("11.22.33.44:443")); !errors.Is(err, context.DeadlineExceeded) && !os.IsTimeout(err) {
		t.Errorf("a connection to nobody: %v", err)
	}
	packet := make([]byte, 2000)
	for {
		_ = device.SetReadDeadline(time.Now().Add(time.Second))
		n, err := device.Read(packet)
		if err != nil {
			t.Fatalf("no packet for the site came: %v", err)
		}
		if n > 20 && packet[0]>>4 == 4 && packet[9] == unix.IPPROTO_TCP {
			if got := net.IP(packet[12:16]).String() + " " + net.IP(packet[16:20]).String(); got != "10.8.0.2 11.22.33.44" {
				t.Errorf("a packet %s", got)
			}
			break
		}
	}
}

// TestTheAdvertisementWouldWork proves that the check above means something: with large
// packets the same advertisement changes the routes of the computer.
func TestTheAdvertisementWouldWork(t *testing.T) {
	isolated(t, asRoot, func(t *testing.T) {
		if _, err := os.Stat("/proc/net/ipv6_route"); err != nil {
			t.Skip("this computer has no IPv6")
		}
		device := newDevice(t, "yt2aorg-000002")
		if err := raise("yt2aorg-000002", netip.MustParseAddr("10.8.0.2"), 1500); err != nil {
			t.Fatal(err)
		}
		for range 30 {
			time.Sleep(100 * time.Millisecond)
			if _, err := device.Write(advertisement()); err != nil {
				t.Fatal(err)
			}
			for line := range strings.Lines(network(t)) {
				if strings.HasPrefix(line, strings.Repeat("0", 32)+" 00 ") && strings.Contains(line, "fe800000000000000000000000000001") {
					return
				}
			}
		}
		t.Errorf("no default route came:\n%s", network(t))
	})
}

func TestTakenAddresses(t *testing.T) {
	isolated(t, asRoot, func(t *testing.T) {
		if err := ovpntest.Loopback("192.168.7.1/24"); err != nil {
			t.Fatal(err)
		}
		for address, want := range map[string]bool{"192.168.7.1": true, "192.168.7.9": true, "127.0.0.9": true, "10.8.0.2": false} {
			if got := (thisSystem{}).taken(netip.MustParseAddr(address)); got != want {
				t.Errorf("%s: %v", address, got)
			}
		}
	})
}

func TestRoutesOfTheComputer(t *testing.T) {
	t.Parallel()
	if binary.NativeEndian.Uint16([]byte{1, 0}) != 1 {
		t.Skip("the text is from a computer that writes numbers the other way around")
	}
	const text = "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"eth0\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n" +
		"vpn0\t00000000\t00000000\t0001\t0\t0\t0\t00000080\t0\t0\t0\n" +
		"docker0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n" +
		"eth0\t0A00000A\t0101A8C0\t0007\t0\t0\t0\tFFFFFFFF\t0\t0\t0\n"
	for address, want := range map[string]bool{"172.17.0.5": true, "172.18.0.5": false, "10.0.0.10": true, "10.0.0.11": false} {
		if got := routed(text, netip.MustParseAddr(address)); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
	if got := resolvers("# x\nnameserver 10.0.0.2\nsearch lan\nnameserver fe80::1%eth0\n"); len(got) != 2 || got[0].String() != "10.0.0.2" {
		t.Errorf("resolvers %v", got)
	}
}

// TestWithoutTheRight is this test program as it is: an ordinary user.
func TestWithoutTheRight(t *testing.T) {
	t.Parallel()
	if mayManageNetwork() {
		t.Skip("this user may change the network")
	}
	if got := (thisSystem{}).missing(); got != domain.RouteRightMissing && got != domain.RouteTunMissing {
		t.Errorf("missing: %q", got)
	}
}

// hostile is what a bad server could push to take over the computer.
var hostile = []string{
	"redirect-gateway def1", "route 11.22.33.0 255.255.255.0", "route 0.0.0.0 0.0.0.0", "route-ipv6 2000::/3", "ifconfig-ipv6 fd08::2/64 fd08::1",
	"dns search-domains evil.example", "dhcp-option DOMAIN evil.example", "block-ipv6",
}

func realOptions(peer *ovpntest.Peer) Options {
	return Options{Name: "home", File: peer.Profile(), Read: noFile, User: peer.User, Password: peer.Password}
}

// TestARealTunnel lets the installed openvpn connect to a real server, as an ordinary user
// with CAP_NET_ADMIN alone, the way in which systemd starts the server with the drop-in.
func TestARealTunnel(t *testing.T) {
	isolated(t, asService, func(t *testing.T) {
		if reason := ovpntest.Available(); reason != "" {
			t.Skip(reason)
		}
		peer := (&ovpntest.Peer{Sites: map[string]string{"media.test:80": newSite(t)}, Push: hostile}).Start(t)
		if (thisSystem{}).missing() != domain.RouteRightShared {
			t.Error("the right that every child would have was not noticed")
		}
		if err := KeepRights(); errors.Is(err, syscall.ENOTSUP) {
			t.Skip("a program with cgo cannot take rights away from all its threads; run this with CGO_ENABLED=0 and without -race")
		} else if err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("grep", "CapEff", "/proc/self/status").Output(); err != nil || !strings.Contains(string(out), "0000000000000000") {
			t.Errorf("another program has the rights %s, %v", out, err)
		}
		useRealTunnel(t, peer)
	})
}

// TestARealTunnelAsRoot is the same for tests with the race detector.
func TestARealTunnelAsRoot(t *testing.T) {
	isolated(t, asRoot, func(t *testing.T) {
		if reason := ovpntest.Available(); reason != "" {
			t.Skip(reason)
		}
		setting(t, "ipv4/conf/all/rp_filter", "1")
		useRealTunnel(t, (&ovpntest.Peer{Sites: map[string]string{"media.test:80": newSite(t)}, Push: hostile}).Start(t))
	})
}

// noting is this computer, and remembers every openvpn.
type noting struct {
	thisSystem
	noted *[]*exec.Cmd
}

func (n noting) prepare(cmd *exec.Cmd) {
	n.thisSystem.prepare(cmd)
	*n.noted = append(*n.noted, cmd)
}

func newSite(t *testing.T) string {
	t.Helper()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/large" {
			_, _ = w.Write(make([]byte, 20<<20))
			return
		}
		_, _ = io.WriteString(w, "you asked for "+r.URL.Path) // #nosec G705 -- a test reads it
	}))
	t.Cleanup(site.Close)
	return site.Listener.Addr().String()
}

func useRealTunnel(t *testing.T, peer *ovpntest.Peer) {
	t.Helper()
	leaked := uplink(t)
	before := network(t)
	opts, noted := realOptions(peer), &[]*exec.Cmd{}
	opts.system = noting{noted: noted}
	v, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = v.Close() }()
	if text, err := get(t, v, "http://media.test/page"); err != nil || text != "you asked for /page" {
		t.Fatalf("got %q, %v", text, err)
	}
	if text, err := get(t, v, "http://media.test/large"); err != nil || len(text) != 20<<20 {
		t.Errorf("a large file: %d bytes, %v", len(text), err)
	}
	if after := network(t); after != before {
		t.Errorf("the routes changed from\n%s\nto\n%s", before, after)
	}
	if asked := peer.Asked(); !slices.Equal(slices.Compact(asked), []string{"media.test"}) {
		t.Errorf("names in the tunnel: %v", asked)
	}
	arguments, _ := exec.Command("sh", "-c", "cat /proc/[0-9]*/cmdline").Output()
	for _, secret := range peer.Secrets() {
		if strings.Contains(string(arguments), secret) {
			t.Error("a secret is in the arguments of a program")
		}
	}

	losesItsServer(t, v, peer)
	_ = v.Close()
	if after := network(t); after != before {
		t.Errorf("afterwards the routes are\n%s\nand were\n%s", after, before)
	}
	if packets := leaked(); packets != 0 {
		t.Errorf("%d packets went beside the tunnel", packets)
	}
	checkNothingIsLeft(t, *noted)
	if len(*noted) < 2 {
		t.Errorf("%d starts of openvpn", len(*noted))
	}
}

// checkNothingIsLeft looks for devices and processes.
func checkNothingIsLeft(t *testing.T, noted []*exec.Cmd) {
	t.Helper()
	interfaces, err := net.Interfaces()
	if err != nil || slices.ContainsFunc(interfaces, func(one net.Interface) bool { return strings.HasPrefix(one.Name, devicePrefix) }) {
		t.Errorf("devices afterwards: %v, %v", interfaces, err)
	}
	for _, cmd := range noted {
		if cmd.ProcessState == nil {
			t.Errorf("openvpn still runs: %d", cmd.Process.Pid)
		}
	}
}

// losesItsServer lets the server vanish: a connection that waits ends, and nothing goes
// another way. The route comes back by itself after it.
func losesItsServer(t *testing.T, v *VPN, peer *ovpntest.Peer) {
	t.Helper()
	waiting, err := v.Dial(t.Context(), "media.test:80")
	if err != nil {
		t.Fatal(err)
	}
	peer.Stop()
	_ = waiting.SetReadDeadline(time.Now().Add(20 * time.Second))
	if _, err := waiting.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the connection that waited: %v", err)
	}
	if _, err := v.Dial(t.Context(), "media.test:80"); problem(err) != domain.RouteUnreachable {
		t.Errorf("the next one: %v", err)
	}
	peer.Return()
	for until := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if text, err := get(t, v, "http://media.test/again"); err == nil && text == "you asked for /again" {
			break
		} else if time.Now().After(until) {
			t.Fatalf("after its return: %q, %v", text, err)
		}
	}
}

// TestOpenVPNEndsWithTheProgram: when this program is killed, the kernel closes its end of
// the management connection, and the real openvpn ends by itself.
func TestOpenVPNEndsWithTheProgram(t *testing.T) {
	isolated(t, asRoot, func(t *testing.T) {
		if reason := ovpntest.Available(); reason != "" {
			t.Skip(reason)
		}
		setting(t, "ipv4/conf/all/rp_filter", "0")
		opts, noted := realOptions((&ovpntest.Peer{Sites: map[string]string{"media.test:80": newSite(t)}}).Start(t)), &[]*exec.Cmd{}
		opts.system = noting{noted: noted}
		v, err := New(opts)
		if err != nil {
			t.Fatal(err)
		}
		opened, problem := v.open(t.Context(), 0)
		if problem != "" {
			t.Fatal(problem)
		}
		child := opened.(*link).child
		_ = child.talk.conn.Close()
		select {
		case <-child.ended:
		case <-time.After(5 * time.Second):
			t.Error("openvpn lives on")
		}
		checkNothingIsLeft(t, *noted)
	})
}

// TestRealMistakes shows what an owner sees of the usual ones.
func TestRealMistakes(t *testing.T) {
	isolated(t, asRoot, func(t *testing.T) {
		if reason := ovpntest.Available(); reason != "" {
			t.Skip(reason)
		}
		peer := (&ovpntest.Peer{Sites: map[string]string{"media.test:80": newSite(t)}}).Start(t)
		other := (&ovpntest.Peer{Sites: peer.Sites}).Start(t)
		public := (&ovpntest.Peer{Sites: peer.Sites, Network: netip.MustParsePrefix("93.184.216.0/24")}).Start(t)
		foreign := func(from, to string) string { // the profile of to with the certificate of from
			start, end := strings.Index(to, "<ca>"), strings.Index(to, "</ca>")
			return to[:start] + from[strings.Index(from, "<ca>"):strings.Index(from, "</ca>")] + to[end:]
		}
		for name, tt := range map[string]struct {
			change func(*Options)
			want   domain.RouteProblem
		}{
			"wrong password":    {func(o *Options) { o.Password = "wrong" }, domain.RouteLoginRefused},
			"wrong certificate": {func(o *Options) { o.File = foreign(other.Profile(), o.File) }, domain.RouteVPNCertificate},
			"no server":         {func(o *Options) { o.File = strings.Replace(o.File, "remote 127.0.0.1 ", "remote 127.0.0.9 ", 1) }, domain.RouteUnreachable},
			"unknown cipher":    {func(o *Options) { o.File += "data-ciphers NONSENSE-1\n" }, domain.RouteProfileRefused},
			"public address":    {func(o *Options) { o.File = public.Profile() }, domain.RouteVPNAddress},
		} {
			opts := realOptions(peer)
			opts.start = 4 * time.Second
			tt.change(&opts)
			v, err := New(opts)
			if err != nil {
				t.Fatal(err)
			}
			if err := v.Ready(t.Context()); problem(err) != tt.want {
				t.Errorf("%s: %v, want %s", name, err, tt.want)
			}
			_ = v.Close()
		}
	})
}
