// Package urlcheck validates generic Telegram URLs before they reach yt-dlp.
package urlcheck

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

const (
	defaultTimeout     = 10 * time.Second
	defaultMaxRedirect = 5
)

// LookupFunc resolves a host without performing a network connection.
type LookupFunc func(context.Context, string, string) ([]netip.Addr, error)

// DialFunc opens one already-validated network address.
type DialFunc func(context.Context, string, string) (net.Conn, error)

// Checker enforces the bot's generic-link policy.
type Checker struct {
	allowGeneric bool
	lookup       LookupFunc
	dial         DialFunc
	transport    http.RoundTripper
	timeout      time.Duration
	// routed means that the route resolves the names and not this computer.
	routed bool
}

// Option configures a Checker.
type Option func(*Checker)

// WithAllowGeneric permits public generic sites for non-admin users.
func WithAllowGeneric(allow bool) Option {
	return func(checker *Checker) { checker.allowGeneric = allow }
}

// WithLookup replaces DNS resolution for isolated tests.
func WithLookup(lookup LookupFunc) Option {
	return func(checker *Checker) { checker.lookup = lookup }
}

// WithDial replaces the validated socket connection for isolated tests.
func WithDial(dial DialFunc) Option {
	return func(checker *Checker) { checker.dial = dial }
}

// WithTransport replaces the HTTP round tripper for isolated tests.
func WithTransport(transport http.RoundTripper) Option {
	return func(checker *Checker) { checker.transport = transport }
}

// WithRoutes asks through the routes to the video sites. routes returns the transport for
// that, which sends through direct what may go without a route. A name is then looked up
// by this computer only when the request goes without one, so that no DNS server here
// learns of the link. An address in a private network is refused in any case.
func WithRoutes(routes func(direct http.RoundTripper) http.RoundTripper) Option {
	return func(checker *Checker) {
		if routes != nil {
			checker.transport, checker.routed = routes(checker.ownTransport()), true
		}
	}
}

// New creates a public-network-only URL policy checker.
func New(options ...Option) *Checker {
	checker := &Checker{
		lookup:  net.DefaultResolver.LookupNetIP,
		timeout: defaultTimeout,
	}
	for _, option := range options {
		option(checker)
	}
	if checker.dial == nil {
		dialer := &net.Dialer{Timeout: checker.timeout}
		checker.dial = dialer.DialContext
	}
	if checker.transport == nil {
		checker.transport = checker.ownTransport()
	}
	return checker
}

// ownTransport connects only to addresses that this computer has checked.
func (c *Checker) ownTransport() http.RoundTripper {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = c.dialContext
	return transport
}

// Validate permits recognized video links without preflight. Generic links must
// be explicitly enabled or submitted by an administrator, and must resolve
// only to public addresses on the initial request and every redirect.
func (c *Checker) Validate(ctx context.Context, raw string, admin bool) error {
	target, err := links.Parse(raw)
	if err != nil {
		return err
	}
	if target.Kind != links.KindOther || knownVideoHost(target.Canonical) {
		return nil
	}
	if err := c.checkHost(ctx, target.Canonical); err != nil {
		return err
	}
	if !admin && !c.allowGeneric {
		return domain.ErrLinkNotAllowed
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, target.Canonical, http.NoBody)
	if err != nil {
		return unsafe("invalid URL", err)
	}
	client := &http.Client{
		Transport: c.transport,
		Timeout:   c.timeout,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= defaultMaxRedirect {
				return unsafe("too many redirects", nil)
			}
			return c.checkHost(request.Context(), request.URL.String())
		},
	}
	response, err := client.Do(request)
	if errors.Is(err, domain.ErrRouteDown) || errors.Is(err, domain.ErrRouteNotAllowed) || errors.Is(err, domain.ErrBotCheck) {
		return fmt.Errorf("check the link: %w", err) // that says nothing about the link
	}
	if err != nil {
		return unsafe("public URL probe failed", err)
	}
	_ = response.Body.Close()
	return nil
}

func (c *Checker) checkHost(ctx context.Context, raw string) error {
	// The request is constructed only to parse the target; it is never sent
	// before its scheme and every resolved address have been checked.
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, http.NoBody) // #nosec G704
	if err != nil || request.URL.User != nil {
		return unsafe("invalid URL", err)
	}
	if request.URL.Scheme != "http" && request.URL.Scheme != "https" {
		return unsafe("unsupported URL scheme", nil)
	}
	host := request.URL.Hostname()
	if _, notAnAddress := netip.ParseAddr(host); c.routed && notAnAddress != nil && host != "" && !strings.HasSuffix(host, ".local") {
		return nil // the route refuses the other names of private networks
	}
	_, err = c.resolve(ctx, host)
	return err
}

func (c *Checker) dialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, unsafe("invalid dial address", err)
	}
	addresses, err := c.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	var last error
	for _, address := range addresses {
		connection, err := c.dial(ctx, network, net.JoinHostPort(address.String(), port))
		if err == nil {
			return connection, nil
		}
		last = err
	}
	return nil, unsafe("public host did not accept a connection", last)
}

func (c *Checker) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if literal, err := netip.ParseAddr(host); err == nil {
		if !isPublic(literal) {
			return nil, unsafe("host is not public", nil)
		}
		return []netip.Addr{literal}, nil
	}
	if host == "" || strings.HasSuffix(host, ".local") {
		return nil, unsafe("host is not public", nil)
	}
	addresses, err := c.lookup(ctx, "ip", host)
	if err != nil {
		return nil, unsafe("host lookup failed", err)
	}
	if len(addresses) == 0 {
		return nil, unsafe("host has no addresses", nil)
	}
	for _, address := range addresses {
		address = address.Unmap()
		if !isPublic(address) {
			return nil, unsafe("host resolved to a non-public address", nil)
		}
	}
	return addresses, nil
}

func isPublic(address netip.Addr) bool {
	address = address.Unmap()
	if embedded, ok := embeddedIPv4(address); ok {
		return isPublic(embedded)
	}
	if !address.IsValid() || !address.IsGlobalUnicast() || address.IsPrivate() ||
		address.IsLoopback() || address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() ||
		address.IsMulticast() || address.IsUnspecified() {
		return false
	}
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

// embeddedIPv4 returns the IPv4 address that a translating network would
// contact for address: NAT64 (64:ff9b::/96), which is how an IPv6-only network
// reaches every IPv4 site, and 6to4 (2002::/16).
func embeddedIPv4(address netip.Addr) (netip.Addr, bool) {
	bytes := address.As16()
	switch {
	case nat64Prefix.Contains(address):
		return netip.AddrFrom4([4]byte(bytes[12:16])), true
	case sixToFourPrefix.Contains(address):
		return netip.AddrFrom4([4]byte(bytes[2:6])), true
	default:
		return netip.Addr{}, false
	}
}

var (
	nat64Prefix     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFourPrefix = netip.MustParsePrefix("2002::/16")
)

var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("::ffff:0:0:0/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("3fff::/20"),
	netip.MustParsePrefix("fec0::/10"),
}

func knownVideoHost(raw string) bool {
	request, err := http.NewRequest(http.MethodGet, raw, http.NoBody)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(request.URL.Hostname(), "."))
	for _, suffix := range knownVideoHosts {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

var knownVideoHosts = []string{
	"youtube.com", "youtu.be", "youtube-nocookie.com",
	"vimeo.com", "twitch.tv", "dailymotion.com", "soundcloud.com",
	"tiktok.com", "instagram.com", "facebook.com", "x.com", "reddit.com",
	"bilibili.com", "nicovideo.jp", "rutube.ru",
}

func unsafe(reason string, err error) error {
	if err == nil {
		return fmt.Errorf("%w: %s", domain.ErrUnsafeLink, reason)
	}
	return fmt.Errorf("%w: %s: %w", domain.ErrUnsafeLink, reason, err)
}

var _ interface {
	Validate(context.Context, string, bool) error
} = (*Checker)(nil)
