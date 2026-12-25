package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const twoRoutes = `
routes:
  order: [home, office, direct]
  named:
    home: {type: proxy, address: "socks5h://proxy.example:1080", login_file: ~/home.login}
    office: {type: proxy, address: "https://office.example"}
`

func TestRoutes(t *testing.T) {
	cfg, err := loadText(t, twoRoutes)
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	if !cfg.UsesRoutes() || len(cfg.Routes.Order) != 3 || cfg.Routes.Named["home"].LoginFile != filepath.Join(home, "home.login") {
		t.Errorf("routes = %+v", cfg.Routes)
	}
	if cfg.Routes.Check.Address == "" || cfg.Routes.Check.Speed == "" {
		t.Error("the services for the test have no default")
	}
	if Default().UsesRoutes() {
		t.Error("routes are used without an order")
	}
	if cfg, err := loadText(t, "proxy: http://user:pass@proxy.example:1\n"); err != nil || cfg.UsesRoutes() {
		t.Errorf("proxy alone: %v", err)
	}
}

func TestWireGuardRoute(t *testing.T) {
	cfg, err := loadText(t, "routes: {order: [vpn], named: {vpn: {type: wireguard, file: ~/vpn.conf, dns: [10.8.0.1, 'fd00::1']}}}")
	home, _ := os.UserHomeDir()
	if err != nil || cfg.Routes.Named["vpn"].File != filepath.Join(home, "vpn.conf") || len(cfg.Routes.Named["vpn"].DNS) != 2 {
		t.Errorf("%+v, %v", cfg.Routes, err)
	}
}

func TestWrongRoutes(t *testing.T) {
	for name, tt := range map[string]struct{ text, want string }{
		"unknown name":     {"routes: {order: [home]}", "routes.named"},
		"twice":            {"routes: {order: [direct, direct]}", "twice"},
		"no proxy":         {"routes: {order: [proxy]}", "proxy is empty"},
		"both":             {"proxy: http://a.example:1\nroutes: {order: [direct]}", "both set"},
		"reserved":         {"routes: {named: {direct: {type: proxy, address: 'http://a.example'}}}", "cannot be the name"},
		"bad name":         {"routes: {named: {'My Proxy': {type: proxy, address: 'http://a.example'}}}", "cannot be the name"},
		"no type":          {"routes: {named: {a: {address: 'http://a.example'}}}", "type must be proxy"},
		"unknown type":     {"routes: {named: {a: {type: tor, file: x}}}", "no other kind"},
		"no file":          {"routes: {named: {a: {type: wireguard}}}", "file is missing"},
		"VPN with address": {"routes: {named: {a: {type: wireguard, file: x, address: 'http://a.example'}}}", "a WireGuard route has file"},
		"proxy with file":  {"routes: {named: {a: {type: proxy, address: 'http://a.example', file: x}}}", "a proxy has address"},
		"name as DNS":      {"routes: {named: {a: {type: wireguard, file: x, dns: [dns.example]}}}", "a.dns must hold"},
		"DNS of machine":   {"routes: {named: {a: {type: wireguard, file: x, dns: [127.0.0.53]}}}", "a.dns must hold"},
		"no profile":       {"routes: {named: {a: {type: openvpn}}}", "for OpenVPN"},
		"OpenVPN address":  {"routes: {named: {a: {type: openvpn, file: x, address: 'http://a.example'}}}", "an OpenVPN route has file"},
		"OpenVPN and IPv6": {"routes: {named: {a: {type: openvpn, file: x, dns: ['fd00::1']}}}", "IPv4"},
		"two kinds":        {"routes: {named: {a: {type: wireguard, file: x}, b: {type: openvpn, file: x}}}", "same file"},
		"one file twice":   {"routes: {named: {a: {type: wireguard, file: x}, b: {type: wireguard, file: ./x}}}", "same file"},
		"no address":       {"routes: {named: {a: {type: proxy}}}", "address is missing"},
		"bad scheme":       {"routes: {named: {a: {type: proxy, address: 'ftp://MARKER.example'}}}", "must be an http"},
		"password":         {"routes: {named: {a: {type: proxy, address: 'http://user:MARKER@a.example'}}}", "login_file"},
		"broken address":   {"routes: {named: {a: {type: proxy, address: 'http://user:MARKER@a.example:x'}}}", "must be an http"},
		"check with http":  {"routes: {check: {address: 'http://ip.example'}}", "routes.check.address"},
		"check with login": {"routes: {check: {speed: 'https://a:MARKER@ip.example'}}", "routes.check.speed"},
		"unknown setting":  {"routes: {rotate: true}", "rotate"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadText(t, tt.text)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want %q in it", err, tt.want)
			}
			if err != nil && strings.Contains(err.Error(), "MARKER") {
				t.Errorf("the error holds a secret: %v", err)
			}
		})
	}
}

func TestOneRouteForACommand(t *testing.T) {
	cfg, err := loadText(t, "proxy: http://a.example:1\n"+strings.Replace(twoRoutes, "[home,", "[proxy, home,", 1))
	if err != nil {
		t.Fatal(err)
	}
	one := cfg
	if err := one.UseRoute("office"); err != nil || !slices.Equal(one.Routes.Order, []string{"office"}) || one.Validate() != nil {
		t.Errorf("order %v, error %v, then %v", one.Routes.Order, err, one.Validate())
	}
	if len(cfg.Routes.Order) != 4 {
		t.Error("the settings themselves were changed")
	}
	one = cfg
	if err := one.UseRoute("proxy"); err != nil || one.Proxy == "" || one.Validate() != nil {
		t.Errorf("proxy: %v", err)
	}
	if err := one.UseRoute("other"); err == nil {
		t.Error("an unknown route was accepted")
	}
	one = cfg
	if one.UseProxy("http://b.example:1"); one.UsesRoutes() || one.Validate() != nil {
		t.Errorf("--proxy leaves %+v", one.Routes)
	}
}
