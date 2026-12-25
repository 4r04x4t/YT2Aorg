package web

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	maxHeaderBytes  = 16 << 10
	shutdownTimeout = 5 * time.Second
)

// timing are the time limits, shorter in tests.
type timing struct {
	// header and read bound a request until its last byte. Requests are small, so
	// the time is short: everybody can send half of one and wait. Routes that need
	// longer have a deadline of their own.
	header, read time.Duration
	write, idle  time.Duration
	// slow is for routes that ask archive.org, start programs or read a large
	// body.
	slow time.Duration
	// event is how long one write to the reader of a stream may take. A slower
	// one is disconnected and connects again.
	event time.Duration
	// keepAlive is the pause between two signs of life in a stream, collect how
	// long changes are gathered; 0 keeps the time of the hub.
	keepAlive, collect time.Duration
}

func usualTiming() timing {
	return timing{
		header: 5 * time.Second, read: 10 * time.Second, write: time.Minute, idle: 2 * time.Minute,
		// The check of the keys may first have to wait for one that a job started.
		slow: 90 * time.Second, event: 20 * time.Second, keepAlive: 15 * time.Second,
	}
}

// Limits are what the page shows about the limits of its user.
type Limits struct {
	// MaxAttempts is how often a job is tried.
	MaxAttempts int
	// RetentionDays is how long finished jobs are kept; 0 keeps them.
	RetentionDays int
}

// Deps are the use cases and settings of the web interface.
type Deps struct {
	Access          *app.WebAccess
	View            *app.ServerView
	Setup           *app.SetupDesk
	Keys            *app.KeysDesk
	Settings        *app.SettingsDesk
	Jobs            *app.JobDesk
	Sites           *app.SiteDesk
	Routes          *app.RouteDesk
	Previews        *app.PreviewBoard
	Channels        *app.ChannelDesk
	ChannelRequests *app.ChannelBoard
	Hub             *app.ProgressHub
	// LiveSegments lists what was recorded of a stream; nil shows nothing.
	LiveSegments func(ctx context.Context, jobID string) ([]domain.LiveSegment, error)

	Version string
	// TimeZone is the zone that the schedules of channels are written in.
	TimeZone  string
	Languages []string
	Limits    Limits
	// KeysCommand stores the keys in a terminal when the page cannot.
	KeysCommand string
	// AddCommand returns the command that queues everything behind a link, which has
	// no limits.
	AddCommand func(link string) string

	// Origin is the https address of the page, or empty.
	Origin string
	// Local reports that only this computer can reach the listener.
	Local bool
	// Proxies are the addresses a reverse proxy may have. They matter only
	// without a certificate on an address that other computers can reach.
	Proxies []netip.Prefix
	// Certificate makes the server speak HTTPS itself; nil does not.
	Certificate *Certificate

	Logger *slog.Logger
	Now    func() time.Time
	// Files replaces the embedded page in tests.
	Files fs.FS
}

// Server is the web interface.
type Server struct {
	deps    Deps
	logger  *slog.Logger
	assets  *assets
	api     *http.ServeMux
	routes  map[string]route
	handler http.Handler

	crossOrigin *http.CrossOriginProtection
	reads       *limiter
	writes      *limiter
	badLogins   *limiter
	streams     streamCounter
	lists       listCounter
	timing      timing
}

// New checks deps and builds the server.
func New(deps Deps) (*Server, error) {
	switch {
	case deps.Access == nil, deps.View == nil, deps.Setup == nil, deps.Keys == nil, deps.Settings == nil,
		deps.Jobs == nil, deps.Sites == nil, deps.Routes == nil, deps.Previews == nil, deps.Channels == nil, deps.ChannelRequests == nil, deps.Hub == nil:
		return nil, errors.New("web interface: a use case is missing")
	case !deps.Local && deps.Origin == "":
		return nil, errors.New("web interface: an address that other computers can reach needs an https origin")
	case !deps.Local && deps.Certificate == nil && len(deps.Proxies) == 0:
		return nil, errors.New("web interface: an address that other computers can reach needs a certificate or a trusted proxy")
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	if deps.Files == nil {
		files, err := fs.Sub(embedded, "dist")
		if err != nil {
			return nil, fmt.Errorf("web interface: %w", err)
		}
		deps.Files = files
	}
	page, err := loadAssets(deps.Files)
	if err != nil {
		return nil, err
	}
	s := &Server{
		deps: deps, logger: deps.Logger, assets: page,
		crossOrigin: http.NewCrossOriginProtection(),
		reads:       newLimiter(readsPerMinute, readBurst, deps.Now),
		writes:      newLimiter(writesPerMinute, writeBurst, deps.Now),
		badLogins:   newLimiter(badLoginsPerMinute, badLoginsPerMinute, deps.Now),
		timing:      usualTiming(),
	}
	if deps.Origin != "" {
		if err := s.crossOrigin.AddTrustedOrigin(deps.Origin); err != nil {
			return nil, fmt.Errorf("web interface: %w", err)
		}
	}
	s.buildRoutes()
	s.handler = s.middleware()
	return s, nil
}

// Handler returns the complete HTTP handler.
func (s *Server) Handler() http.Handler { return s.handler }

// Run serves listener until ctx ends or the listener fails. It closes the
// listener.
func (s *Server) Run(ctx context.Context, listener net.Listener) error {
	server := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: s.timing.header,
		ReadTimeout:       s.timing.read,
		WriteTimeout:      s.timing.write,
		IdleTimeout:       s.timing.idle,
		MaxHeaderBytes:    maxHeaderBytes,
		ConnContext:       withConn,
		// Requests end with the server, so that an open event stream does not
		// hold up the shutdown.
		BaseContext: func(net.Listener) context.Context { return ctx },
		// On a public port every scanner causes a line, with its address.
		ErrorLog: log.New(quietLog{s.logger}, "", 0),
	}
	limited := newLimitedListener(listener, s.ownConnections())
	var stopped sync.WaitGroup
	done := make(chan struct{})
	stopped.Go(func() {
		select {
		case <-done:
		case <-ctx.Done():
			stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
			defer cancel()
			if server.Shutdown(stopCtx) != nil {
				_ = server.Close()
			}
		}
	})
	var err error
	if s.deps.Certificate != nil {
		server.TLSConfig = s.deps.Certificate.config()
		err = server.ServeTLS(limited, "", "")
	} else {
		err = server.Serve(limited)
	}
	close(done)
	stopped.Wait()
	if ctx.Err() != nil || errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return fmt.Errorf("web interface: %w", err)
}

// ownConnections bounds the connections per address where strangers can connect;
// the reverse proxy may have as many as it needs.
func (s *Server) ownConnections() func(netip.Addr) int {
	if s.deps.Local {
		return nil
	}
	return func(address netip.Addr) int {
		if s.trustedProxy(address) {
			return maxConnections
		}
		return maxConnectionsPerAddress
	}
}

// quietLog receives the complaints of the HTTP server about its connections and
// drops the text, because it contains addresses.
type quietLog struct{ logger *slog.Logger }

func (q quietLog) Write(text []byte) (int, error) {
	q.logger.Debug("web connection failed")
	return len(text), nil
}
