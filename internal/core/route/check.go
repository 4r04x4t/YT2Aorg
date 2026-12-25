package route

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

const (
	// maxAddressAnswer is the longest answer that can be an address.
	maxAddressAnswer = 256
	// maxSpeedBytes and maxSpeedTime bound the measurement of the speed.
	maxSpeedBytes = 5_000_000
	maxSpeedTime  = 20 * time.Second
	checkTimeout  = 15 * time.Second
)

// ErrUnknownRoute reports a name that is not in the order of the routes.
var ErrUnknownRoute = errors.New("there is no route of this name in routes.order")

// Check says what the test of a route asks. Only Site sends a request to a video site.
type Check struct {
	// Address answers with the address that it sees, and Speed with enough bytes to
	// measure. An empty one is not asked.
	Address, Speed string
	// Site, when set, is the link that Probe asks through the route of a ticket.
	Site  string
	Probe func(ctx context.Context, link string, ticket *domain.RouteTicket) error
	// Direct sends the request without the route; nil uses an ordinary connection.
	Direct http.RoundTripper
}

// Status describes the routes in their order, without asking anybody.
func (g *Gate) Status(ctx context.Context) ([]domain.RouteStatus, error) {
	off, err := g.opts.Store.SwitchedOffRoutes(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which routes are switched off: %w", err)
	}
	rests, err := g.opts.Store.RouteRests(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which routes rest: %w", err)
	}
	now := g.opts.Now()
	list := make([]domain.RouteStatus, 0, len(g.lines))
	for _, l := range g.lines {
		status := domain.RouteStatus{Name: l.Name, Kind: string(l.Kind), Via: l.Via, Ignored: l.Ignored}
		if status.State, status.Problem = l.state(off); status.State == domain.RouteBroken {
			status.Line = l.FileLine
		}
		for _, rest := range rests {
			if rest.Route == l.Name && rest.Until.After(now) {
				status.Rests = append(status.Rests, rest)
			}
		}
		list = append(list, status)
	}
	return list, nil
}

// Ready asks every route whether it can be used, so that Status knows. It asks no site.
func (g *Gate) Ready(ctx context.Context) {
	for _, l := range g.lines {
		if l.Runtime != nil {
			_ = l.Runtime.Ready(ctx) // Status tells
		}
	}
}

// Switch switches a route on or off. The videos that use it end with an error.
func (g *Gate) Switch(ctx context.Context, name string, on bool) error {
	if g.line(name) == nil {
		return ErrUnknownRoute
	}
	if err := g.opts.Store.SwitchRoute(ctx, name, on); err != nil {
		return fmt.Errorf("switch a route: %w", err)
	}
	return nil
}

// Test finds out whether a route works, how fast it is and which address sites see. A
// route that is switched off or rests can be tested, too.
func (g *Gate) Test(ctx context.Context, name string, check Check) (domain.RouteTest, error) {
	l := g.line(name)
	if l == nil {
		return domain.RouteTest{}, ErrUnknownRoute
	}
	result := domain.RouteTest{Route: name}
	if err := Allowed(l.Kind, Use{Purpose: ForCheck}); err != nil {
		return result, err
	}
	if result.Problem = l.trouble(ctx, nil); result.Problem != "" {
		return result, ctx.Err()
	}
	began := time.Now()
	address, err := askAddress(ctx, l.client, check.Address)
	result.Connect = time.Since(began)
	if err != nil {
		if result.Problem = domain.RouteCarriesNothing; errors.Is(err, domain.ErrRouteDown) {
			result.Problem = problemOf(err)
		}
		return result, ctx.Err()
	}
	result.OK, result.Address = true, address
	if l.Kind != Direct {
		direct := check.Direct
		if direct == nil {
			direct = (&line{}).newClient()
		}
		result.Direct, _ = askAddress(ctx, direct, check.Address)
	}
	if check.Speed != "" {
		result.BytesPerSecond = measure(ctx, l.client, check.Speed)
	}
	if check.Site != "" && check.Probe != nil {
		result.Site = check.Site
		result.SiteError = g.askSite(ctx, l, check)
	}
	return result, ctx.Err()
}

// askSite asks a video site once, unless the route rests there.
func (g *Gate) askSite(ctx context.Context, l *line, check Check) string {
	site := links.Site(check.Site)
	if rests, err := g.restsOf(ctx, site); err != nil {
		return err.Error()
	} else if rest := rests[l.Name]; rest.Until.After(g.opts.Now()) {
		return (&domain.RoutesRestError{Site: site, Until: rest.Until}).Error()
	}
	ticket := domain.NewRouteTicket()
	ticket.Keep(l.Name)
	if err := check.Probe(ctx, check.Site, ticket); err != nil {
		return err.Error()
	}
	return ""
}

// askAddress returns the address that the service at url sees. An answer that is no
// address is an error, whatever it says.
func askAddress(ctx context.Context, client http.RoundTripper, url string) (string, error) {
	if url == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	body, err := get(ctx, client, url)
	if err != nil {
		return "", err
	}
	defer func() { _ = body.Close() }()
	text, err := io.ReadAll(io.LimitReader(body, maxAddressAnswer))
	if err != nil {
		return "", err
	}
	address, err := netip.ParseAddr(strings.TrimSpace(string(text)))
	if err != nil {
		return "", errors.New("the answer is no address")
	}
	return address.String(), nil
}

// measure returns the bytes per second of a download, or 0.
func measure(ctx context.Context, client http.RoundTripper, url string) int64 {
	ctx, cancel := context.WithTimeout(ctx, maxSpeedTime)
	defer cancel()
	body, err := get(ctx, client, url)
	if err != nil {
		return 0
	}
	defer func() { _ = body.Close() }()
	began := time.Now()
	size, _ := io.Copy(io.Discard, io.LimitReader(body, maxSpeedBytes)) // what came until the end of the time counts
	return int64(float64(size) / max(time.Since(began).Seconds(), 1e-6))
}

func get(ctx context.Context, client http.RoundTripper, url string) (io.ReadCloser, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, errors.New("invalid address of a test service")
	}
	request.Header.Set("User-Agent", "YT2Aorg")
	response, err := client.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		return nil, fmt.Errorf("the test service answered with status %d", response.StatusCode)
	}
	return response.Body, nil
}
