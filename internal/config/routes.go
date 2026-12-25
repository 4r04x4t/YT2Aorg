package config

import (
	"cmp"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"path/filepath"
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

// Types of the routes in routes.named.
const (
	// RouteTypeProxy is a route through one proxy of the owner.
	RouteTypeProxy = "proxy"
	// RouteTypeWireGuard is a route through a WireGuard server.
	RouteTypeWireGuard = "wireguard"
	// RouteTypeOpenVPN is a route through an OpenVPN server.
	RouteTypeOpenVPN = "openvpn"
)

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
	// Type is one of the RouteType constants.
	Type string `yaml:"type"`
	// Address is the http, https, socks5 or socks5h address of a proxy, without a login.
	Address string `yaml:"address"`
	// LoginFile holds the user name and the password on two lines. A relative path is
	// below the config directory.
	LoginFile string `yaml:"login_file"`
	// File is the wg-quick file of a WireGuard server or the profile of an OpenVPN server.
	// A relative path is below the config directory.
	File string `yaml:"file"`
	// DNS are addresses of DNS servers in the VPN. They replace those of File, and those
	// that an OpenVPN server names.
	DNS []string `yaml:"dns"`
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
	files := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(c.Routes.Named)) {
		if name == RouteDirect || name == RouteProxy || name == RoutePublic || !routeName.MatchString(name) {
			return fmt.Errorf("%w: routes.named: %.40q cannot be the name of a route;"+
				" use up to 32 small letters, digits and hyphens, but not direct, proxy or public", ErrInvalid, name)
		}
		if err := c.Routes.Named[name].validate("routes.named." + name); err != nil {
			return err
		}
		if file := c.Routes.Named[name].File; file != "" {
			if other := files[filepath.Clean(file)]; other != "" {
				return fmt.Errorf("%w: the routes %s and %s have the same file; a VPN server serves each key once only", ErrInvalid, other, name)
			}
			files[filepath.Clean(file)] = name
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
	switch r.Type {
	case RouteTypeProxy:
		if r.File != "" || len(r.DNS) > 0 {
			return fmt.Errorf("%w: %s: file and dns are for the types wireguard and openvpn; a proxy has address and login_file", ErrInvalid, name)
		}
		return r.validateProxy(name)
	case RouteTypeWireGuard:
		if r.Address != "" || r.LoginFile != "" {
			return fmt.Errorf("%w: %s: address and login_file are for other types; a WireGuard route has file", ErrInvalid, name)
		}
		return r.validateVPN(name, "wg-quick")
	case RouteTypeOpenVPN:
		if r.Address != "" {
			return fmt.Errorf("%w: %s: address is for type proxy; an OpenVPN route has file, and login_file when the VPN wants a login", ErrInvalid, name)
		}
		for _, server := range r.DNS {
			if address, err := netip.ParseAddr(server); err == nil && !address.Is4() {
				return fmt.Errorf("%w: %s.dns must hold IPv4 addresses: an OpenVPN route carries no IPv6", ErrInvalid, name)
			}
		}
		return r.validateVPN(name, "OpenVPN")
	}
	return fmt.Errorf("%w: %s.type must be proxy, wireguard or openvpn; this version knows no other kind", ErrInvalid, name)
}

func (r Route) validateVPN(name, program string) error {
	if r.File == "" {
		return fmt.Errorf("%w: %s.file is missing: name the file that your VPN provider gives you for %s", ErrInvalid, name, program)
	}
	for _, server := range r.DNS {
		if address, err := netip.ParseAddr(server); err != nil || address.IsLoopback() || address.IsUnspecified() || address.Zone() != "" {
			return fmt.Errorf("%w: %s.dns must hold addresses of DNS servers in the VPN, such as 10.8.0.1", ErrInvalid, name)
		}
	}
	return nil
}

func (r Route) validateProxy(name string) error {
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
