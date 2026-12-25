package config

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWebDefaults(t *testing.T) {
	t.Parallel()

	// A file from before the web interface keeps working and switches it on.
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("collection: mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	web := cfg.Web
	if !web.Enabled || web.Listen != "127.0.0.1:8091" || !web.Local() || web.Origin() != "" ||
		web.LoginTTL.Std() != 10*time.Minute || web.SessionTTL.Std() != 720*time.Hour {
		t.Fatalf("web = %+v", web)
	}
}

func TestWebListensElsewhereOnlyWithHTTPS(t *testing.T) {
	t.Parallel()

	const public = "https://archive.example.org"
	for name, test := range map[string]struct {
		web  Web
		want string // part of the refusal, empty when it is allowed
	}{
		"loopback":                     {web: Web{Listen: "127.0.0.1:8091"}},
		"another loopback address":     {web: Web{Listen: "127.8.8.8:80"}},
		"loopback IPv6":                {web: Web{Listen: "[::1]:8091"}},
		"localhost":                    {web: Web{Listen: "localhost:8091"}},
		"loopback behind a proxy":      {web: Web{Listen: "127.0.0.1:8091", PublicURL: public}},
		"loopback with a certificate":  {web: Web{Listen: "127.0.0.1:8091", TLSCert: "c", TLSKey: "k"}},
		"own certificate":              {web: Web{Listen: "0.0.0.0:443", PublicURL: public, TLSCert: "c", TLSKey: "k"}},
		"proxy on another machine":     {web: Web{Listen: "10.0.0.5:8091", PublicURL: public, TrustedProxies: []string{"10.0.0.2"}}},
		"all addresses":                {web: Web{Listen: "0.0.0.0:8091"}, want: "needs HTTPS"},
		"no host":                      {web: Web{Listen: ":8091"}, want: "needs HTTPS"},
		"all addresses IPv6":           {web: Web{Listen: "[::]:8091"}, want: "needs HTTPS"},
		"only a public address":        {web: Web{Listen: "0.0.0.0:8091", PublicURL: public}, want: "needs HTTPS"},
		"certificate without address":  {web: Web{Listen: "0.0.0.0:8091", TLSCert: "c", TLSKey: "k"}, want: "needs HTTPS"},
		"proxy without address":        {web: Web{Listen: "0.0.0.0:8091", TrustedProxies: []string{"10.0.0.2"}}, want: "needs HTTPS"},
		"certificate and proxy":        {web: Web{Listen: "0.0.0.0:8091", PublicURL: public, TLSCert: "c", TLSKey: "k", TrustedProxies: []string{"10.0.0.2"}}, want: "needs HTTPS"},
		"a name that may be anything":  {web: Web{Listen: "server.example.org:8091"}, want: "IP address or localhost"},
		"no port":                      {web: Web{Listen: "127.0.0.1"}, want: "host:port"},
		"port 0":                       {web: Web{Listen: "127.0.0.1:0"}, want: "host:port"},
		"half a certificate":           {web: Web{Listen: "127.0.0.1:1", TLSCert: "c"}, want: "belong together"},
		"plain http":                   {web: Web{Listen: "127.0.0.1:1", PublicURL: "http://archive.example.org"}, want: "https address"},
		"a path":                       {web: Web{Listen: "127.0.0.1:1", PublicURL: public + "/yt"}, want: "https address"},
		"a password":                   {web: Web{Listen: "127.0.0.1:1", PublicURL: "https://" + "a:b@archive.example.org"}, want: "https address"},
		"everybody is the proxy":       {web: Web{Listen: "0.0.0.0:1", PublicURL: public, TrustedProxies: []string{"0.0.0.0/0"}}, want: "not private"},
		"everybody is the proxy, IPv6": {web: Web{Listen: "0.0.0.0:1", PublicURL: public, TrustedProxies: []string{"::/0"}}, want: "not private"},
		"a public network":             {web: Web{Listen: "0.0.0.0:1", PublicURL: public, TrustedProxies: []string{"203.0.113.0/24"}}, want: "not private"},
		"a network with a private part": {web: Web{Listen: "0.0.0.0:1", PublicURL: public, TrustedProxies: []string{"10.0.0.0/7"}},
			want: "not private"},
		"no address at all": {web: Web{Listen: "0.0.0.0:1", PublicURL: public, TrustedProxies: []string{"proxy"}}, want: "not an address"},
		"login too short":   {web: Web{Listen: "127.0.0.1:1", LoginTTL: Duration(time.Second)}, want: "login_ttl"},
		"login too long":    {web: Web{Listen: "127.0.0.1:1", LoginTTL: Duration(2 * time.Hour)}, want: "login_ttl"},
		"session too short": {web: Web{Listen: "127.0.0.1:1", SessionTTL: Duration(time.Minute)}, want: "session_ttl"},
		"session too long":  {web: Web{Listen: "127.0.0.1:1", SessionTTL: Duration(2161 * time.Hour)}, want: "session_ttl"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := Default()
			test.web.Enabled = true
			if test.web.LoginTTL == 0 {
				test.web.LoginTTL = cfg.Web.LoginTTL
			}
			if test.web.SessionTTL == 0 {
				test.web.SessionTTL = cfg.Web.SessionTTL
			}
			cfg.Web = test.web
			err := cfg.Validate()
			if test.want == "" && err != nil {
				t.Fatalf("refused: %v", err)
			}
			if test.want != "" && (!errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), test.want)) {
				t.Fatalf("err = %v, want %q", err, test.want)
			}
			cfg.Web.Enabled = false
			if err := cfg.Validate(); err != nil {
				t.Fatalf("a web interface that is off was checked: %v", err)
			}
		})
	}
}

func TestWebOriginAndProxies(t *testing.T) {
	t.Parallel()

	for raw, want := range map[string]string{
		"https://Archive.Example.ORG:443/": "https://archive.example.org",
		"https://archive.example.org:8443": "https://archive.example.org:8443",
		"https://[2001:db8::1]":            "https://[2001:db8::1]",
		"":                                 "",
	} {
		if got := (Web{PublicURL: raw}).Origin(); got != want {
			t.Errorf("Origin(%q) = %q, want %q", raw, got, want)
		}
	}
	proxies, err := Web{TrustedProxies: []string{"203.0.113.7", "::ffff:10.0.0.2", "10.1.2.3/8", "203.0.113.9/32"}}.Proxies()
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Prefix{
		netip.MustParsePrefix("203.0.113.7/32"), netip.MustParsePrefix("10.0.0.2/32"),
		netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("203.0.113.9/32"),
	}
	if len(proxies) != len(want) {
		t.Fatalf("proxies = %v", proxies)
	}
	for at := range want {
		if proxies[at] != want[at] {
			t.Errorf("proxy %d = %v, want %v", at, proxies[at], want[at])
		}
	}
	if (Web{Listen: "nonsense"}).Local() {
		t.Error("an unreadable address counts as local")
	}
}
