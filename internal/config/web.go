package config

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	minLoginTTL, maxLoginTTL     = time.Minute, time.Hour
	minSessionTTL, maxSessionTTL = time.Hour, 90 * 24 * time.Hour
)

// Web configures the web interface of `yt2aorg serve`.
type Web struct {
	// Enabled switches the web interface on.
	Enabled bool `yaml:"enabled"`
	// Listen is the address the server listens on. Any address that other
	// computers can reach needs HTTPS, see validate.
	Listen string `yaml:"listen"`
	// PublicURL is the https address of the reverse proxy or of the own
	// certificate, without a path.
	PublicURL string `yaml:"public_url"`
	// TLSCert and TLSKey are PEM files of an own certificate.
	TLSCert string `yaml:"tls_cert"`
	TLSKey  string `yaml:"tls_key"`
	// TrustedProxies are the addresses or private networks of a reverse proxy on
	// another machine.
	TrustedProxies []string `yaml:"trusted_proxies"`
	// LoginTTL is how long a login link works.
	LoginTTL Duration `yaml:"login_ttl"`
	// SessionTTL is how long a login lasts.
	SessionTTL Duration `yaml:"session_ttl"`
}

func defaultWeb() Web {
	return Web{
		Enabled:    true,
		Listen:     "127.0.0.1:8091",
		LoginTTL:   Duration(10 * time.Minute),
		SessionTTL: Duration(30 * 24 * time.Hour),
	}
}

// validate makes sure that nobody can log in over an unencrypted connection:
// an address that other computers can reach needs a certificate or a trusted
// reverse proxy. A web interface that is off is not checked.
func (w Web) validate() error {
	if !w.Enabled {
		return nil
	}
	host, port, err := net.SplitHostPort(w.Listen)
	if err != nil || !validPort(port) {
		return fmt.Errorf("%w: web.listen must be host:port, for example 127.0.0.1:8091", ErrInvalid)
	}
	if err := w.validateTimes(); err != nil {
		return err
	}
	if err := validateWebPublicURL(w.PublicURL); err != nil {
		return err
	}
	if (w.TLSCert == "") != (w.TLSKey == "") {
		return fmt.Errorf("%w: web.tls_cert and web.tls_key belong together; set both or none", ErrInvalid)
	}
	proxies, err := w.Proxies()
	if err != nil {
		return err
	}
	if host != "" && host != "localhost" {
		if _, err := netip.ParseAddr(host); err != nil {
			return fmt.Errorf("%w: web.listen must name an IP address or localhost, not %q", ErrInvalid, host)
		}
	}
	if w.Local() {
		return nil
	}
	if w.PublicURL == "" || (w.TLSCert != "") == (len(proxies) > 0) {
		return fmt.Errorf("%w: other computers can reach web.listen %s, which needs HTTPS: set web.public_url, and either "+
			"web.tls_cert with web.tls_key or web.trusted_proxies; or use 127.0.0.1", ErrInvalid, w.Listen)
	}
	return nil
}

func (w Web) validateTimes() error {
	if ttl := w.LoginTTL.Std(); ttl < minLoginTTL || ttl > maxLoginTTL {
		return fmt.Errorf("%w: web.login_ttl must be 1m to 1h", ErrInvalid)
	}
	if ttl := w.SessionTTL.Std(); ttl < minSessionTTL || ttl > maxSessionTTL {
		return fmt.Errorf("%w: web.session_ttl must be 1h to 2160h", ErrInvalid)
	}
	return nil
}

// Local reports whether only this computer can reach the web interface: a
// literal loopback address or the word localhost. Other names may resolve to
// anything, and an empty host means every address.
func (w Web) Local() bool {
	host, _, err := net.SplitHostPort(w.Listen)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	address, err := netip.ParseAddr(host)
	return err == nil && address.Unmap().IsLoopback()
}

// Origin is PublicURL as a browser writes an origin: in lower case and without
// the default port. It is empty when PublicURL is.
func (w Web) Origin() string {
	u, err := url.Parse(w.PublicURL)
	if err != nil || w.PublicURL == "" {
		return ""
	}
	return "https://" + strings.TrimSuffix(strings.ToLower(u.Host), ":443")
}

// Proxies returns TrustedProxies as networks.
func (w Web) Proxies() ([]netip.Prefix, error) {
	networks := make([]netip.Prefix, 0, len(w.TrustedProxies))
	for _, raw := range w.TrustedProxies {
		network, err := parseProxy(raw)
		if err != nil {
			return nil, err
		}
		networks = append(networks, network)
	}
	return networks, nil
}

// parseProxy reads one address or a private network. A public network, or
// 0.0.0.0/0, would let strangers claim to be the proxy.
func parseProxy(raw string) (netip.Prefix, error) {
	if address, err := netip.ParseAddr(raw); err == nil && !address.IsUnspecified() && address.Zone() == "" {
		address = address.Unmap()
		return netip.PrefixFrom(address, address.BitLen()), nil
	}
	network, err := netip.ParsePrefix(raw)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%w: web.trusted_proxies: %q is not an address or a network", ErrInvalid, raw)
	}
	network = network.Masked()
	if network.IsSingleIP() {
		return network, nil
	}
	for _, private := range privateNetworks() {
		if private.Bits() <= network.Bits() && private.Contains(network.Addr()) {
			return network, nil
		}
	}
	return netip.Prefix{}, fmt.Errorf("%w: web.trusted_proxies: the network %s is not private; name single addresses", ErrInvalid, raw)
}

func privateNetworks() []netip.Prefix {
	return []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("fc00::/7"),
		netip.MustParsePrefix("fe80::/10"),
	}
}

func validateWebPublicURL(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" ||
		(u.Port() != "" && !validPort(u.Port())) {
		return fmt.Errorf("%w: web.public_url must be an https address without a path, for example https://archive.example.org", ErrInvalid)
	}
	return nil
}

func validPort(port string) bool {
	number, err := strconv.Atoi(port)
	return err == nil && number >= 1 && number <= 65535
}
