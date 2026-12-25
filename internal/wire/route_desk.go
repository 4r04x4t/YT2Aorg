package wire

import (
	"context"
	"errors"

	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

// routesCheckName names the checks of the routes.
const routesCheckName = "routes"

// routeDesk returns the use cases for the routes. lookup asks a video site when somebody
// wants that; nil never does.
func (w *wiring) routeDesk(cfg config.Config, paths config.Paths, lookup func(context.Context) (ports.Resolver, error)) (*app.RouteDesk, error) {
	gate, err := w.routes(cfg, paths)
	if err != nil {
		return nil, err
	}
	desk := &app.RouteDesk{Gate: gate, Check: route.Check{Address: cfg.Routes.Check.Address, Speed: cfg.Routes.Check.Speed}}
	if lookup != nil {
		desk.Check.Probe = func(ctx context.Context, link string, ticket *domain.RouteTicket) error {
			resolver, err := lookup(ctx)
			if err != nil {
				return err
			}
			fetch := siteFetch(cfg)
			fetch.Route, fetch.CookiesFile = ticket, "" // a test needs no login
			_, err = resolver.Probe(ctx, link, fetch)
			return err
		}
	}
	return desk, nil
}

// newRoutes opens the routes for the command `routes`.
func (w *wiring) newRoutes(_ context.Context, cfg config.Config, paths config.Paths) (*cli.Routes, error) {
	desk, err := w.routeDesk(cfg, paths, func(ctx context.Context) (ports.Resolver, error) { return w.newLookup(ctx, cfg, paths, nil) })
	if err != nil {
		return nil, err
	}
	return &cli.Routes{Desk: desk, Close: w.closeRoutes}, nil
}

// routeItems checks every route: whether its proxy answers, without a request to a video
// site. One that does not work is a warning as long as another one does.
func (w *wiring) routeItems(ctx context.Context, cfg config.Config, paths config.Paths) []cli.CheckItem {
	desk, err := w.routeDesk(cfg, paths, nil)
	if errors.Is(err, domain.ErrRoutesForbidden) {
		return []cli.CheckItem{explained(cli.CheckItem{Name: routesCheckName}, "check.routes_forbidden", "")}
	}
	var list []domain.RouteStatus
	if err == nil {
		list, err = desk.List(ctx, app.LocalAdmin(), true)
	}
	if err != nil {
		return []cli.CheckItem{{Name: routesCheckName, Detail: err.Error()}}
	}
	works := false
	for _, status := range list {
		works = works || status.State == domain.RouteUp
	}
	var items []cli.CheckItem
	for _, status := range list {
		item := cli.CheckItem{Name: routesCheckName, OK: status.State == domain.RouteUp, Optional: works}
		switch {
		case item.OK:
			item = explained(item, "check.route_ok", "", "name", status.Name)
		case status.State == domain.RouteIsOff:
			item = explained(item, "check.route_off", "check.route_hint", "name", status.Name, "command", w.place().command("routes"))
		default:
			item = explained(item, "check.route_bad", "check.route_hint", "name", status.Name, "command", w.place().command("routes"))
		}
		items = append(items, item)
	}
	return items
}
