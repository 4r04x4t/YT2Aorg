package app

import (
	"context"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

// RouteDesk shows the routes to the video sites to administrators, tests them and
// switches them. The routes themselves are set up in config.yaml only.
type RouteDesk struct {
	// Gate is nil when no routes are set up.
	Gate *route.Gate
	// Check is what a test asks.
	Check route.Check
	// OnChange, when set, is called after a route was switched.
	OnChange func()
}

// List describes the routes in their order. fresh asks every proxy or VPN server first
// whether it answers; no video site is asked.
func (d *RouteDesk) List(ctx context.Context, actor Actor, fresh bool) ([]domain.RouteStatus, error) {
	if err := actor.checkAdmin(); err != nil || d.Gate == nil {
		return nil, err
	}
	if fresh {
		d.Gate.Ready(ctx)
	}
	return d.Gate.Status(ctx)
}

// Test tests one route. site, when set, is a link that is asked once through it.
func (d *RouteDesk) Test(ctx context.Context, actor Actor, name, site string) (domain.RouteTest, error) {
	if err := actor.checkAdmin(); err != nil {
		return domain.RouteTest{}, err
	}
	if d.Gate == nil {
		return domain.RouteTest{}, route.ErrUnknownRoute
	}
	check := d.Check
	check.Site = site
	return d.Gate.Test(ctx, name, check)
}

// Switch switches a route on or off. When all are off, downloads wait.
func (d *RouteDesk) Switch(ctx context.Context, actor Actor, name string, on bool) error {
	if err := actor.checkAdmin(); err != nil {
		return err
	}
	if d.Gate == nil {
		return route.ErrUnknownRoute
	}
	if err := d.Gate.Switch(ctx, name, on); err != nil {
		return err
	}
	if d.OnChange != nil {
		d.OnChange()
	}
	return nil
}
