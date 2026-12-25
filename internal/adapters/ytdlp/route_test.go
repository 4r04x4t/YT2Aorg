package ytdlp

import (
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeproxy/proxytest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routetest"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

// proxies returns running proxies that reach nothing.
func proxies(t *testing.T, names ...string) []routetest.Line {
	t.Helper()
	var lines []routetest.Line
	for _, name := range names {
		lines = append(lines, routetest.Line{Name: name, Proxy: (&proxytest.Proxy{Scheme: "http", User: "owner", Password: "MARKER"}).Start(t)})
	}
	return lines
}

// TestEveryRunGoesThroughTheRoute looks at every way to start yt-dlp: each gets the
// loopback proxy, and none of them the address of the real one.
func TestEveryRunGoesThroughTheRoute(t *testing.T) {
	calls := map[string]func(*Runner, domain.FetchOptions) error{
		"entries": func(r *Runner, o domain.FetchOptions) error {
			_, err := r.Entries(t.Context(), videoURL, o)
			return err
		},
		"probe": func(r *Runner, o domain.FetchOptions) error { _, err := r.Probe(t.Context(), videoURL, o); return err },
		"download": func(r *Runner, o domain.FetchOptions) error {
			_, err := r.Download(t.Context(), videoURL, t.TempDir(), o)
			return err
		},
		"comments": func(r *Runner, o domain.FetchOptions) error {
			_, _ = r.Comments(t.Context(), ports.CommentsRequest{URL: videoURL, Dir: t.TempDir(), Fetch: o})
			return nil // the fake writes no comments
		},
		"chat": func(r *Runner, o domain.FetchOptions) error {
			_, _ = r.ChatReplay(t.Context(), ports.ChatReplayRequest{Info: domain.Info{WebpageURL: videoURL, Raw: []byte("{}")}, Dir: t.TempDir(), Fetch: o})
			return nil
		},
		"details": func(r *Runner, o domain.FetchOptions) error {
			_, _ = r.Details(t.Context(), ports.DetailsRequest{URL: videoURL, Dir: t.TempDir(), Fetch: o})
			return nil
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			lines := proxies(t, "home")
			routes := routetest.New(t, lines...)
			r, f := newFake(t, fakeConfig{Default: sessionResponse(name)}, Options{TempDir: t.TempDir(), Routes: routes.Gate})
			if err := call(r, domain.FetchOptions{}); err != nil {
				t.Fatal(err)
			}
			configs := f.configs()
			if len(configs) != 1 {
				t.Fatalf("config files = %+v", configs)
			}
			address, err := url.Parse(strings.Trim(strings.TrimPrefix(strings.TrimSpace(configs[0].Content), "--proxy "), "'"))
			if err != nil || address.Scheme != "http" || address.Hostname() != "127.0.0.1" || address.User == nil || address.Host == lines[0].Proxy.Host() {
				t.Errorf("proxy = %q", configs[0].Content)
			}
			password, _ := address.User.Password()
			for _, arg := range slices.Concat(f.calls()...) {
				if strings.Contains(arg, password) || strings.Contains(arg, "MARKER") {
					t.Errorf("an argument holds a password: %q", arg)
				}
			}
			response, err := (&http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(address)}}).Get("http://video.example.org/") //nolint:noctx // a test
			if err != nil || response.StatusCode != http.StatusProxyAuthRequired {
				t.Errorf("the address still works after the run: %v", err)
			}
			if err == nil {
				_ = response.Body.Close()
			}
		})
	}
}

// TestNoRunWithoutARoute: yt-dlp is not even started when no route works.
func TestNoRunWithoutARoute(t *testing.T) {
	lines := proxies(t, "home", "office")
	routes := routetest.New(t, lines...)
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}}, Options{Routes: routes.Gate})
	for _, line := range lines {
		line.Proxy.Stop()
	}
	if _, err := r.Probe(t.Context(), videoURL, domain.FetchOptions{}); !errors.Is(err, domain.ErrRouteDown) {
		t.Errorf("error = %v", err)
	}
	if calls := f.calls(); len(calls) != 0 {
		t.Errorf("yt-dlp ran: %q", calls)
	}
}

func TestDirectOnlyWhenListed(t *testing.T) {
	lines := proxies(t, "home")
	lines[0].Proxy.Stop()
	routes := routetest.New(t, lines[0], routetest.Line{Name: "direct"})
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}}, Options{Routes: routes.Gate})
	if _, err := r.Probe(t.Context(), videoURL, domain.FetchOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(f.calls()) != 1 || len(f.configs()) != 0 {
		t.Errorf("calls %q, config files %+v", f.calls(), f.configs())
	}
}

// TestALoginNeverReachesAStranger: every form of login counts, whatever the caller says.
func TestALoginNeverReachesAStranger(t *testing.T) {
	stranger := proxies(t, "public")[0]
	stranger.Kind = route.Public
	routes := routetest.New(t, stranger)
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}}, Options{TempDir: t.TempDir(), Routes: routes.Gate})
	for name, tt := range map[string]struct {
		address string
		fetch   domain.FetchOptions
	}{
		"cookies file":   {videoURL, domain.FetchOptions{CookiesFile: writeCookies(t)}},
		"stored session": {videoURL, domain.FetchOptions{Session: domain.SessionRef{ID: "s"}}},
		"in the address": {"https://user:secret@example.org/v", domain.FetchOptions{}},
		"no encryption":  {"http://example.org/v", domain.FetchOptions{}},
	} {
		if _, err := r.Probe(t.Context(), tt.address, tt.fetch); !errors.Is(err, domain.ErrRouteNotAllowed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.calls()) != 0 {
		t.Errorf("yt-dlp ran: %q", f.calls())
	}
	if _, err := r.Probe(t.Context(), videoURL, domain.FetchOptions{}); err != nil {
		t.Errorf("without a login: %v", err)
	}
}

func TestBotCheckChangesTheRoute(t *testing.T) {
	routes := routetest.New(t, proxies(t, "home", "office")...)
	botCheck := fakeResponse{Stderr: "ERROR: [youtube] x: Sign in to confirm you're not a bot\n", Exit: 1}
	r, f := newFake(t, fakeConfig{Default: botCheck}, Options{Routes: routes.Gate})
	for _, want := range []string{"home", "office"} {
		ticket := domain.NewRouteTicket()
		if _, err := r.Probe(t.Context(), videoURL, domain.FetchOptions{Route: ticket}); !errors.Is(err, domain.ErrBotCheck) {
			t.Fatal(err)
		}
		if got, _ := ticket.Route(); got != want {
			t.Errorf("route = %q, want %q", got, want)
		}
	}
	if _, err := r.Probe(t.Context(), videoURL, domain.FetchOptions{}); !errors.As(err, new(*domain.RoutesRestError)) {
		t.Errorf("with every route resting: %v", err)
	}
	if len(f.calls()) != 2 {
		t.Errorf("%d requests, want one for each route", len(f.calls()))
	}
}

func TestBotCheckAmongTheCommentsCounts(t *testing.T) {
	routes := routetest.New(t, proxies(t, "home")...)
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stderr: "WARNING: [youtube] Sign in to confirm you're not a bot\n", Sleep: "20s"}}, Options{Routes: routes.Gate})
	if _, err := r.Comments(t.Context(), ports.CommentsRequest{URL: videoURL, Dir: t.TempDir()}); !errors.Is(err, domain.ErrBotCheck) {
		t.Errorf("error = %v", err)
	}
	if rests := routes.Rests(t); len(rests) != 1 || rests[0].Site != "youtube.com" {
		t.Errorf("rests = %+v", rests)
	}
}

func TestFormatsThatWouldLeaveTheRoute(t *testing.T) {
	filter := `[protocol~="` + carried + `"]`
	for name, lines := range map[string][]routetest.Line{"proxy": proxies(t, "home"), "direct": {{Name: "direct"}}} {
		for _, streams := range []domain.StreamMode{domain.StreamsMux, domain.StreamsSeparate} {
			r, f := newFake(t, fakeConfig{Default: downloadedVideo()}, Options{Routes: routetest.New(t, lines...).Gate})
			_, _ = r.Download(t.Context(), videoURL, t.TempDir(), domain.FetchOptions{Streams: streams}) // separate files have other names
			want := map[domain.StreamMode]string{domain.StreamsMux: "bv*+ba/b", domain.StreamsSeparate: "bv*,ba"}[streams]
			if name == "proxy" {
				want = "(" + want + ")" + filter
			}
			if got := argValue(f.calls()[0], "-f"); got != want {
				t.Errorf("%s: -f %q, want %q", name, got, want)
			}
		}
	}
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stderr: "ERROR: [generic] x: Requested format is not available. Use --list-formats\n", Exit: 1}},
		Options{Routes: routetest.New(t, proxies(t, "home")...).Gate})
	if _, err := r.Download(t.Context(), videoURL, t.TempDir(), domain.FetchOptions{}); !errors.Is(err, domain.ErrRouteNotAllowed) {
		t.Errorf("a site with such formats only: %v", err)
	}
}

func TestProxyFlagReplacesTheRoutes(t *testing.T) {
	routes := routetest.New(t, proxies(t, "home")...)
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}}, Options{Routes: routes.Gate})
	if _, err := r.Probe(t.Context(), videoURL, domain.FetchOptions{Proxy: secretProxy}); err != nil {
		t.Fatal(err)
	}
	if got := f.configs()[0].Content; got != "--proxy '"+secretProxy+"'\n" {
		t.Errorf("config = %q", got)
	}
}

func TestRefusedProxies(t *testing.T) {
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}}, Options{RefuseProxies: domain.ErrRoutesForbidden})
	if _, err := r.Probe(t.Context(), videoURL, domain.FetchOptions{Proxy: secretProxy}); !errors.Is(err, domain.ErrRoutesForbidden) || len(f.calls()) != 0 {
		t.Errorf("error %v, calls %q", err, f.calls())
	}
	if _, err := r.Probe(t.Context(), videoURL, domain.FetchOptions{}); err != nil {
		t.Errorf("without a proxy: %v", err)
	}
}

// TestLiveGoesThroughTheRoute records with the fake tools: the processes of the media, the
// probes and the chat all get the loopback proxy, and formats that would leave it are out.
func TestLiveGoesThroughTheRoute(t *testing.T) {
	routes := routetest.New(t, proxies(t, "home")...)
	s := newLiveSetup(t, []fakeRun{quiet(3)}, []fakeRun{quiet(3)})
	s.request.Fetch.Route = domain.NewRouteTicket()
	s.options.Routes = routes.Gate
	for selector, format := range maps.Clone(s.site.Formats) {
		s.site.Formats["("+selector+")"+`[protocol~="`+carried+`"]`] = format
		delete(s.site.Formats, selector) // the recorder must not ask for it any more
	}
	s.mustRecord()
	calls := s.calls("yt-dlp")
	if len(calls) == 0 {
		t.Fatal("yt-dlp did not run")
	}
	for _, call := range calls {
		if argValue(call.Args, "--config-locations") == "" {
			t.Errorf("without the route: %q", call.Args)
		}
		if selector := argValue(call.Args, "-f"); selector != "" && !strings.HasSuffix(selector, `"]`) {
			t.Errorf("-f %q", selector)
		}
	}
}

func TestFeedGoesThroughTheRoute(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2.0,\na.ts\n#EXT-X-ENDLIST\n"))
	}))
	defer site.Close()
	proxy := (&proxytest.Proxy{Scheme: "socks5", Sites: map[string]string{"media.test:80": site.Listener.Addr().String()}}).Start(t)
	routes := routetest.New(t, routetest.Line{Name: "home", Proxy: proxy})
	r := New(Options{Routes: routes.Gate})
	format := liveFormat{Address: "http://media.test/list.m3u8", Protocol: "m3u8_native"}
	list, err := r.readStored(t.Context(), format, videoURL, domain.FetchOptions{}, quickLimits())
	if err != nil || !list.Ended || list.Length != 2*time.Second {
		t.Errorf("list %+v, %v", list, err)
	}
	proxy.Stop()
	before := len(proxy.Asked())
	if _, err := r.readStored(t.Context(), format, videoURL, domain.FetchOptions{}, quickLimits()); err == nil || len(proxy.Asked()) != before {
		t.Errorf("without the proxy: %v", err)
	}
}

// TestSelectorOfTheRealYtDlp needs no network: yt-dlp only chooses from a file.
func TestSelectorOfTheRealYtDlp(t *testing.T) {
	program, err := exec.LookPath("yt-dlp")
	if err != nil {
		t.Skip("yt-dlp is not installed")
	}
	const formats = `{"id":"x","title":"t","extractor":"generic","extractor_key":"Generic","webpage_url":"https://video.test/","formats":[
		{"format_id":"rtmp","url":"rtmp://video.test/a","ext":"flv","height":2000,"vcodec":"h264","acodec":"aac"},
		{"format_id":"rtsp","url":"rtsp://video.test/a","ext":"mp4","height":1990,"vcodec":"h264","acodec":"aac"},
		{"format_id":"mms","url":"mms://video.test/a","ext":"wmv","height":1980,"vcodec":"h264","acodec":"aac"},
		{"format_id":"ws","url":"wss://video.test/a","protocol":"websocket_frag","ext":"mp4","height":1970,"vcodec":"h264","acodec":"aac"},
		{"format_id":"new","url":"quic://video.test/a","protocol":"a_new_one","ext":"mp4","height":1960,"vcodec":"h264","acodec":"aac"},
		{"format_id":"v","url":"https://video.test/v","ext":"mp4","height":720,"vcodec":"h264","acodec":"none"},
		{"format_id":"a","url":"https://video.test/a","ext":"m4a","vcodec":"none","acodec":"aac"},
		{"format_id":"hls","url":"https://video.test/a.m3u8","ext":"mp4","height":360,"vcodec":"h264","acodec":"aac"}]}`
	file := t.TempDir() + "/info.json"
	if err := os.WriteFile(file, []byte(formats), 0o600); err != nil {
		t.Fatal(err)
	}
	gate := routetest.New(t, proxies(t, "home")...).Gate
	pass, err := gate.Enter(t.Context(), nil, route.Use{Purpose: route.ForSite, Site: "video.test"})
	if err != nil {
		t.Fatal(err)
	}
	for selector, want := range map[string]string{
		"bv*+ba/b": "v+a", "bv*,ba": "v\na", exactFormat("hls"): "hls", exactFormat("rtmp"): "",
		exactFormat("v") + "+" + exactFormat("a"): "v+a",
	} {
		args := (&way{pass: pass}).args([]string{"--ignore-config", "--quiet", "--simulate", "--print", "format_id", "--load-info-json", file, "-f", selector})
		out, _ := exec.CommandContext(t.Context(), program, args...).Output() //nolint:gosec // the installed yt-dlp
		if got := strings.TrimSpace(string(out)); got != want {
			t.Errorf("%s selects %q, want %q", selector, got, want)
		}
	}
}

func TestLoginOfTheLoopbackProxyIsHidden(t *testing.T) {
	routes := routetest.New(t, proxies(t, "home")...)
	pass, err := routes.Enter(t.Context(), nil, route.Use{Purpose: route.ForSite, Site: "youtube.com"})
	if err != nil {
		t.Fatal(err)
	}
	shown := (redactor{}).redact("Unable to connect to proxy " + pass.Proxy())
	if !strings.HasPrefix(shown, "Unable to connect to proxy http://****@127.0.0.1:") || strings.Count(shown, "****") != 1 {
		t.Errorf("shown: %q", shown)
	}
}
