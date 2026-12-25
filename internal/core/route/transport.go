package route

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

// TransportOptions are what the requests of one HTTP client have in common.
type TransportOptions struct {
	// Ticket keeps them on the route of a video; nil chooses for every request.
	Ticket *domain.RouteTicket
	// Site is the video site that they belong to, when the address does not tell, such
	// as that of a picture server.
	Site string
	// Refused, when set, recognises an answer that asks for a bot check.
	Refused func(*http.Response) bool
	// Direct, when set, sends what goes without a route.
	Direct http.RoundTripper
}

// Transport returns the transport for the requests that the program itself makes to
// video sites. Every request asks the gate. The proxy settings of the environment do
// not count.
func (g *Gate) Transport(opts TransportOptions) http.RoundTripper {
	return &transport{gate: g, opts: opts}
}

type transport struct {
	gate *Gate
	opts TransportOptions
}

// RoundTrip implements http.RoundTripper.
func (t *transport) RoundTrip(request *http.Request) (*http.Response, error) {
	pass, err := t.gate.admit(request.Context(), t.opts.Ticket, t.use(request))
	if err != nil {
		if request.Body != nil {
			_ = request.Body.Close()
		}
		return nil, err
	}
	client := pass.line.client
	if pass.Direct() && t.opts.Direct != nil {
		client = t.opts.Direct
	}
	response, err := client.RoundTrip(request.WithContext(context.WithValue(request.Context(), passKey{}, pass)))
	if err != nil {
		return nil, pass.End(err)
	}
	if t.opts.Refused != nil && t.opts.Refused(response) {
		_ = pass.End(domain.ErrBotCheck)
	}
	return response, nil
}

// use describes a request by what it really holds.
func (t *transport) use(request *http.Request) Use {
	site := t.opts.Site
	if site == "" {
		site = links.Site(request.URL.String())
	}
	login := request.URL.User != nil
	for _, name := range []string{"Cookie", "Authorization", "Proxy-Authorization", "X-Api-Key"} {
		login = login || request.Header.Get(name) != ""
	}
	return Use{Purpose: ForSite, Site: site, Login: login, Plain: request.URL.Scheme != "https"}
}

// passKey is the context key of the pass of a request.
type passKey struct{}

const (
	clientHandshake = 15 * time.Second
	clientIdle      = 90 * time.Second
)

// newClient returns the transport that uses the route from within the program. It never
// asks the environment for a proxy.
func (l *line) newClient() http.RoundTripper {
	secure := &http.Transport{
		ForceAttemptHTTP2: true, TLSHandshakeTimeout: clientHandshake, IdleConnTimeout: clientIdle,
	}
	if l.Runtime == nil {
		secure.DialContext = (&net.Dialer{Timeout: clientHandshake, KeepAlive: 30 * time.Second}).DialContext
		return secure
	}
	secure.DialContext = func(ctx context.Context, _, address string) (net.Conn, error) {
		if pass, ok := ctx.Value(passKey{}).(*Pass); ok {
			return pass.dial(ctx, address)
		}
		return l.dial(ctx, address)
	}
	return bothClients{secure: secure, plain: plainClient{l}}
}

type bothClients struct{ secure, plain http.RoundTripper }

// RoundTrip implements http.RoundTripper.
func (c bothClients) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Scheme == "https" {
		return c.secure.RoundTrip(request)
	}
	return c.plain.RoundTrip(request)
}

// plainClient sends requests without TLS through a route.
type plainClient struct{ line *line }

// RoundTrip implements http.RoundTripper.
func (c plainClient) RoundTrip(request *http.Request) (*http.Response, error) {
	port := request.URL.Port()
	if port == "" {
		port = "80"
	}
	if err := publicTarget(net.JoinHostPort(request.URL.Hostname(), port)); err != nil {
		if request.Body != nil {
			_ = request.Body.Close()
		}
		return nil, err
	}
	return c.line.Runtime.Plain().RoundTrip(request)
}

// passPlain is a plainClient that notes in a pass how it went.
type passPlain struct{ pass *Pass }

// RoundTrip implements http.RoundTripper.
func (c passPlain) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := plainClient{c.pass.line}.RoundTrip(request)
	c.pass.note(request.Context(), err)
	return response, err
}
