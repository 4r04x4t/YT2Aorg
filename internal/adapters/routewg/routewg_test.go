package routewg

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routewg/wgtest"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const site = "media.test"

// newSite returns the address of a site that answers with the path. /endless never ends,
// /never does not begin, and /slow takes its time.
func newSite(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/never":
			<-r.Context().Done()
			return
		case "/slow":
			time.Sleep(6 * time.Second)
		case "/endless":
			for r.Context().Err() == nil {
				if _, err := w.Write(make([]byte, 32<<10)); err != nil {
					return
				}
			}
			return
		}
		_, _ = io.WriteString(w, "you asked for "+r.URL.Path) // #nosec G705 -- a test reads it
	}))
	t.Cleanup(server.Close)
	return server.Listener.Addr().String()
}

func newPeer(t *testing.T, change func(*wgtest.Peer)) *wgtest.Peer {
	t.Helper()
	peer := &wgtest.Peer{Sites: map[string]string{site + ":80": newSite(t)}}
	if change != nil {
		change(peer)
	}
	return peer.Start(t)
}

func newTunnel(t *testing.T, file string, change func(*Options)) *Tunnel {
	t.Helper()
	opts := Options{Name: "home", File: file}
	if change != nil {
		change(&opts)
	}
	tunnel, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tunnel.Close() })
	return tunnel
}

func get(t *testing.T, tunnel *Tunnel, url string) (string, error) {
	t.Helper()
	client := http.Client{Transport: tunnel.Plain(), Timeout: time.Minute}
	response, err := client.Get(url) //nolint:noctx // a test
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	text, err := io.ReadAll(response.Body)
	return string(text), err
}

func problem(err error) domain.RouteProblem {
	var down *domain.RouteDownError
	if !errors.As(err, &down) {
		return ""
	}
	return down.Troubles[0].Problem
}

func TestSitesAreReachedThroughTheTunnel(t *testing.T) {
	for name, tt := range map[string]struct {
		peer func(*wgtest.Peer)
		file func(string) string
		want []string // what the DNS server in the tunnel was asked for
	}{
		"both families":       {nil, nil, []string{site}},
		"site with IPv6 only": {func(p *wgtest.Peer) { p.Only6 = true }, nil, []string{site, site}},
		"tunnel with IPv6 only": {nil, func(file string) string {
			return strings.NewReplacer("10.9.0.2/32, ", "", "DNS = 10.9.0.1, ", "DNS = ", "0.0.0.0/0, ", "").Replace(file)
		}, []string{site}},
		"tunnel with IPv4 only": {nil, func(file string) string {
			return strings.NewReplacer(", fd09::2/128", "", ", ::/0", "").Replace(file)
		}, []string{site}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			peer := newPeer(t, tt.peer)
			witness := filepath.Join(t.TempDir(), "witness")
			file := peer.File(witness)
			if tt.file != nil {
				file = tt.file(file)
			}
			tunnel := newTunnel(t, file, nil)
			if state, _ := tunnel.State(); state != domain.RouteUnused || tunnel.Via() != peer.Endpoint() {
				t.Errorf("state %s, via %s", state, tunnel.Via())
			}
			text, err := get(t, tunnel, "http://"+site+"/page")
			if err != nil || text != "you asked for /page" {
				t.Fatalf("%q, %v", text, err)
			}
			if asked := peer.Asked(); !slices.Equal(asked, tt.want) {
				t.Errorf("names: %v, want %v", asked, tt.want)
			}
			if state, _ := tunnel.State(); state != domain.RouteUp {
				t.Errorf("state = %s", state)
			}
			if _, err := os.Stat(witness); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the command in the file ran: %v", err)
			}
			if ignored := tunnel.Ignored(); !slices.Equal(ignored, []string{"PostUp", "PostDown", "Table"}) {
				t.Errorf("without effect: %v", ignored)
			}
		})
	}
}

// TestALargeFile also shows that lost packets are sent again: the queues are short.
func TestALargeFile(t *testing.T) {
	t.Parallel()
	const size = 40 << 20
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, size))
	}))
	defer server.Close()
	peer := (&wgtest.Peer{Sites: map[string]string{site + ":80": server.Listener.Addr().String()}}).Start(t)
	tunnel := newTunnel(t, peer.File("x"), nil)
	began := time.Now()
	text, err := get(t, tunnel, "http://"+site+"/")
	if err != nil || len(text) != size {
		t.Fatalf("%d bytes, %v", len(text), err)
	}
	t.Logf("%.0f MB/s", float64(size)/1e6/time.Since(began).Seconds())
}

// TestAWrongNameIsNoFaultOfTheTunnel: neither a name that does not exist nor one that
// leads into the network of the VPN makes the route rest.
func TestAWrongNameIsNoFaultOfTheTunnel(t *testing.T) {
	t.Parallel()
	peer := newPeer(t, func(p *wgtest.Peer) {
		p.Names = map[string]netip.Addr{"evil.test": wgtest.Private, "self.test": netip.MustParseAddr("127.0.0.1")}
	})
	tunnel := newTunnel(t, peer.File("x"), nil)
	for _, address := range []string{
		"unknown.test:80", "evil.test:80", "self.test:80", "10.9.0.7:80", "[::ffff:10.9.0.7]:80", "nothing", "media.test:http",
	} {
		conn, err := tunnel.Dial(t.Context(), address)
		if err == nil {
			_ = conn.Close()
			t.Errorf("%s was reached", address)
		} else if errors.Is(err, domain.ErrRouteDown) {
			t.Errorf("%s: %v", address, err)
		}
	}
	if state, _ := tunnel.State(); state != domain.RouteUp {
		t.Errorf("state = %s", state)
	}
}

// TestWrongKeys: WireGuard gives no answer at all to a stranger.
func TestWrongKeys(t *testing.T) {
	for name, setting := range map[string]string{"own key": "PrivateKey", "key of the server": "PublicKey", "shared key": "PresharedKey"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			peer := newPeer(t, nil)
			lines := strings.Split(peer.File("x"), "\n")
			for i, line := range lines {
				if strings.HasPrefix(line, setting) {
					lines[i] = setting + " = " + keyC
				}
			}
			now := time.Now()
			tunnel := newTunnel(t, strings.Join(lines, "\n"), func(o *Options) {
				o.Greet, o.Now = time.Second, func() time.Time { return now }
			})
			if err := tunnel.Ready(t.Context()); problem(err) != domain.RouteNoHandshake {
				t.Fatalf("error = %v", err)
			}
			began := time.Now()
			if err := tunnel.Ready(t.Context()); problem(err) != domain.RouteNoHandshake || time.Since(began) > 500*time.Millisecond {
				t.Errorf("the server was asked again at once: %v", err)
			}
			if _, err := get(t, tunnel, "http://"+site+"/"); !errors.Is(err, domain.ErrRouteDown) {
				t.Errorf("a request: %v", err)
			}
			if state, why := tunnel.State(); state != domain.RouteDown || why != domain.RouteNoHandshake {
				t.Errorf("state = %s, %s", state, why)
			}
			if peer.Asked() != nil {
				t.Errorf("names: %v", peer.Asked())
			}
		})
	}
}

// TestAServerThatDisappears ends in the middle of a download. The connection must not
// hang, new ones must fail at once, and the route works again when the server is back.
func TestAServerThatDisappears(t *testing.T) {
	t.Parallel()
	peer := newPeer(t, nil)
	var mu sync.Mutex
	now := time.Now()
	tunnel := newTunnel(t, peer.File("x"), func(o *Options) {
		o.Greet, o.Patience = 2*time.Second, 2*time.Second
		o.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	})
	client := http.Client{Transport: tunnel.Plain()}
	response, err := client.Get("http://" + site + "/endless") //nolint:noctx // a test
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if _, err := io.CopyN(io.Discard, response.Body, 1<<20); err != nil {
		t.Fatal(err)
	}
	peer.Stop()
	began := time.Now()
	// The client only waits; nothing but its acknowledgements was sent.
	conn, dialErr := tunnel.Dial(t.Context(), site+":80")
	if dialErr == nil {
		_ = conn.Close()
	}
	if problem(dialErr) != domain.RouteNoHandshake {
		t.Errorf("a connection meanwhile: %v", dialErr)
	}
	if _, err := io.Copy(io.Discard, response.Body); err == nil {
		t.Error("the download ended as if it were complete")
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("noticed after %s", took)
	}
	if err := tunnel.Ready(t.Context()); problem(err) != domain.RouteNoHandshake {
		t.Errorf("afterwards: %v", err)
	}
	if err := peer.Return(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	now = now.Add(time.Minute)
	mu.Unlock()
	if text, err := get(t, tunnel, "http://"+site+"/again"); err != nil || text != "you asked for /again" {
		t.Errorf("after its return: %q, %v", text, err)
	}
}

// TestWhoOnlyListensIsWoken: nothing that this side has sent is open when the server
// vanishes, neither for a program that reads a download nor for one that waits for an
// answer. ffmpeg would wait for ever.
func TestWhoOnlyListensIsWoken(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/endless", "/never"} {
		for range 4 { // the moment within a look at the counters matters
			t.Run(path, func(t *testing.T) {
				t.Parallel()
				peer := newPeer(t, nil)
				tunnel := newTunnel(t, peer.File("x"), func(o *Options) { o.Patience, o.Probe = 2*time.Second, time.Second })
				conn, err := tunnel.Dial(t.Context(), site+":80")
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = conn.Close() }()
				_, _ = io.WriteString(conn, "GET "+path+" HTTP/1.1\r\nHost: media.test\r\n\r\n")
				ended := make(chan struct{})
				go func() {
					_, _ = io.Copy(io.Discard, conn)
					close(ended)
				}()
				time.Sleep(time.Second + rand.N(time.Second)) // #nosec G404 -- a moment by chance
				peer.Stop()
				select {
				case <-ended:
				case <-time.After(15 * time.Second):
					t.Error("it still waits")
				}
				if state, why := tunnel.State(); state != domain.RouteDown || why != domain.RouteNoHandshake {
					t.Errorf("state = %s, %s", state, why)
				}
			})
		}
	}
}

// TestAPatientSiteIsNoLoss: a site may think longer than a VPN server may be silent.
func TestAPatientSiteIsNoLoss(t *testing.T) {
	t.Parallel()
	peer := newPeer(t, nil)
	tunnel := newTunnel(t, peer.File("x"), func(o *Options) { o.Patience, o.Probe = 1500*time.Millisecond, time.Second })
	if text, err := get(t, tunnel, "http://"+site+"/slow"); err != nil || text != "you asked for /slow" {
		t.Errorf("%q, %v", text, err)
	}
}

// TestAnIdleTunnelStaysUp: silence means nothing as long as nothing was asked.
func TestAnIdleTunnelStaysUp(t *testing.T) {
	t.Parallel()
	for name, keepalive := range map[string]string{"quiet": "off", "keepalive": "1"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			peer := newPeer(t, nil)
			tunnel := newTunnel(t, peer.File("x")+"PersistentKeepalive = "+keepalive+"\n", func(o *Options) { o.Patience = time.Second })
			if err := tunnel.Ready(t.Context()); err != nil {
				t.Fatal(err)
			}
			time.Sleep(500 * time.Millisecond) // the first packet after the handshake
			before := peer.Received()
			time.Sleep(3500 * time.Millisecond)
			if state, why := tunnel.State(); state != domain.RouteUp {
				t.Errorf("state = %s, %s", state, why)
			}
			if sent := peer.Received() - before; (sent > 0) != (keepalive != "off") {
				t.Errorf("%d bytes came from an idle client", sent)
			}
		})
	}
}

func TestADNSServerThatIsSilent(t *testing.T) {
	t.Parallel()
	peer := newPeer(t, nil)
	peer.Silence(true)
	tunnel := newTunnel(t, peer.File("x"), nil)
	if err := tunnel.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	for _, name := range []string{"one.test:80", "two.test:80", "three.test:80"} {
		wait.Go(func() { _, _ = tunnel.Dial(t.Context(), name) })
	}
	wait.Wait()
	if state, why := tunnel.State(); state != domain.RouteDown || why != domain.RouteDNSSilent {
		t.Errorf("state = %s, %s", state, why)
	}
}

// TestTheVPNServerIsLookedUp by the computer, again for every start, and with another of its
// addresses after a start that failed.
func TestTheVPNServerIsLookedUp(t *testing.T) {
	t.Parallel()
	peer := newPeer(t, nil)
	_, port, _ := net.SplitHostPort(peer.Endpoint())
	file := strings.Replace(peer.File("x"), "Endpoint = 127.0.0.1", "Endpoint = vpn.example", 1)
	var asked []string
	now := time.Now()
	tunnel := newTunnel(t, file, func(o *Options) {
		o.Now = func() time.Time { return now }
		o.Lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
			if asked = append(asked, host); len(asked) == 1 {
				return nil, errors.New("no such host")
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.9"), netip.MustParseAddr("127.0.0.1")}, nil
		}
	})
	if tunnel.Via() != "vpn.example:"+port {
		t.Errorf("via %s", tunnel.Via())
	}
	if err := tunnel.Ready(t.Context()); problem(err) != domain.RouteUnreachable {
		t.Errorf("without an address: %v", err)
	}
	now = now.Add(time.Hour)
	servers, err := tunnel.servers(t.Context(), 1) // after one failure
	if err != nil || len(servers) != 1 || servers[0].String() != "127.0.0.1:"+port {
		t.Errorf("servers: %v, %v", servers, err)
	}
	if err := tunnel.Ready(t.Context()); err != nil || !slices.Equal(asked, []string{"vpn.example", "vpn.example", "vpn.example"}) {
		t.Errorf("after %v: %v", asked, err)
	}
}

// TestNothingIsLeftAfterClose looks for goroutines of the tunnel, also when it is closed
// in the middle of everything. It is not parallel: the others have tunnels, too.
func TestNothingIsLeftAfterClose(t *testing.T) {
	peer := newPeer(t, nil)
	for name, when := range map[string]func(*testing.T, *Tunnel){
		"unused": func(*testing.T, *Tunnel) {},
		"idle": func(t *testing.T, tunnel *Tunnel) {
			if err := tunnel.Ready(t.Context()); err != nil {
				t.Error(err)
			}
		},
		"starting": func(t *testing.T, tunnel *Tunnel) {
			go func() { _ = tunnel.Ready(context.WithoutCancel(t.Context())) }()
			time.Sleep(time.Millisecond)
		},
		"busy": func(_ *testing.T, tunnel *Tunnel) {
			for range 20 {
				go func() {
					client := http.Client{Transport: tunnel.Plain()}
					if response, err := client.Get("http://" + site + "/endless"); err == nil { //nolint:noctx // a test
						_, _ = io.Copy(io.Discard, response.Body)
						_ = response.Body.Close()
					}
				}()
			}
			time.Sleep(200 * time.Millisecond)
		},
	} {
		t.Run(name, func(t *testing.T) {
			before := routines()
			for range 5 {
				tunnel := newTunnel(t, peer.File("x"), nil)
				when(t, tunnel)
				if err := tunnel.Close(); err != nil {
					t.Error(err)
				}
				if err := tunnel.Ready(t.Context()); !errors.Is(err, domain.ErrRouteDown) {
					t.Errorf("a closed tunnel: %v", err)
				}
				if _, err := tunnel.Dial(t.Context(), site+":80"); !errors.Is(err, domain.ErrRouteDown) {
					t.Errorf("a connection through a closed tunnel: %v", err)
				}
			}
			var after int
			for range 100 {
				if after = routines(); after <= before {
					return
				}
				time.Sleep(50 * time.Millisecond)
			}
			text := make([]byte, 1<<20)
			t.Errorf("%d goroutines before, %d after:\n%s", before, after, text[:runtime.Stack(text, true)])
		})
	}
}

// routines counts the goroutines of tunnels. Those with which the server of the test waits
// for clients that have left are its own affair.
func routines() int {
	text := make([]byte, 8<<20)
	count := 0
	for one := range strings.SplitSeq(string(text[:runtime.Stack(text, true)]), "\n\n") {
		if strings.Contains(one, "wgtest.") {
			continue
		}
		if strings.Contains(one, "wireguard/") || strings.Contains(one, "gvisor.dev/") || strings.Contains(one, "routewg.(*") || strings.Contains(one, "tunnelroute.(*") {
			count++
		}
	}
	return count
}
