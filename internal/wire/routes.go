package wire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routefront"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeproxy"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeshare"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routewg"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/rss"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/urlcheck"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

const (
	// maxLoginFile bounds the file with the user name and password of a proxy.
	maxLoginFile = 4 << 10
	// maxVPNFile bounds the settings of a VPN.
	maxVPNFile = 64 << 10
)

// onColab reports whether the program runs on Google Colab. The notebook of the project
// says so itself; COLAB_RELEASE_TAG is what Google's own code there reads.
func (w *wiring) onColab() bool {
	getenv := w.sys.Getenv
	return getenv != nil && (getenv("YT2AORG_PLATFORM") == "colab" || getenv("COLAB_RELEASE_TAG") != "")
}

// refuseProxies returns why no proxy may be used on this computer, or nil.
func (w *wiring) refuseProxies() error {
	if w.onColab() {
		return domain.ErrRoutesForbidden
	}
	return nil
}

// sharedRoutes is the gate of the process: the state of a route is one for all its parts.
type sharedRoutes struct {
	mu    sync.Mutex
	gate  *route.Gate
	of    routeSettings
	close []io.Closer
}

// routeSettings are the settings that a gate was made from.
type routeSettings struct {
	routes        config.Routes
	proxy, folder string
}

// routes returns the gate that permits the use of routes, or nil when the settings name
// none. It is the only place that makes one, and the place where Google Colab refuses
// every proxy: the program must not go on without the route that its user believes in.
func (w *wiring) routes(cfg config.Config, paths config.Paths) (*route.Gate, error) {
	if cfg.UsesRoutes() || cfg.Proxy != "" {
		if err := w.refuseProxies(); err != nil {
			return nil, err
		}
	}
	if !cfg.UsesRoutes() {
		return nil, nil
	}
	if w.shared == nil {
		w.shared = &sharedRoutes{}
	}
	s := w.shared
	s.mu.Lock()
	defer s.mu.Unlock()
	settings := routeSettings{routes: cfg.Routes, proxy: cfg.Proxy, folder: paths.Data}
	if s.gate != nil && reflect.DeepEqual(s.of, settings) {
		return s.gate, nil
	}
	front := &routefront.Front{}
	lines, err := routeLines(cfg, paths, front)
	if err != nil {
		return nil, err
	}
	database, err := jobDatabasePath(cfg.Server.Database, paths.Data)
	if err != nil {
		return nil, err
	}
	store := &routeStore{path: database, now: w.sys.Now}
	gate, err := route.New(route.Options{
		Lines: lines, Store: store, Front: front, Rest: app.RouteRest, Now: w.sys.Now,
		OnErr: func(err error) {
			if logger, logErr := w.serverLogger(cfg); logErr == nil {
				logger.Warn("the rest of a route could not be stored", "error", err)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	s.gate, s.of = gate, settings
	s.close = append(s.close, gate, front, store)
	return gate, nil
}

// closeRoutes ends all routes of the process.
func (w *wiring) closeRoutes() error {
	if w.shared == nil {
		return nil
	}
	w.shared.mu.Lock()
	defer w.shared.mu.Unlock()
	var errs []error
	for _, part := range w.shared.close {
		errs = append(errs, part.Close())
	}
	w.shared.gate, w.shared.close = nil, nil
	return errors.Join(errs...)
}

// siteRoutes is routes for the parts that only ask what a bot check means. The interface
// is nil when there are none.
func (w *wiring) siteRoutes(cfg config.Config, paths config.Paths) (app.SiteRoutes, error) {
	gate, err := w.routes(cfg, paths)
	if err != nil || gate == nil {
		return nil, err
	}
	return gate, nil
}

// routeLines turns the settings into routes. A route that lacks something is still one of
// them, with its problem: it must not vanish from the order unnoticed.
func routeLines(cfg config.Config, paths config.Paths, front ports.RouteFront) ([]route.Line, error) {
	var lines []route.Line
	for _, name := range cfg.Routes.Order {
		line := route.Line{Name: name, Kind: route.Direct}
		var err error
		switch {
		case name == config.RouteDirect:
		case cfg.Routes.Named[name].Type == config.RouteTypeWireGuard:
			line, err = wireGuardLine(name, cfg.Routes.Named[name], paths, front)
		default:
			line, err = proxyLine(name, cfg, paths)
		}
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	return lines, nil
}

func proxyLine(name string, cfg config.Config, paths config.Paths) (route.Line, error) {
	line := route.Line{Name: name, Kind: route.Proxy}
	opts := routeproxy.Options{Name: name}
	raw := cfg.Routes.Named[name].Address
	if name == config.RouteProxy {
		raw = cfg.Proxy
	}
	address, err := url.Parse(raw)
	if err != nil {
		return line, fmt.Errorf("%w: the address of the route %s", config.ErrInvalid, name) // err would show its password
	}
	if login := address.User; login != nil { // only the setting proxy may have one
		opts.User = login.Username()
		opts.Password, _ = login.Password()
	}
	opts.Address = &url.URL{Scheme: address.Scheme, Host: address.Host}
	if file := cfg.Routes.Named[name].LoginFile; file != "" {
		opts.User, opts.Password, line.Problem = readLogin(belowConfig(file, paths))
	}
	runtime, err := routeproxy.New(opts)
	if err != nil {
		return line, fmt.Errorf("%w: route %s: %w", config.ErrInvalid, name, err)
	}
	line.Via, line.Runtime = runtime.Via(), runtime
	return line, nil
}

// wireGuardLine opens no tunnel: that happens when the route is needed. The programs of
// the user share it, because the VPN server serves each key once only.
func wireGuardLine(name string, given config.Route, paths config.Paths, front ports.RouteFront) (route.Line, error) {
	line := route.Line{Name: name, Kind: route.WireGuard}
	opts := routewg.Options{Name: name}
	for _, server := range given.DNS {
		address, err := netip.ParseAddr(server)
		if err != nil {
			return line, fmt.Errorf("%w: routes.named.%s.dns", config.ErrInvalid, name)
		}
		opts.DNS = append(opts.DNS, address)
	}
	if opts.File, line.Problem = readSecret(belowConfig(given.File, paths), maxVPNFile); line.Problem != "" {
		if line.Problem == domain.RouteFileInvalid { // too large
			line.Problem = domain.RouteProfileInvalid
		}
		return line, nil
	}
	tunnel, err := routewg.New(opts)
	var refusal *routewg.Refusal
	if errors.As(err, &refusal) {
		line.Problem, line.FileLine = refusal.Problem, refusal.Line
		return line, nil
	}
	if err != nil {
		return line, err
	}
	line.Via, line.Ignored = tunnel.Via(), tunnel.Ignored()
	line.Runtime = routeshare.New(routeshare.Options{Name: name, Folder: filepath.Join(paths.Data, "routes"), Route: tunnel, Front: front})
	return line, nil
}

// logIgnoredSettings tells once per start which settings of VPN files do nothing here.
func logIgnoredSettings(ctx context.Context, desk *app.RouteDesk, logger *slog.Logger) {
	list, err := desk.List(ctx, app.LocalAdmin(), false)
	if err != nil {
		logger.Warn("the routes cannot be read", "error", err)
	}
	for _, status := range list {
		if len(status.Ignored) > 0 {
			logger.Warn("settings in the file of a route have no effect: YT2Aorg runs no commands and does not change the network of the computer",
				"route", status.Name, "settings", strings.Join(status.Ignored, ", "))
		}
	}
}

// belowConfig returns the path of a file that the settings name.
func belowConfig(file string, paths config.Paths) string {
	if filepath.IsAbs(file) {
		return file
	}
	return filepath.Join(paths.Config, file)
}

// readSecret reads a file with passwords or keys. problem says why it cannot be used; the
// text of an error could quote it.
func readSecret(path string, limit int64) (text string, problem domain.RouteProblem) {
	file, err := os.Open(path) // #nosec G304 -- the file that the owner names in the settings
	if err != nil {
		return "", domain.RouteFileMissing
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	switch {
	case err != nil || !info.Mode().IsRegular():
		return "", domain.RouteFileMissing
	case !ownerOnly(info):
		return "", domain.RouteFileOpen
	case info.Size() > limit:
		return "", domain.RouteFileInvalid
	}
	read, err := io.ReadAll(io.LimitReader(file, limit))
	if err != nil {
		return "", domain.RouteFileMissing
	}
	return string(read), ""
}

// readLogin reads a user name and a password on two lines.
func readLogin(path string) (user, password string, problem domain.RouteProblem) {
	text, problem := readSecret(path, maxLoginFile)
	if problem != "" {
		return "", "", problem
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n")
	if len(lines) != 2 || lines[0] == "" || lines[1] == "" {
		return "", "", domain.RouteFileInvalid
	}
	return lines[0], lines[1], ""
}

// siteFetch returns the options with which every part of the program asks a video site.
// With routes there is no proxy in them: whoever asks has to go through the gate.
func siteFetch(cfg config.Config) domain.FetchOptions {
	fetch := domain.FetchOptions{
		CookiesFile:   cfg.Cookies,
		Proxy:         cfg.Proxy,
		Streams:       domain.StreamMode(cfg.Streams),
		SleepRequests: cfg.RateLimit.SleepRequests.Std(),
	}
	if cfg.UsesRoutes() {
		fetch.Proxy = ""
	}
	return fetch
}

// siteTransport returns the transport for the requests that the program makes to video
// sites itself.
func (w *wiring) siteTransport(cfg config.Config, paths config.Paths, opts route.TransportOptions) (http.RoundTripper, error) {
	gate, err := w.routes(cfg, paths)
	if err != nil {
		return nil, err
	}
	if gate == nil {
		return proxyTransport(cfg.Proxy)
	}
	return gate.Transport(opts), nil
}

// linkCheck returns the check of links to unknown sites.
func (w *wiring) linkCheck(cfg config.Config, paths config.Paths, opts ...urlcheck.Option) (*urlcheck.Checker, error) {
	gate, err := w.routes(cfg, paths)
	if err != nil {
		return nil, err
	}
	if gate != nil {
		opts = append(opts, urlcheck.WithRoutes(func(direct http.RoundTripper) http.RoundTripper {
			return gate.Transport(route.TransportOptions{Direct: direct})
		}))
	}
	return urlcheck.New(opts...), nil
}

// siteWays are the parts of the server that reach video sites, or tell how.
type siteWays struct {
	// routes is nil when none are set up; the desk is there in any case.
	routes app.SiteRoutes
	desk   *app.RouteDesk
	feed   *rss.Client
	// links checks what users send, and sources the channels that they have added.
	links, sources *urlcheck.Checker
}

func (w *wiring) newSiteWays(cfg config.Config, paths config.Paths) (ways siteWays, err error) {
	if ways.routes, err = w.siteRoutes(cfg, paths); err != nil {
		return siteWays{}, err
	}
	if ways.desk, err = w.routeDesk(cfg, paths, nil); err != nil {
		return siteWays{}, err
	}
	if ways.feed, err = w.channelFeed(cfg, paths); err != nil {
		return siteWays{}, err
	}
	if ways.sources, err = w.linkCheck(cfg, paths); err != nil {
		return siteWays{}, err
	}
	ways.links, err = w.linkCheck(cfg, paths, urlcheck.WithAllowGeneric(cfg.Telegram.AllowGenericURLs))
	return ways, err
}

// routeStore opens the job database when a route is used for the first time: also
// commands without the queue need to know which routes rest.
type routeStore struct {
	path string
	now  func() time.Time

	mu    sync.Mutex
	store *sqlstore.Store
}

func (s *routeStore) get(ctx context.Context) (*sqlstore.Store, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store != nil {
		return s.store, nil
	}
	var opts []sqlstore.Option
	if s.now != nil {
		opts = append(opts, sqlstore.WithNow(s.now))
	}
	store, err := sqlstore.Open(ctx, s.path, opts...)
	if err != nil {
		return nil, fmt.Errorf("open job queue %s: %w", s.path, err)
	}
	s.store = store
	return store, nil
}

// Close closes the database.
func (s *routeStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store == nil {
		return nil
	}
	err := s.store.Close()
	s.store = nil
	return err
}

func (s *routeStore) RouteRests(ctx context.Context) ([]domain.RouteRest, error) {
	store, err := s.get(ctx)
	if err != nil {
		return nil, err
	}
	return store.RouteRests(ctx)
}

func (s *routeStore) SaveRouteRest(ctx context.Context, rest domain.RouteRest) error {
	return s.with(ctx, func(store *sqlstore.Store) error { return store.SaveRouteRest(ctx, rest) })
}

func (s *routeStore) ForgetRouteRest(ctx context.Context, name, site string) error {
	return s.with(ctx, func(store *sqlstore.Store) error { return store.ForgetRouteRest(ctx, name, site) })
}

func (s *routeStore) EndRouteRests(ctx context.Context, before time.Time) error {
	return s.with(ctx, func(store *sqlstore.Store) error { return store.EndRouteRests(ctx, before) })
}

func (s *routeStore) SwitchedOffRoutes(ctx context.Context) ([]string, error) {
	store, err := s.get(ctx)
	if err != nil {
		return nil, err
	}
	return store.SwitchedOffRoutes(ctx)
}

func (s *routeStore) SwitchRoute(ctx context.Context, name string, on bool) error {
	return s.with(ctx, func(store *sqlstore.Store) error { return store.SwitchRoute(ctx, name, on) })
}

func (s *routeStore) with(ctx context.Context, use func(*sqlstore.Store) error) error {
	store, err := s.get(ctx)
	if err != nil {
		return err
	}
	return use(store)
}
