package route

import (
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Kind is how a route reaches the sites.
type Kind string

// Kinds of routes.
const (
	Direct    Kind = "direct"
	Proxy     Kind = "proxy"
	WireGuard Kind = "wireguard"
	OpenVPN   Kind = "openvpn"
	// Public stands for the proxies of strangers.
	Public Kind = "public"
)

// Kinds lists all of them.
func Kinds() []Kind { return []Kind{Direct, Proxy, WireGuard, OpenVPN, Public} }

// Purpose is what a request is for. There is none for uploads and the other services
// of the program.
type Purpose string

// Purposes of a request.
const (
	// ForSite is a request to a video site.
	ForSite Purpose = "site"
	// ForCheck is the test of a route.
	ForCheck Purpose = "check"
)

// Use describes a request. Who sends it derives Login from what it really sends.
type Use struct {
	Purpose Purpose
	// Site is the name of links.Site.
	Site string
	// Login means that cookies, a login, a password or a key goes along.
	Login bool
	// Plain means http without TLS.
	Plain bool
}

// Allowed is the policy: it returns nil when a route of this kind may carry the use,
// and otherwise an error that wraps domain.ErrRouteNotAllowed. Only the Gate calls it.
func Allowed(kind Kind, use Use) error {
	if use.Purpose != ForSite && use.Purpose != ForCheck {
		return fmt.Errorf("%w: it is for video sites only", domain.ErrRouteNotAllowed)
	}
	switch kind {
	case Direct, Proxy, WireGuard, OpenVPN:
		return nil
	case Public:
		switch {
		case use.Login:
			return fmt.Errorf("%w: a stranger's proxy never carries a login", domain.ErrRouteNotAllowed)
		case use.Plain:
			return fmt.Errorf("%w: a stranger's proxy never carries a request without encryption", domain.ErrRouteNotAllowed)
		}
		return nil
	}
	return fmt.Errorf("%w: unknown kind of route", domain.ErrRouteNotAllowed)
}
