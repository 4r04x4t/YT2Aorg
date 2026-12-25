package config

import (
	"cmp"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
)

// Names in routes.order that are no entry of routes.named.
const (
	// RouteDirect lets downloads go without a route.
	RouteDirect = "direct"
	// RouteProxy is the address in the setting proxy.
	RouteProxy = "proxy"
	// RoutePublic is kept for the proxies of strangers.
	RoutePublic = "public"
)

// RouteTypeProxy is a route through one proxy of the owner.
const RouteTypeProxy = "proxy"

// Routes configure the ways to video sites (ADR-0023).
type Routes struct {
	// Order lists the routes that downloads may use; the first usable one counts. Empty
	// keeps to the setting proxy alone.
	Order []string `yaml:"order"`
	// Named are the routes by name.
	Named map[string]Route `yaml:"named"`
	// Check configures the test of a route.
	Check RouteCheck `yaml:"check"`
}

// Route is one named way to video sites.
type Route struct {
	// Type is RouteTypeProxy.
	Type string `yaml:"type"`
	// Address is the http, https, socks5 or socks5h address of a proxy, without a login.
	Address string `yaml:"address"`
	// LoginFile holds the user name and the password on two lines. A relative path is
	// below the config directory.
	LoginFile string `yaml:"login_file"`
}

// RouteCheck names what the test of a route asks. No video site is among them.
type RouteCheck struct {
	// Address answers with the address that it sees, as plain text.
	Address string `yaml:"address"`
	// Speed answers with some megabytes. Empty does not measure.
	Speed string `yaml:"speed"`
}

func defaultRoutes() Routes {
	return Routes{Check: RouteCheck{
		Address: "https://checkip.amazonaws.com/",
		Speed:   "https://speed.cloudflare.com/__down?bytes=5000000",
	}}
}

var routeName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func (c Config) validateRoutes() error {
	for _, name := range slices.Sorted(maps.Keys(c.Routes.Named)) {
		if name == RouteDirect || name == RouteProxy || name == RoutePublic || !routeName.MatchString(name) {
			return fmt.Errorf("%w: routes.named: %.40q cannot be the name of a route;"+
				" use up to 32 small letters, digits and hyphens, but not direct, proxy or public", ErrInvalid, name)
		}
		if err := c.Routes.Named[name].validate("routes.named." + name); err != nil {
			return err
		}
	}
	return cmp.Or(c.validateRouteOrder(), validateService("address", c.Routes.Check.Address), validateService("speed", c.Routes.Check.Speed))
}

func (c Config) validateRouteOrder() error {
	for at, name := range c.Routes.Order {
		_, named := c.Routes.Named[name]
		switch {
		case slices.Contains(c.Routes.Order[:at], name):
			return fmt.Errorf("%w: routes.order names %.40q twice", ErrInvalid, name)
		case name == RouteProxy && c.Proxy == "":
			return fmt.Errorf("%w: routes.order names proxy, but the setting proxy is empty", ErrInvalid)
		case name != RouteProxy && name != RouteDirect && !named:
			return fmt.Errorf("%w: routes.order names %.40q, which is not in routes.named", ErrInvalid, name)
		}
	}
	if c.UsesRoutes() && c.Proxy != "" && !slices.Contains(c.Routes.Order, RouteProxy) {
		return fmt.Errorf("%w: proxy and routes.order are both set: add proxy to routes.order, or remove the setting proxy", ErrInvalid)
	}
	return nil
}

// validateService checks the address of a service that the test of a route asks.
func validateService(name, address string) error {
	if address == "" {
		return nil
	}
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return fmt.Errorf("%w: routes.check.%s must be an https address without a login", ErrInvalid, name)
	}
	return nil
}

func (r Route) validate(name string) error {
	if r.Type != RouteTypeProxy {
		return fmt.Errorf("%w: %s.type must be proxy; this version knows no other kind", ErrInvalid, name)
	}
	if r.Address == "" {
		return fmt.Errorf("%w: %s.address is missing", ErrInvalid, name)
	}
	if err := validateProxy(r.Address); err != nil {
		return fmt.Errorf("%w: %s.address must be an http, https, socks5 or socks5h address with a host", ErrInvalid, name)
	}
	if address, err := url.Parse(r.Address); err != nil || address.User != nil {
		return fmt.Errorf("%w: %s.address must not hold a user name or password: write them on two lines of a file,"+
			" run chmod 600 on it, and name it in %s.login_file", ErrInvalid, name, name)
	}
	return nil
}

// UsesRoutes reports whether routes.order decides how downloads reach the sites.
func (c Config) UsesRoutes() bool { return len(c.Routes.Order) > 0 }

// UseRoute limits a command to one route of the order.
func (c *Config) UseRoute(name string) error {
	if !slices.Contains(c.Routes.Order, name) {
		return fmt.Errorf("%w: --route: %.40q is not in routes.order", ErrInvalid, name)
	}
	c.Routes.Order = []string{name}
	if name != RouteProxy {
		c.Proxy = ""
	}
	return nil
}

// UseProxy lets a command use one proxy and nothing else.
func (c *Config) UseProxy(address string) {
	c.Proxy, c.Routes.Order = address, nil
}
