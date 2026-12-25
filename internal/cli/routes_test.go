package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeproxy/proxytest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routetest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routewg/wgtest"
	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

const routedConfig = `
routes:
  order: [home, office]
  named:
    home: {type: proxy, address: "http://proxy.example:1"}
    office: {type: proxy, address: "http://proxy.example:2"}
`

// routesHarness runs the command with real routes over the proxies of the test.
type routesHarness struct {
	t      *testing.T
	deps   Deps
	closed int
}

func newRoutesHarness(t *testing.T, content string, desk *app.RouteDesk) *routesHarness {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &routesHarness{t: t}
	h.deps = Deps{
		Paths: func() (config.Paths, error) { return config.Paths{Config: dir, Data: dir}, nil },
		NewRoutes: func(context.Context, config.Config, config.Paths) (*Routes, error) {
			return &Routes{Desk: desk, Close: func() error { h.closed++; return nil }}, nil
		},
	}
	return h
}

func (h *routesHarness) run(want int, args ...string) string {
	h.t.Helper()
	var out strings.Builder
	if code := Execute(h.t.Context(), append([]string{"--lang", "en"}, args...), &out, &out, buildinfo.Info{}, h.deps); code != want {
		h.t.Errorf("%v: exit code %d, want %d\n%s", args, code, want, out.String())
	}
	return out.String()
}

func wantText(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(got, part) {
			t.Errorf("%q is missing in\n%s", part, got)
		}
	}
}

func TestRoutesCommand(t *testing.T) {
	home, office := (&proxytest.Proxy{Scheme: "http"}).Start(t), (&proxytest.Proxy{Scheme: "http", User: "u", Password: "MARKER"}).Start(t)
	routes := routetest.New(t, routetest.Line{Name: "home", Proxy: home}, routetest.Line{Name: "office", Proxy: office})
	h := newRoutesHarness(t, routedConfig, &app.RouteDesk{Gate: routes.Gate})
	office.Stop()
	if err := routes.Store.SaveRouteRest(t.Context(), domain.RouteRest{
		Route: "home", Site: "youtube.com", Until: time.Now().Add(time.Hour), Strikes: 1, Since: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	out := h.run(ExitOK, "routes")
	wantText(t, out, "1. home: proxy "+home.Host()+", works", "rests for youtube.com", "2. office: proxy", "does not answer",
		"Nothing connects directly", "never use a route")
	if strings.Contains(out, "MARKER") || len(home.Asked()) != 0 {
		t.Errorf("asked %v\n%s", home.Asked(), out)
	}
	var line routeLine
	if err := json.Unmarshal([]byte(strings.Split(h.run(ExitOK, "routes", "--json"), "\n")[0]), &line); err != nil || line.Name != "home" || line.State != "up" || len(line.Rests) != 1 {
		t.Errorf("line %+v, %v", line, err)
	}

	wantText(t, h.run(ExitOK, "routes", "off", "home"), "home is switched off")
	wantText(t, h.run(ExitOK, "routes"), "1. home: proxy", "switched off")
	wantText(t, h.run(ExitOK, "routes", "off", "office"), "All routes are switched off")
	wantText(t, h.run(ExitOK, "routes", "on", "home"), "switched on")
	wantText(t, h.run(ExitError, "routes", "on", "other"), "no route of this name")
	if h.closed != 7 {
		t.Errorf("closed %d times", h.closed)
	}
}

func TestRoutesCommandWithVPNs(t *testing.T) {
	routes := routetest.New(t,
		routetest.Line{Given: &route.Line{Name: "home", Kind: route.WireGuard, Problem: domain.RouteProfileInvalid, FileLine: 7}},
		routetest.Line{Name: "office", VPN: (&wgtest.Peer{}).Start(t)},
	)
	h := newRoutesHarness(t, routedConfig, &app.RouteDesk{Gate: routes.Gate})
	out := h.run(ExitOK, "routes")
	wantText(t, out, "1. home: WireGuard, cannot be used", "has a mistake", "(line 7)", "2. office: WireGuard 127.0.0.1:", ", works",
		"without effect in its file: PostUp, PostDown, Table. No command runs")
	lines := strings.Split(h.run(ExitOK, "routes", "--json"), "\n")
	var first, second routeLine
	if err := errors.Join(json.Unmarshal([]byte(lines[0]), &first), json.Unmarshal([]byte(lines[1]), &second)); err != nil || first.Line != 7 || len(second.Ignored) != 3 {
		t.Errorf("%+v, %+v, %v", first, second, err)
	}
}

func TestRoutesTestCommand(t *testing.T) {
	works, broken := (&proxytest.Proxy{Scheme: "http"}).Start(t), (&proxytest.Proxy{Scheme: "http"}).Start(t)
	broken.Stop()
	routes := routetest.New(t, routetest.Line{Name: "home", Proxy: works}, routetest.Line{Name: "office", Proxy: broken})
	var asked []string
	h := newRoutesHarness(t, routedConfig, &app.RouteDesk{Gate: routes.Gate, Check: route.Check{
		Probe: func(_ context.Context, link string, ticket *domain.RouteTicket) error {
			name, _ := ticket.Route()
			asked = append(asked, name+" "+link)
			return errors.New("no answer")
		},
	}})
	wantText(t, h.run(ExitOK, "routes", "test", "home"), "home works")
	if len(asked) != 0 {
		t.Errorf("a video site was asked without --site: %v", asked)
	}
	wantText(t, h.run(ExitIncomplete, "routes", "test"), "home works", "office does not work: the proxy or VPN server does not answer")
	wantText(t, h.run(ExitIncomplete, "routes", "test", "home", "--site", "https://youtu.be/x"), "asks youtube.com once", "did not answer as hoped")
	if len(asked) != 1 || asked[0] != "home https://youtu.be/x" {
		t.Errorf("asked %v", asked)
	}
	wantText(t, h.run(ExitIncomplete, "routes", "test", "office", "--json"), `"ok":false`, `"problem":"unreachable"`)
}

func TestRoutesCommandWithoutRoutes(t *testing.T) {
	h := newRoutesHarness(t, "", &app.RouteDesk{})
	wantText(t, h.run(ExitOK, "routes"), "connect directly")
	wantText(t, h.run(ExitError, "routes", "test"), "No routes are set up")
	wantText(t, h.run(ExitError, "routes", "off", "home"), "No routes are set up")
	h = newRoutesHarness(t, "proxy: http://proxy.example:1\n", &app.RouteDesk{})
	wantText(t, h.run(ExitOK, "routes"), "use the setting proxy")
	h.deps.NewRoutes = func(context.Context, config.Config, config.Paths) (*Routes, error) {
		return nil, domain.ErrRoutesForbidden
	}
	wantText(t, h.run(ExitError, "routes"), "Google Colab", "a server or computer of your own")
}

// TestFlagsForOneCommand: the settings that reach the engine, for --proxy and --route.
func TestFlagsForOneCommand(t *testing.T) {
	h := newRoutesHarness(t, routedConfig, nil)
	var got config.Config
	var fetch domain.FetchOptions
	h.deps.NewRunner = func(_ context.Context, cfg config.Config, _ config.Paths, _ bool, _ func(app.Event)) (Runner, error) {
		got = cfg
		return runnerFunc(func(_ context.Context, _ []string, opts app.Options) (app.Report, error) {
			fetch = opts.Fetch
			return app.Report{}, nil
		}), nil
	}
	for _, tt := range []struct {
		args  []string
		order string
		proxy string
	}{
		{nil, "home office", ""},
		{[]string{"--route", "office"}, "office", ""},
		{[]string{"--proxy", "http://other.example:3"}, "", "http://other.example:3"},
	} {
		h.run(ExitOK, append([]string{"archive", "https://youtu.be/jNQXAC9IVRw"}, tt.args...)...)
		if order := strings.Join(got.Routes.Order, " "); order != tt.order || got.Proxy != tt.proxy || fetch.Proxy != tt.proxy {
			t.Errorf("%v: order %q, proxy %q, in the options %q", tt.args, order, got.Proxy, fetch.Proxy)
		}
	}
	wantText(t, h.run(ExitError, "archive", "https://youtu.be/x", "--route", "other"), "not in routes.order")
	h.run(ExitError, "archive", "https://youtu.be/x", "--route", "home", "--proxy", "http://other.example:3")
}

type runnerFunc func(context.Context, []string, app.Options) (app.Report, error)

func (f runnerFunc) ArchiveMany(ctx context.Context, urls []string, opts app.Options) (app.Report, error) {
	return f(ctx, urls, opts)
}

func TestEveryRouteTextExists(t *testing.T) {
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, problem := range domain.RouteProblems() {
		keys = append(keys, "route.problem."+string(problem))
	}
	for _, kind := range route.Kinds() {
		keys = append(keys, "route.kind."+string(kind))
	}
	for _, state := range []domain.RouteState{domain.RouteUnused, domain.RouteUp, domain.RouteDown, domain.RouteBroken, domain.RouteIsOff} {
		keys = append(keys, "route.state."+string(state))
	}
	for _, lang := range i18n.Supported() {
		for _, key := range keys {
			if bundle.T(lang, key, nil) == key {
				t.Errorf("%s: %s has no text", lang, key)
			}
		}
	}
}
