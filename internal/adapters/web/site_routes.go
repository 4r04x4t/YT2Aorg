package web

import (
	"context"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const siteRoutesPath = "/api/v1/routes"

// siteRoutesView lists the routes to video sites. They are set up in config.yaml, so
// there is no request that adds one or takes a password.
type siteRoutesView struct {
	Routes []siteRouteView `json:"routes"`
}

type siteRouteView struct {
	Name string `json:"name"`
	// Kind is direct, proxy, wireguard, openvpn or public.
	Kind string `json:"kind"`
	// Via is the host and port of a proxy or VPN server.
	Via *string `json:"via"`
	// State is unused, up, down, broken or off, and Problem the name of the reason.
	State   string  `json:"state"`
	Problem *string `json:"problem"`
	// Line is where in its file the problem is, and Ignored names the settings there that
	// have no effect.
	Line    *int              `json:"line"`
	Ignored []string          `json:"ignored"`
	Rests   []siteRouteRested `json:"rests"`
}

type siteRouteRested struct {
	Site  string    `json:"site"`
	Until time.Time `json:"until"`
}

type siteRouteTestView struct {
	OK      bool    `json:"ok"`
	Problem *string `json:"problem"`
	// Address is what sites see, and DirectAddress what they see without the route.
	Address        *string `json:"address"`
	DirectAddress  *string `json:"direct_address"`
	AnswerMillis   int64   `json:"answer_ms"`
	BytesPerSecond *int64  `json:"bytes_per_second"`
}

func newSiteRoutesView(list []domain.RouteStatus) siteRoutesView {
	view := siteRoutesView{Routes: make([]siteRouteView, len(list))}
	for i, status := range list {
		rests := make([]siteRouteRested, len(status.Rests))
		for at, rest := range status.Rests {
			rests[at] = siteRouteRested{Site: rest.Site, Until: rest.Until.UTC().Truncate(time.Second)}
		}
		view.Routes[i] = siteRouteView{
			Name: status.Name, Kind: status.Kind, Via: optionalText(status.Via), State: string(status.State),
			Problem: optionalText(string(status.Problem)), Ignored: append([]string{}, status.Ignored...), Rests: rests,
		}
		if status.Line > 0 {
			view.Routes[i].Line = &status.Line
		}
	}
	return view
}

// getSiteRoutes shows what the server knows and asks nobody, because the page asks again
// and again.
func (s *Server) getSiteRoutes(c *call) (answer, error) {
	return s.siteRoutes(c.r.Context(), c)
}

func (s *Server) siteRoutes(ctx context.Context, c *call) (answer, error) {
	list, err := s.deps.Routes.List(ctx, c.user.Actor, false)
	if err != nil {
		return answer{}, err
	}
	return ok(newSiteRoutesView(list)), nil
}

func (s *Server) testSiteRoute(c *call) (answer, error) {
	result, err := s.deps.Routes.Test(c.r.Context(), c.user.Actor, c.r.PathValue("name"), "")
	if err != nil {
		return answer{}, err
	}
	view := siteRouteTestView{
		OK: result.OK, Problem: optionalText(string(result.Problem)), Address: optionalText(result.Address),
		DirectAddress: optionalText(result.Direct), AnswerMillis: result.Connect.Milliseconds(),
	}
	if result.BytesPerSecond > 0 {
		view.BytesPerSecond = &result.BytesPerSecond
	}
	return ok(view), nil
}

// switchSiteRoute returns the handler that switches a route on or off and answers with
// all routes.
func (s *Server) switchSiteRoute(on bool) func(*call) (answer, error) {
	return func(c *call) (answer, error) {
		if err := s.deps.Routes.Switch(c.r.Context(), c.user.Actor, c.r.PathValue("name"), on); err != nil {
			return answer{}, err
		}
		return s.siteRoutes(c.r.Context(), c)
	}
}
