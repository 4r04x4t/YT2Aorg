//go:build linux

package routeovpn

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/tunneldns/dnstest"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	user     = "somebody"
	password = `pa"ss\wo rd` // #nosec G101 -- of a server that does not exist
)

// good is an openvpn whose tunnel works.
func good() script {
	return script{Lines: []string{hello, "?", "?", holding, "?", needLogin, "?", "?", pushing, assigned, connected}}
}

// inTunnel returns a computer behind whose tunnel a DNS server and media.test live.
func inTunnel(t *testing.T) (*computer, *dnstest.Server) {
	t.Helper()
	names := &dnstest.Server{Hosts: map[string]netip.Addr{
		"media.test": netip.MustParseAddr("11.22.33.1"), "dead1.test": netip.MustParseAddr("11.22.33.2"),
		"dead2.test": netip.MustParseAddr("11.22.33.3"), "dead3.test": netip.MustParseAddr("11.22.33.4"),
		"private.test": netip.MustParseAddr("10.8.0.1"),
	}}
	conn, err := net.ListenPacket("udp", "127.0.0.1:0") //nolint:noctx // a test
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	go names.Serve(conn)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "you asked for "+r.URL.Path) // #nosec G705 -- a test reads it
		if r.URL.Path == "/endless" {
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		}
	}))
	t.Cleanup(site.Close)
	return &computer{reach: map[string]string{
		"10.9.0.53:53": conn.LocalAddr().String(), "11.22.33.1:80": site.Listener.Addr().String(),
	}}, names
}

func newVPN(t *testing.T, f *openvpn, c *computer, change func(*Options)) *VPN {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{
		Name: "home", File: smallest + "<key>\n" + privateKey + "\n</key>\nauth-user-pass\n", Read: noFile, User: user, Password: password,
		start: 5 * time.Second, stop: 5 * time.Second, program: program, programSettings: []string{fakeOpenVPN, f.folder}, system: c,
	}
	if change != nil {
		change(&opts)
	}
	v, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = v.Close() })
	return v
}

func problem(err error) domain.RouteProblem {
	var down *domain.RouteDownError
	if errors.As(err, &down) && len(down.Troubles) == 1 {
		return down.Troubles[0].Problem
	}
	return ""
}

func get(t *testing.T, v *VPN, address string) (string, error) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	response, err := v.Plain().RoundTrip(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	text, err := io.ReadAll(response.Body)
	return string(text), err
}

// TestATunnel follows a tunnel from its start to its end, and looks at everything that
// openvpn got.
func TestATunnel(t *testing.T) {
	c, names := inTunnel(t)
	f := newOpenVPN(t, good())
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	t.Setenv("YT2AORG_SECRET_KEY", "secret-of-the-program")
	v := newVPN(t, f, c, nil)
	if state, _ := v.State(); state != domain.RouteUnused || v.Via() != "vpn.example:1194" {
		t.Errorf("before: %s via %s", state, v.Via())
	}
	if text, err := get(t, v, "http://media.test/page"); err != nil || text != "you asked for /page" {
		t.Fatalf("got %q, %v", text, err)
	}
	if state, _ := v.State(); state != domain.RouteUp {
		t.Errorf("state %s", state)
	}
	if left, err := os.ReadDir(temporary); err != nil || len(left) > 0 {
		t.Errorf("files while it runs: %v, %v", left, err)
	}
	if asked := names.Asked(); !slices.Equal(asked, []string{"media.test"}) {
		t.Errorf("names: %v", asked)
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	all := f.saw()
	if len(all) != 1 {
		t.Fatalf("%d starts", len(all))
	}
	checkArguments(t, all[0].Args, c)
	checkWhatItSaw(t, all[0])
}

func checkWhatItSaw(t *testing.T, saw started) {
	t.Helper()
	want := []string{"log on", "state on", "hold release", `username "Auth" "somebody"`, `password "Auth" "pa\"ss\\wo rd"`, "signal SIGTERM"}
	if !slices.Equal(saw.Heard, want) {
		t.Errorf("openvpn heard %q", saw.Heard)
	}
	for _, secret := range []string{user, password, "vpn.example", "c2VjcmV0"} {
		if strings.Contains(strings.Join(append(saw.Args, saw.Env...), " "), secret) {
			t.Errorf("%q is in the arguments or the environment", secret)
		}
	}
	if strings.Contains(strings.Join(saw.Env, " "), "secret-of-the-program") {
		t.Error("openvpn got a secret of the program")
	}
	if !strings.Contains(saw.Profile, privateKey) || strings.Contains(saw.Profile, user) {
		t.Errorf("the file for openvpn:\n%s", saw.Profile)
	}
}

func checkArguments(t *testing.T, args []string, c *computer) {
	t.Helper()
	at := slices.Index(args, "--dev")
	device := args[at+1]
	if !strings.HasPrefix(device, "yt2aorg-") || len(device) > 15 {
		t.Errorf("the device %s", device)
	}
	if want := device + " 10.8.0.2 1279"; !slices.Equal(c.raised, []string{want}) {
		t.Errorf("devices %v, want %s", c.raised, want)
	}
	socket := args[slices.Index(args, "--management")+1]
	want := []string{
		"--config", "/dev/stdin", "--dev", device, "--dev-type", "tun", "--script-security", "0", "--ifconfig-noexec", "--route-noexec",
		"--route-nopull", "--allow-compression", "no", "--auth-nocache", "--auth-retry", "none", "--connect-timeout", "5",
		"--connect-retry", "1", "5", "--resolv-retry", "5", "--verb", "3", "--management", socket, "unix", "--management-client",
		"--management-hold", "--management-query-passwords", "--disable-dco", "--dns-updown", "disable",
	}
	if !slices.Equal(args, want) {
		t.Errorf("arguments\n%q\nwant\n%q", args, want)
	}
}

// TestArgumentsOfOlderVersions: they would refuse a setting that they do not know.
func TestArgumentsOfOlderVersions(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		version     [2]int
		dco, script bool
	}{{[2]int{2, 5}, false, false}, {[2]int{2, 6}, true, false}, {[2]int{2, 7}, true, true}, {[2]int{3, 0}, true, true}} {
		args := arguments(tt.version, "d", "s")
		if slices.Contains(args, "--disable-dco") != tt.dco || slices.Contains(args, "--dns-updown") != tt.script {
			t.Errorf("%v: %v", tt.version, args)
		}
	}
}

// TestStartsThatFail goes through everything that can go wrong before there is a tunnel.
func TestStartsThatFail(t *testing.T) {
	t.Parallel()
	begin := []string{hello, "?", "?", holding, "?"}
	with := func(lines ...string) script { return script{Lines: append(slices.Clone(begin), lines...)} }
	strange := strings.Replace(connected, "10.8.0.2", "93.184.216.34", 1)
	for name, tt := range map[string]struct {
		script script
		change func(*Options, *computer)
		want   domain.RouteProblem
		state  domain.RouteState
	}{
		"wrong password":        {with(needLogin, "?", "?", ">PASSWORD:Verification Failed: 'Auth'"), nil, domain.RouteLoginRefused, domain.RouteDown},
		"wrong, with words":     {with(">PASSWORD:Verification Failed: 'Auth' ['CRV1:R,E:x:y:Enter the PIN']"), nil, domain.RouteLoginRefused, domain.RouteDown},
		"a code":                {with(">PASSWORD:Need 'Auth' username/password SC:1,Enter the PIN"), nil, domain.RouteLoginMissing, domain.RouteBroken},
		"locked key":            {with(">PASSWORD:Need 'Private Key' password"), nil, domain.RouteKeyLocked, domain.RouteBroken},
		"login for nobody":      {with(needLogin), func(o *Options, _ *computer) { o.User, o.File = "", smallest }, domain.RouteLoginMissing, domain.RouteBroken},
		"refused profile":       {script{Refuse: true}, nil, domain.RouteProfileRefused, domain.RouteBroken},
		"no conversation":       {script{Mute: true}, func(o *Options, _ *computer) { o.start = time.Second }, domain.RouteVPNStopped, domain.RouteDown},
		"crash":                 {script{Lines: begin, Then: "exit"}, nil, domain.RouteVPNStopped, domain.RouteDown},
		"too long a line":       {with(strings.Repeat("x", maxLine+1)), nil, domain.RouteVPNStopped, domain.RouteDown},
		"silent server":         {with(strings.Replace(restarts, "%s", "server_poll", 1), holding, "?"), func(o *Options, _ *computer) { o.start = time.Second }, domain.RouteUnreachable, domain.RouteDown},
		"wrong certificate":     {with(strings.Replace(restarts, "%s", "tls-error", 1), holding, "?"), func(o *Options, _ *computer) { o.start = time.Second }, domain.RouteVPNCertificate, domain.RouteDown},
		"a public address":      {with(pushing, strange), nil, domain.RouteVPNAddress, domain.RouteBroken},
		"no address":            {with(pushing, strings.Replace(connected, "10.8.0.2", "", 1)), nil, domain.RouteVPNAddress, domain.RouteBroken},
		"an address in use":     {with(pushing, connected), func(_ *Options, c *computer) { c.inUse = []netip.Addr{netip.MustParseAddr("10.8.0.2")} }, domain.RouteVPNAddress, domain.RouteBroken},
		"no device":             {with(pushing, connected), func(_ *Options, c *computer) { c.noDevice = errors.New("no") }, domain.RouteDeviceFailed, domain.RouteBroken},
		"no DNS":                {with(connected), nil, domain.RouteDNSMissing, domain.RouteBroken},
		"its own DNS":           {with(strings.Replace(pushing, "10.9.0.53", "10.8.0.2", 1), connected), nil, domain.RouteDNSMissing, domain.RouteBroken},
		"DNS of the computer":   {with(strings.Replace(pushing, "10.9.0.53", "127.0.0.53", 1), connected), nil, domain.RouteDNSMissing, domain.RouteBroken},
		"old openvpn":           {script{Version: "OpenVPN 2.4.12 x86_64-pc-linux-gnu"}, nil, domain.RouteOpenVPNOld, domain.RouteBroken},
		"another program":       {script{Version: "hello"}, nil, domain.RouteOpenVPNMissing, domain.RouteBroken},
		"no right":              {good(), func(_ *Options, c *computer) { c.lacks = domain.RouteRightMissing }, domain.RouteRightMissing, domain.RouteBroken},
		"deaf after a mistake":  {script{Lines: append(slices.Clone(begin), ">PASSWORD:Need 'SOCKS Proxy' username/password"), Then: "deaf"}, func(o *Options, _ *computer) { o.stop = 100 * time.Millisecond }, domain.RouteLoginMissing, domain.RouteBroken},
		"lines without meaning": {with("SUCCESS: x", ">LOG:x", ">STATE:x", "", "x", ">HOLD:", "?", strange), nil, domain.RouteVPNAddress, domain.RouteBroken},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, _ := inTunnel(t)
			now := time.Now()
			v := newVPN(t, newOpenVPN(t, tt.script), c, func(o *Options) {
				o.now = func() time.Time { return now }
				if tt.change != nil {
					tt.change(o, c)
				}
			})
			if err := v.Ready(t.Context()); problem(err) != tt.want {
				t.Errorf("got %v, want %s", err, tt.want)
			}
			if state, why := v.State(); state != tt.state || why != tt.want {
				t.Errorf("state %s, %s", state, why)
			}
			if _, err := v.Dial(t.Context(), "media.test:80"); problem(err) != tt.want {
				t.Errorf("a connection: %v", err)
			}
			if slices.ContainsFunc(c.asked, func(one string) bool { return strings.HasPrefix(one, "tcp") }) {
				t.Errorf("connections were made: %v", c.asked)
			}
		})
	}
}

// TestARefusedLoginRestsLong: a server may lock an account that tries too often.
func TestARefusedLoginRestsLong(t *testing.T) {
	t.Parallel()
	c, _ := inTunnel(t)
	f := newOpenVPN(t, script{Lines: []string{hello, "?", "?", holding, "?", needLogin, "?", "?", ">PASSWORD:Verification Failed: 'Auth'"}})
	now := time.Now()
	v := newVPN(t, f, c, func(o *Options) { o.now = func() time.Time { return now } })
	for range 5 {
		if err := v.Ready(t.Context()); problem(err) != domain.RouteLoginRefused {
			t.Fatal(err)
		}
		now = now.Add(10 * time.Minute)
	}
	if starts := len(f.saw()); starts != 1 {
		t.Errorf("%d logins within an hour", starts)
	}
	f.plays(good())
	now = now.Add(time.Hour)
	if err := v.Ready(t.Context()); err != nil {
		t.Errorf("later: %v", err)
	}
}

func TestMissingLogin(t *testing.T) {
	t.Parallel()
	_, err := New(Options{File: smallest + "auth-user-pass\n", Read: noFile})
	checkRefusal(t, err, domain.RouteLoginMissing, 0)
	if _, err = New(Options{File: smallest + "<auth-user-pass>\na\nb\n</auth-user-pass>\n", Read: noFile}); err != nil {
		t.Errorf("with a login in the file: %v", err)
	}
}

// TestLosses lets a tunnel that works end in several ways. A connection that waits ends
// with it, nothing gets out afterwards, and the route comes back by itself.
func TestLosses(t *testing.T) {
	t.Parallel()
	later := func(lines ...string) script {
		s := good()
		s.Later = lines
		return s
	}
	for name, tt := range map[string]struct {
		script script
		cause  func(*testing.T, *openvpn, *computer, *VPN)
		want   domain.RouteProblem
	}{
		"silent server": {later(strings.Replace(restarts, "%s", "ping-restart", 1)), nil, domain.RouteUnreachable},
		"new start":     {later(holding), nil, domain.RouteUnreachable},
		"new address":   {later(strings.Replace(connected, "10.8.0.2", "10.8.0.9", 1)), nil, domain.RouteUnreachable},
		"end":           {later(">STATE:1766650000,EXITING,SIGTERM,,,,,"), nil, domain.RouteVPNStopped},
		"login refused": {later(">PASSWORD:Verification Failed: 'Auth'"), nil, domain.RouteLoginRefused},
		"killed": {good(), func(t *testing.T, _ *openvpn, _ *computer, v *VPN) {
			for _, pid := range children(t, v) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}, domain.RouteVPNStopped},
		"device gone": {good(), func(_ *testing.T, _ *openvpn, c *computer, _ *VPN) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.gone = true
		}, domain.RouteVPNStopped},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, _ := inTunnel(t)
			f := newOpenVPN(t, tt.script)
			v := newVPN(t, f, c, nil)
			waiting, err := v.Dial(t.Context(), "media.test:80")
			if err != nil {
				t.Fatal(err)
			}
			if tt.cause != nil {
				tt.cause(t, f, c, v)
			} else {
				f.goOn()
			}
			_ = waiting.SetReadDeadline(time.Now().Add(10 * time.Second))
			if _, err := waiting.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("the connection that waited: %v", err)
			}
			if _, err := v.Dial(t.Context(), "media.test:80"); problem(err) != tt.want {
				t.Errorf("the next one: %v, want %s", err, tt.want)
			}
		})
	}
}

// children returns the process of the openvpn that runs.
func children(t *testing.T, v *VPN) (pids []int) {
	t.Helper()
	entries, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		text, _ := os.ReadFile(entry) // #nosec G304 -- /proc
		if strings.Contains(string(text), v.opts.programSettings[1]+"\x00--config") {
			pid := 0
			for _, digit := range filepath.Base(filepath.Dir(entry)) {
				pid = 10*pid + int(digit-'0')
			}
			pids = append(pids, pid)
		}
	}
	if len(pids) != 1 {
		t.Fatalf("running: %v", pids)
	}
	return pids
}

// TestItComesBack starts openvpn again after a loss, and begins with the server that
// worked last.
func TestItComesBack(t *testing.T) {
	t.Parallel()
	c, _ := inTunnel(t)
	s := good()
	// The first two servers do not answer.
	retry := []string{strings.Replace(restarts, "%s", "server_poll", 1), holding, "?"}
	s.Lines = slices.Insert(s.Lines, 5, slices.Concat(retry, retry)...)
	s.Later = []string{strings.Replace(restarts, "%s", "ping-restart", 1)}
	f := newOpenVPN(t, s)
	now := time.Now()
	v := newVPN(t, f, c, func(o *Options) {
		o.File = strings.Replace(o.File, "remote vpn.example 1194", "remote a\nremote b\nremote c", 1)
		o.now = func() time.Time { return now }
	})
	if _, err := get(t, v, "http://media.test/"); err != nil {
		t.Fatal(err)
	}
	f.goOn()
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if state, _ := v.State(); state == domain.RouteDown {
			break
		}
	}
	now = now.Add(time.Minute)
	f.plays(good())
	if text, err := get(t, v, "http://media.test/again"); err != nil || text != "you asked for /again" {
		t.Fatalf("got %q, %v", text, err)
	}
	_ = v.Close()
	all := f.saw()
	if len(all) != 2 || !strings.Contains(all[0].Profile, "remote \"a\"\nremote \"b\"\nremote \"c\"\n") || !strings.Contains(all[1].Profile, "remote \"c\"\nremote \"a\"\nremote \"b\"\n") {
		t.Errorf("starts: %+v", all)
	}
}

// TestSitesInTheTunnel: a site cannot lead a program into the network of the VPN or to
// this computer, and the VPN is to blame when several sites cannot be reached.
func TestSitesInTheTunnel(t *testing.T) {
	t.Parallel()
	c, names := inTunnel(t)
	v := newVPN(t, newOpenVPN(t, good()), c, func(o *Options) {
		o.File += "dhcp-option DNS 10.9.0.54\n"
		o.DNS = []netip.Addr{netip.MustParseAddr("10.9.0.53")}
	})
	for _, target := range []string{"private.test:80", "10.8.0.2:22", "127.0.0.1:80", "[2a00::1]:80", "unknown.test:80"} {
		if _, err := v.Dial(t.Context(), target); err == nil || errors.Is(err, domain.ErrRouteDown) {
			t.Errorf("%s: %v", target, err)
		}
	}
	for _, target := range []string{"dead1.test:80", "dead2.test:80", "dead3.test:80"} {
		if _, err := v.Dial(t.Context(), target); err == nil {
			t.Errorf("%s answered", target)
		}
	}
	if state, why := v.State(); state != domain.RouteDown || why != domain.RouteCarriesNothing {
		t.Errorf("after three sites: %s, %s", state, why)
	}
	if asked := names.Asked(); slices.Contains(asked, "127.0.0.1") || len(asked) != 5 {
		t.Errorf("names: %v", asked)
	}
	for _, one := range c.asked {
		if strings.HasPrefix(one, "tcp") && !strings.HasPrefix(one, "tcp 11.22.33.") {
			t.Errorf("connected to %s", one)
		}
	}
}

// TestCloseWhileItStarts ends an openvpn that has not got through yet.
func TestCloseWhileItStarts(t *testing.T) {
	t.Parallel()
	c, _ := inTunnel(t)
	f := newOpenVPN(t, script{Lines: []string{hello, "?", "?", holding, "?"}})
	v := newVPN(t, f, c, func(o *Options) { o.start = time.Minute })
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if err := v.Ready(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting: %v", err)
	}
	began := time.Now()
	if err := v.Close(); err != nil || time.Since(began) > 4*time.Second {
		t.Errorf("closed after %s: %v", time.Since(began), err)
	}
	if saw := f.saw(); len(saw) != 1 || saw[0].Heard[len(saw[0].Heard)-1] != "signal SIGTERM" {
		t.Errorf("openvpn: %+v", saw)
	}
	if err := v.Ready(t.Context()); !errors.Is(err, domain.ErrRouteDown) {
		t.Errorf("a closed route: %v", err)
	}
}

// TestALongTemporaryFolder: the address of a unix socket has little room.
func TestALongTemporaryFolder(t *testing.T) {
	long := filepath.Join(t.TempDir(), strings.Repeat("long", 40))
	if err := os.Mkdir(long, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", long)
	folder, listener, err := listen()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(folder)
	if err != nil || info.Mode().Perm() != 0o700 || len(folder) > maxSocketPath {
		t.Errorf("%s: %v, %v", folder, info, err)
	}
	_ = listener.Close()
	_ = os.RemoveAll(folder)
}

func TestReadVersion(t *testing.T) {
	t.Parallel()
	for text, want := range map[string][2]int{
		"OpenVPN 2.5.11 x86_64-pc-linux-gnu [SSL (OpenSSL)]\nlibrary versions": {2, 5},
		"OpenVPN 2.8_git [git:master/abc] x86_64":                              {2, 8},
		"OpenVPN 2.7_rc3 x": {2, 7},
	} {
		if got, ok := readVersion(text); !ok || got != want {
			t.Errorf("%s: %v", text, got)
		}
	}
	if _, ok := readVersion("bash: openvpn"); ok {
		t.Error("a version in nonsense")
	}
}
