package domain

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// LocalAccessOwner is reserved for locally managed credentials. Telegram
// identities are strictly positive, so they cannot collide with this owner.
const LocalAccessOwner int64 = -1

// LegacyAccessOwner quarantines records whose original owner is ambiguous.
const LegacyAccessOwner int64 = -2

// ValidAccessOwner reports whether an identity can own active credentials.
func ValidAccessOwner(id int64) bool {
	return id > 0 || id == LocalAccessOwner
}

// NormalizeAccessSite canonicalizes a site host without accepting URLs or credentials.
func NormalizeAccessSite(site string) (string, error) {
	site = strings.ToLower(site)
	parsed, err := url.Parse("https://" + site)
	if err != nil || site == "" || len(site) > 253 || parsed.Host != site ||
		parsed.Hostname() != site || parsed.User != nil || parsed.Path != "" ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("access site must be a hostname without a scheme, port or path")
	}
	site = strings.TrimPrefix(site, "www.")
	if site == "" {
		return "", errors.New("access site must be a hostname without a scheme, port or path")
	}
	switch site {
	case "youtu.be", "m.youtube.com", "music.youtube.com":
		return "youtube.com", nil
	default:
		return site, nil
	}
}

// ValidateProxyURL accepts credential-bearing HTTP, HTTPS, and SOCKS5 URLs.
func ValidateProxyURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" {
		return errors.New("proxy URL must include a supported scheme and host")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return errors.New("proxy URL scheme must be http, https, socks5, or socks5h")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return errors.New("proxy URL must not contain a path, query, or fragment")
	}
	if port := parsed.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return errors.New("proxy URL contains an invalid port")
		}
	}
	return nil
}

// MaskProxyURL hides proxy user information and returns a safe placeholder
// instead of malformed input.
func MaskProxyURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" {
		return "[invalid proxy]"
	}
	if parsed.User != nil {
		parsed.User = url.User("redacted")
	}
	return parsed.String()
}

// Proxy is one user's outbound proxy configuration. URL is secret runtime data
// and must never be serialized or displayed directly.
type Proxy struct {
	ID            string
	Label         string
	URL           string `json:"-"`
	Site          string
	ChannelID     string
	UserID        int64
	Enabled       bool
	Failures      int
	CooldownUntil time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// ProxyFilter selects proxies visible to one user or for one site/channel.
type ProxyFilter struct {
	UserID    int64
	Site      string
	ChannelID string
}

// CookieSession stores one user's private Netscape cookies and access policy.
type CookieSession struct {
	ID            string
	Name          string
	Site          string
	ChannelID     string
	UserID        int64
	Cookies       []byte `json:"-"`
	AgeVerified   bool
	Member        bool
	ProxyID       string
	ExpiresAt     time.Time
	CooldownUntil time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// SessionFilter selects cookie sessions visible to one user or site.
type SessionFilter struct {
	UserID    int64
	Site      string
	ChannelID string
}
