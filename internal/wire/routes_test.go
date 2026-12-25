package wire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeproxy/proxytest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routewg/wgtest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/urlcheck"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

// routedWiring returns a program whose settings name one route, home, through proxy.
func routedWiring(t *testing.T, proxy *proxytest.Proxy) (*wiring, config.Config, config.Paths) {
	t.Helper()
	sys, _ := testSystem(t)
	w := &wiring{sys: sys, shared: &sharedRoutes{}}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(paths.Config, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Routes.Order = []string{"home"}
	cfg.Routes.Named = map[string]config.Route{"home": {Type: "proxy", Address: proxy.URL().String()}}
	if proxy.User != "" {
		login := filepath.Join(paths.Config, "home.login")
		if err := os.WriteFile(login, []byte(proxy.User+"\n"+proxy.Password+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg.Routes.Named["home"] = config.Route{Type: "proxy", Address: proxy.URL().String(), LoginFile: "home.login"}
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.closeRoutes() })
	return w, cfg, paths
}

// TestOnlySiteRequestsUseTheRoute looks at what the program sends itself. The feed, the
// chat, the pictures and the check of links go to the proxy, with the name of the site;
// archive.org never does, whatever the routes are.
func TestOnlySiteRequestsUseTheRoute(t *testing.T) {
	proxy := (&proxytest.Proxy{Scheme: "http", User: "owner", Password: "MARKER"}).Start(t)
	w, cfg, paths := routedWiring(t, proxy)

	feed, err := w.channelFeed(cfg, paths)
	if err != nil {
		t.Fatal(err)
	}
	channel := domain.Channel{ID: "UC1234567890123456789012", URL: "https://www.youtube.com/channel/UC1234567890123456789012"}
	_, err = feed.Fetch(t.Context(), channel, "", "")
	if err == nil || strings.Contains(err.Error(), "MARKER") {
		t.Errorf("feed: %v", err)
	}
	extras, err := w.extras(cfg, paths, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = extras.Chat.AvatarFetcher.Fetch(t.Context(), "https://yt3.ggpht.com/picture")
	links, err := w.linkCheck(cfg, paths, urlcheck.WithAllowGeneric(true), urlcheck.WithLookup(func(context.Context, string, string) ([]netip.Addr, error) {
		t.Error("this computer looked up the name of a link")
		return nil, errors.New("no")
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := links.Validate(t.Context(), "https://videos.example/v", true); err == nil {
		t.Error("the link check got an answer from nowhere")
	}
	want := []string{"www.youtube.com:443", "yt3.ggpht.com:443", "videos.example:443"}
	if asked := proxy.Asked(); !slices.Equal(asked, want) {
		t.Errorf("the proxy was asked for %v, want %v", asked, want)
	}

	// The client is the one that users get, so its connections count and not its answers.
	var visits atomic.Int64
	archive, err := net.Listen("tcp", "127.0.0.1:0") //nolint:noctx // a test
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = archive.Close() }()
	go func() {
		for {
			conn, err := archive.Accept()
			if err != nil {
				return
			}
			visits.Add(1)
			_ = conn.Close()
		}
	}()
	address := "https://" + archive.Addr().String()
	w.sys.ArchiveOptions = []iarchive.Option{iarchive.WithArchiveURL(address), iarchive.WithS3URL(address), iarchive.WithRetry(iarchive.RetryPolicy{MaxAttempts: 1})}
	client, err := w.archiveClient(iarchive.Credentials{AccessKey: "a", SecretKey: "s"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = client.CheckKeys(t.Context())
	_, _, _ = client.Find(t.Context(), domain.Info{ID: "x", Extractor: "youtube", WebpageURL: "https://www.youtube.com/watch?v=x"})
	file := filepath.Join(t.TempDir(), "x.mp4")
	if err := os.WriteFile(file, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = client.Upload(t.Context(), domain.Item{Identifier: "youtube-x", Files: []domain.File{{Path: file, Name: "x.mp4", Size: 5}}})
	if visits.Load() < 3 {
		t.Errorf("archive.org was reached %d times", visits.Load())
	}
	if asked := proxy.Asked(); len(asked) != len(want) {
		t.Errorf("archive.org went through the route: %v", asked[len(want):])
	}
}

// TestSiteRequestsStopWithTheRoute: with the proxy gone nothing takes another way.
func TestSiteRequestsStopWithTheRoute(t *testing.T) {
	proxy := (&proxytest.Proxy{Scheme: "socks5"}).Start(t)
	w, cfg, paths := routedWiring(t, proxy)
	proxy.Stop()
	feed, err := w.channelFeed(cfg, paths)
	if err != nil {
		t.Fatal(err)
	}
	_, err = feed.Fetch(t.Context(), domain.Channel{ID: "UC1234567890123456789012"}, "", "")
	if !errors.Is(err, domain.ErrRouteDown) {
		t.Errorf("feed: %v", err)
	}
	links, err := w.linkCheck(cfg, paths, urlcheck.WithAllowGeneric(true))
	if err != nil {
		t.Fatal(err)
	}
	if err := links.Validate(t.Context(), "https://videos.example/v", true); !errors.Is(err, domain.ErrRouteDown) || errors.Is(err, domain.ErrUnsafeLink) {
		t.Errorf("link: %v", err)
	}
	for _, private := range []string{"https://127.0.0.1/", "https://192.168.1.1/", "https://nas.local/"} {
		if err := links.Validate(t.Context(), private, true); !errors.Is(err, domain.ErrUnsafeLink) {
			t.Errorf("%s: %v", private, err)
		}
	}
}

func TestLoginFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	open := domain.RouteFileOpen
	if runtime.GOOS == "windows" {
		open = ""
	}
	for name, tt := range map[string]struct {
		path string
		want domain.RouteProblem
	}{
		"good":           {write("good", "user\npass word\n", 0o600), ""},
		"windows":        {write("windows", "user\r\npass word\r\n", 0o400), ""},
		"open to others": {write("open", "user\npass word\n", 0o640), open},
		"one line":       {write("one", "user\n", 0o600), domain.RouteFileInvalid},
		"three lines":    {write("three", "user\npass\nmore\n", 0o600), domain.RouteFileInvalid},
		"too large":      {write("large", strings.Repeat("x", maxLoginFile+1), 0o600), domain.RouteFileInvalid},
		"missing":        {filepath.Join(dir, "missing"), domain.RouteFileMissing},
		"a directory":    {dir, domain.RouteFileMissing},
	} {
		user, password, problem := readLogin(tt.path)
		if problem != tt.want || problem == "" && (user != "user" || password != "pass word") || problem != "" && password != "" {
			t.Errorf("%s: %q, %q, %q", name, user, password, problem)
		}
	}
}

// TestABrokenRouteStaysInTheOrder: a route without its login must not vanish, or the
// downloads would go another way than the owner believes.
func TestABrokenRouteStaysInTheOrder(t *testing.T) {
	proxy := (&proxytest.Proxy{Scheme: "http"}).Start(t)
	w, cfg, paths := routedWiring(t, proxy)
	cfg.Routes.Named["home"] = config.Route{Type: "proxy", Address: proxy.URL().String(), LoginFile: "missing.login"}
	gate, err := w.routes(cfg, paths)
	if err != nil {
		t.Fatal(err)
	}
	var down *domain.RouteDownError
	if _, err := gate.Enter(t.Context(), nil, route.Use{Purpose: route.ForSite, Site: "youtube.com"}); !errors.As(err, &down) || down.Troubles[0].Problem != domain.RouteFileMissing {
		t.Errorf("error = %v", err)
	}
	items := w.routeItems(t.Context(), cfg, paths)
	if len(items) != 1 || items[0].OK || items[0].Optional || !strings.Contains(items[0].Hint, "routes") {
		t.Errorf("check = %+v", items)
	}
}

// vpnWiring returns a program whose only route, vpn, has the text as its file.
func vpnWiring(t *testing.T, text string, mode os.FileMode) (*wiring, config.Config, config.Paths) {
	t.Helper()
	w, cfg, paths := routedWiring(t, (&proxytest.Proxy{Scheme: "http"}).Start(t))
	file := filepath.Join(paths.Config, "vpn.conf")
	if err := errors.Join(os.WriteFile(file, []byte(text), 0o600), os.Chmod(file, mode)); err != nil {
		t.Fatal(err)
	}
	cfg.Routes.Order = []string{"vpn"}
	cfg.Routes.Named = map[string]config.Route{"vpn": {Type: "wireguard", File: "vpn.conf"}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	return w, cfg, paths
}

// TestSiteRequestsUseTheVPN: also the names of the sites are only known in the tunnel, and
// a second program beside the first uses the same one.
func TestSiteRequestsUseTheVPN(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hello") }))
	defer server.Close()
	peer := (&wgtest.Peer{Sites: map[string]string{"videos.example:80": server.Listener.Addr().String()}}).Start(t)
	witness := filepath.Join(t.TempDir(), "witness")
	w, cfg, paths := vpnWiring(t, peer.File(witness), 0o600)
	other := &wiring{sys: w.sys, shared: &sharedRoutes{}}
	defer func() { _ = other.closeRoutes() }()
	for name, program := range map[string]*wiring{"first": w, "second": other} {
		gate, err := program.routes(cfg, paths)
		if err != nil {
			t.Fatal(err)
		}
		client := http.Client{Transport: gate.Transport(route.TransportOptions{})}
		response, err := client.Get("http://videos.example/") //nolint:noctx // a test
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		text, _ := io.ReadAll(response.Body)
		if _ = response.Body.Close(); string(text) != "hello" {
			t.Errorf("%s: %q", name, text)
		}
	}
	feed, err := w.channelFeed(cfg, paths)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := feed.Fetch(t.Context(), domain.Channel{ID: "UC1234567890123456789012"}, "", ""); err == nil || errors.Is(err, domain.ErrRouteDown) {
		t.Errorf("feed: %v", err)
	}
	if asked := peer.Asked(); !slices.Contains(asked, "www.youtube.com") {
		t.Errorf("names in the tunnel: %v", asked)
	}

	var log strings.Builder
	desk, err := w.routeDesk(cfg, paths, nil)
	if err != nil {
		t.Fatal(err)
	}
	logIgnoredSettings(t.Context(), desk, slog.New(slog.NewTextHandler(&log, nil)))
	if text := log.String(); !strings.Contains(text, "PostUp, PostDown, Table") || strings.Contains(text, "iptables") {
		t.Errorf("log: %s", text)
	}
	if _, err := os.Stat(witness); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a command in the file ran: %v", err)
	}
	peer.Stop()
	list, _ := desk.List(t.Context(), app.LocalAdmin(), true)
	for _, secret := range peer.Secrets() {
		if strings.Contains(fmt.Sprintf("%+v %s", list, log.String()), secret) {
			t.Error("a key shows")
		}
	}
}

func TestVPNFiles(t *testing.T) {
	good := (&wgtest.Peer{}).Start(t).File("x")
	open := domain.RouteFileOpen
	if runtime.GOOS == "windows" {
		open = ""
	}
	for name, tt := range map[string]struct {
		text    string
		mode    os.FileMode
		change  func(*config.Route)
		problem domain.RouteProblem
		line    int
	}{
		"good":           {good, 0o600, nil, "", 0},
		"open to others": {good, 0o644, nil, open, 0},
		"missing":        {good, 0o600, func(r *config.Route) { r.File = "other.conf" }, domain.RouteFileMissing, 0},
		"too large":      {strings.Repeat("#", maxVPNFile+1), 0o600, nil, domain.RouteProfileInvalid, 0},
		"a mistake":      {strings.Replace(good, "PostUp", "PostUpp", 1), 0o600, nil, domain.RouteProfileInvalid, 6},
		"no DNS":         {strings.Replace(good, "DNS = ", "#", 1), 0o600, nil, domain.RouteDNSMissing, 0},
		"DNS in config":  {strings.Replace(good, "DNS = ", "#", 1), 0o600, func(r *config.Route) { r.DNS = []string{"10.9.0.1"} }, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			w, cfg, paths := vpnWiring(t, tt.text, tt.mode)
			given := cfg.Routes.Named["vpn"]
			if tt.change != nil {
				tt.change(&given)
			}
			cfg.Routes.Named["vpn"] = given
			gate, err := w.routes(cfg, paths)
			if err != nil {
				t.Fatal(err)
			}
			list, err := gate.Status(t.Context())
			if err != nil || len(list) != 1 || list[0].Problem != tt.problem || list[0].Line != tt.line || list[0].Kind != "wireguard" {
				t.Errorf("%+v, %v", list, err)
			}
		})
	}
}

// certificate looks like one, and like a key.
const certificate = "-----BEGIN X-----\nc2VjcmV0\n-----END X-----\n"

// writeProfile puts an OpenVPN profile into a folder, with files that it can name.
func writeProfile(t *testing.T, folder, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(folder, "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	for file, content := range map[string]string{
		"home.ovpn": text, "ca.crt": certificate, "keys/me.key": certificate, "keys/open.key": certificate, "login": "a\nb\n", "../outside.crt": certificate,
	} {
		mode := os.FileMode(0o600)
		if file == "ca.crt" || file == "keys/open.key" {
			mode = 0o644
		}
		if err := os.WriteFile(filepath.Join(folder, file), []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../outside.crt", filepath.Join(folder, "link.crt")); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
}

func TestOpenVPNFiles(t *testing.T) {
	const good = "client\ndev tun\nremote vpn.example 1194\nca ca.crt\nkey keys/me.key\nuser nobody\n"
	open := domain.RouteFileOpen
	if runtime.GOOS == "windows" {
		open = ""
	}
	for name, tt := range map[string]struct {
		text    string
		change  func(*config.Route)
		problem domain.RouteProblem
		line    int
	}{
		"good":            {good, nil, "", 0},
		"missing":         {good, func(r *config.Route) { r.File = "other.ovpn" }, domain.RouteFileMissing, 0},
		"open key":        {strings.Replace(good, "me.key", "open.key", 1), nil, open, 5},
		"absent key":      {strings.Replace(good, "me.key", "no.key", 1), nil, domain.RouteFileMissing, 5},
		"another folder":  {strings.Replace(good, "ca.crt", "../outside.crt", 1), nil, domain.RouteFileMissing, 4},
		"by a link":       {strings.Replace(good, "ca.crt", "link.crt", 1), nil, domain.RouteFileMissing, 4},
		"a script":        {good + "up /bin/sh\n", nil, domain.RouteProfileForbidden, 7},
		"a mistake":       {good + "frobnicate\n", nil, domain.RouteProfileInvalid, 7},
		"no login":        {good + "auth-user-pass\n", nil, domain.RouteLoginMissing, 0},
		"login beside":    {good + "auth-user-pass login\n", nil, "", 0},
		"login in config": {good + "auth-user-pass\n", func(r *config.Route) { r.LoginFile = "vpn/login" }, "", 0},
		"bad login file":  {good, func(r *config.Route) { r.LoginFile = "vpn/ca.crt" }, open, 0},
	} {
		t.Run(name, func(t *testing.T) {
			w, cfg, paths := vpnWiring(t, "", 0o600)
			writeProfile(t, filepath.Join(paths.Config, "vpn"), tt.text)
			given := config.Route{Type: "openvpn", File: "vpn/home.ovpn"}
			if tt.change != nil {
				tt.change(&given)
			}
			cfg.Routes.Named["vpn"] = given
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			gate, err := w.routes(cfg, paths)
			if err != nil {
				t.Fatal(err)
			}
			list, err := gate.Status(t.Context())
			if err != nil || len(list) != 1 || list[0].Problem != tt.problem || list[0].Line != tt.line || list[0].Kind != "openvpn" {
				t.Fatalf("%+v, %v", list, err)
			}
			if tt.problem == "" && (list[0].Via != "vpn.example:1194" || !slices.Equal(list[0].Ignored, []string{"user"})) {
				t.Errorf("%+v", list)
			}
		})
	}
}

func TestProxySettingAsARoute(t *testing.T) {
	proxy := (&proxytest.Proxy{Scheme: "http", User: "owner", Password: "p:a@s/s"}).Start(t)
	w, cfg, paths := routedWiring(t, proxy)
	cfg.Routes.Order, cfg.Routes.Named = []string{"proxy"}, nil
	address := proxy.URL()
	cfg.Proxy = strings.Replace(address.String(), "http://", "http://owner:p%3Aa%40s%2Fs@", 1)
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if fetch := siteFetch(cfg); fetch.Proxy != "" {
		t.Error("the options hold the address of the proxy although the gate decides")
	}
	gate, err := w.routes(cfg, paths)
	if err != nil {
		t.Fatal(err)
	}
	client := http.Client{Transport: gate.Transport(route.TransportOptions{})}
	response, err := client.Get("https://videos.example/") //nolint:noctx // a test
	if err == nil {
		_ = response.Body.Close()
	}
	if asked := proxy.Asked(); !slices.Equal(asked, []string{"videos.example:443"}) || errors.Is(err, domain.ErrRouteDown) {
		t.Errorf("asked for %v, %v", asked, err)
	}
	list, _ := gate.Status(t.Context())
	if text := fmt.Sprintf("%+v %v", list, err); strings.Contains(text, "p:a@s/s") || strings.Contains(text, "p%3Aa") {
		t.Errorf("the password shows: %s", text)
	}
}

func TestOneGateForTheProcess(t *testing.T) {
	proxy := (&proxytest.Proxy{Scheme: "http"}).Start(t)
	w, cfg, paths := routedWiring(t, proxy)
	first, err := w.routes(cfg, paths)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := w.routes(cfg, paths); again != first {
		t.Error("two parts of the program have routes of their own")
	}
	cfg.Routes.Order = nil
	if none, err := w.routes(cfg, paths); none != nil || err != nil {
		t.Errorf("without an order: %v, %v", none, err)
	}
	if routes, _ := w.siteRoutes(cfg, paths); routes != nil {
		t.Error("the interface holds a nil gate")
	}
}

// TestColabRefusesEveryProxy: nothing is contacted, and nothing goes on without a proxy
// that its user believes in.
func TestColabRefusesEveryProxy(t *testing.T) {
	proxy := (&proxytest.Proxy{Scheme: "http"}).Start(t)
	for name, sign := range map[string][2]string{"the notebook": {"YT2AORG_PLATFORM", "colab"}, "Google": {"COLAB_RELEASE_TAG", "release-colab_x"}} {
		for setting, change := range map[string]func(*config.Config){
			"routes": func(*config.Config) {},
			"direct": func(c *config.Config) { c.Routes.Order = []string{"direct"} },
			"proxy":  func(c *config.Config) { c.UseProxy(proxy.URL().String()) },
			"VPN": func(c *config.Config) {
				c.Routes.Order = []string{"vpn"}
				c.Routes.Named = map[string]config.Route{"vpn": {Type: "wireguard", File: "vpn.conf"}}
			},
			"OpenVPN": func(c *config.Config) {
				c.Routes.Order = []string{"vpn"}
				c.Routes.Named = map[string]config.Route{"vpn": {Type: "openvpn", File: "vpn.ovpn"}}
			},
		} {
			t.Run(name+" "+setting, func(t *testing.T) {
				w, cfg, paths := routedWiring(t, proxy)
				getenv := w.sys.Getenv
				w.sys.Getenv = func(key string) string {
					if key == sign[0] {
						return sign[1]
					}
					return getenv(key)
				}
				fakeYtDlp(t, w, paths)
				change(&cfg)
				for part, err := range map[string]error{
					"archive":   second(w.newRunner(t.Context(), cfg, paths, false, nil)),
					"jobs run":  second(w.newQueueRun(t.Context(), cfg, paths, cli.QueueRunOptions{})),
					"jobs add":  second(w.newJobService(t.Context(), cfg, paths)),
					"channels":  second(w.newChannelService(t.Context(), cfg, paths)),
					"routes":    second(w.newRoutes(t.Context(), cfg, paths)),
					"the feeds": second(w.channelFeed(cfg, paths)),
					"links":     second(w.linkCheck(cfg, paths)),
				} {
					if !errors.Is(err, domain.ErrRoutesForbidden) {
						t.Errorf("%s: %v", part, err)
					}
				}
				if _, _, err := w.buildDefaultServer(t.Context(), cfg, paths, slog.New(slog.DiscardHandler)); !errors.Is(err, domain.ErrRoutesForbidden) {
					t.Errorf("serve: %v", err)
				}
				if items := w.routeItems(t.Context(), cfg, paths); len(items) != 1 || items[0].OK || !strings.Contains(items[0].Detail, "Colab") {
					t.Errorf("check = %+v", items)
				}
			})
		}
	}
	if len(proxy.Asked()) != 0 {
		t.Errorf("the proxy was asked for %v", proxy.Asked())
	}
	w, _, paths := routedWiring(t, proxy)
	fakeYtDlp(t, w, paths)
	w.sys.Getenv = func(key string) string { return map[string]string{"YT2AORG_PLATFORM": "colab"}[key] }
	yt, err := w.newYtDlp(t.Context(), config.Default(), paths, nil)
	if err != nil {
		t.Fatalf("without a proxy: %v", err)
	}
	if _, err := yt.Probe(t.Context(), "https://youtu.be/x", domain.FetchOptions{Proxy: proxy.URL().String()}); !errors.Is(err, domain.ErrRoutesForbidden) {
		t.Errorf("--proxy of jobs add: %v", err)
	}
}
