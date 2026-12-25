package domain

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	// ErrRouteDown reports that no route to video sites works at the moment. It
	// concerns every video, not the one it was met with. Nothing goes another way.
	ErrRouteDown = errors.New("no route to the video sites works")
	// ErrRouteNotAllowed reports that none of the chosen routes may carry a request,
	// for example a login through a stranger's proxy.
	ErrRouteNotAllowed = errors.New("none of the chosen routes may be used for this request")
	// ErrRoutesForbidden reports a proxy or route on a computer whose rules forbid them.
	ErrRoutesForbidden = errors.New("proxies and VPN routes are not allowed on Google Colab: its rules forbid connecting to remote proxies." +
		" Remove proxy and routes from the settings, or run the program on a server or computer of your own")
)

// RouteProblem names in one word why a route carries nothing. Every interface has a
// text for each, so no text of a library, a file or a server is ever shown.
type RouteProblem string

// Reasons why a route carries nothing.
const (
	RouteOff              RouteProblem = "off"               // an administrator switched it off
	RouteUnreachable      RouteProblem = "unreachable"       // the proxy or VPN server does not answer
	RouteLoginRefused     RouteProblem = "login_refused"     // it refuses the user name and password
	RouteCertificate      RouteProblem = "certificate"       // the certificate of the proxy is not valid
	RouteCarriesNothing   RouteProblem = "carries_nothing"   // it answers, but reaches no site
	RouteFileMissing      RouteProblem = "file_missing"      // its secret file cannot be read
	RouteFileOpen         RouteProblem = "file_open"         // other users can read its secret file
	RouteFileInvalid      RouteProblem = "file_invalid"      // its secret file has another form
	RouteProfileInvalid   RouteProblem = "profile_invalid"   // its VPN file has a mistake
	RouteProfileNarrow    RouteProblem = "profile_narrow"    // its VPN file leads to private networks only
	RouteNoHandshake      RouteProblem = "no_handshake"      // the VPN server is silent; it does not say why
	RouteDNSMissing       RouteProblem = "dns_missing"       // no DNS server is known that the VPN reaches
	RouteDNSSilent        RouteProblem = "dns_silent"        // the DNS server in the VPN does not answer
	RouteNotShared        RouteProblem = "not_shared"        // another program of the user has the VPN and does not share it
	RouteProfileForbidden RouteProblem = "profile_forbidden" // its VPN file would run a program or load code
	RouteProfileRefused   RouteProblem = "profile_refused"   // the installed openvpn does not take its VPN file
	RouteLoginMissing     RouteProblem = "login_missing"     // the VPN wants a user name and password that nobody gave
	RouteKeyLocked        RouteProblem = "key_locked"        // the key in its VPN file has a password
	RouteVPNCertificate   RouteProblem = "vpn_certificate"   // the VPN server answers, but certificates or keys do not fit
	RouteVPNAddress       RouteProblem = "vpn_address"       // the VPN server chose an address that would cut off others
	RouteVPNStopped       RouteProblem = "vpn_stopped"       // openvpn ended by itself
	RouteLinuxOnly        RouteProblem = "linux_only"        // OpenVPN routes need Linux
	RouteOpenVPNMissing   RouteProblem = "openvpn_missing"   // openvpn is not installed
	RouteOpenVPNOld       RouteProblem = "openvpn_old"       // it is older than 2.5
	RouteTunMissing       RouteProblem = "tun_missing"       // /dev/net/tun cannot be opened
	RouteRightMissing     RouteProblem = "right_missing"     // the program has no CAP_NET_ADMIN
	RouteRightShared      RouteProblem = "right_shared"      // everything that the program starts would have it, too
	RouteKernelOld        RouteProblem = "kernel_old"        // Linux is older than 5.7
	RouteDeviceFailed     RouteProblem = "device_failed"     // the device of the VPN cannot be set up
	RouteFrontUnavailable RouteProblem = "front_unavailable" // the loopback proxy cannot be opened
)

// RouteProblems lists every reason.
func RouteProblems() []RouteProblem {
	return []RouteProblem{
		RouteOff, RouteUnreachable, RouteLoginRefused, RouteCertificate, RouteCarriesNothing,
		RouteFileMissing, RouteFileOpen, RouteFileInvalid, RouteFrontUnavailable,
		RouteProfileInvalid, RouteProfileNarrow, RouteNoHandshake, RouteDNSMissing, RouteDNSSilent,
		RouteNotShared,
		RouteProfileForbidden, RouteProfileRefused, RouteLoginMissing, RouteKeyLocked, RouteVPNCertificate, RouteVPNAddress,
		RouteVPNStopped, RouteLinuxOnly, RouteOpenVPNMissing, RouteOpenVPNOld, RouteTunMissing, RouteRightMissing, RouteRightShared,
		RouteKernelOld, RouteDeviceFailed,
	}
}

// Lasting reports a problem that time alone does not solve.
func (p RouteProblem) Lasting() bool {
	switch p {
	case RouteOff, RouteFileMissing, RouteFileOpen, RouteFileInvalid, RouteProfileInvalid, RouteProfileNarrow, RouteDNSMissing,
		RouteProfileForbidden, RouteProfileRefused, RouteLoginMissing, RouteKeyLocked, RouteVPNAddress, RouteLinuxOnly,
		RouteOpenVPNMissing, RouteOpenVPNOld, RouteTunMissing, RouteRightMissing, RouteRightShared, RouteKernelOld, RouteDeviceFailed:
		return true
	}
	return false
}

// RouteTrouble is a route with its problem.
type RouteTrouble struct {
	Route   string
	Problem RouteProblem
}

// RouteDownError names every route that was tried and what is wrong with it.
type RouteDownError struct{ Troubles []RouteTrouble }

// Error implements error.
func (e *RouteDownError) Error() string {
	if len(e.Troubles) == 0 {
		return ErrRouteDown.Error()
	}
	parts := make([]string, len(e.Troubles))
	for i, trouble := range e.Troubles {
		parts[i] = fmt.Sprintf("%s (%s)", trouble.Route, trouble.Problem)
	}
	return ErrRouteDown.Error() + ": " + strings.Join(parts, ", ")
}

// Unwrap returns ErrRouteDown.
func (e *RouteDownError) Unwrap() error { return ErrRouteDown }

// RoutesRestError reports a site that is not asked now, because every route that could
// be used rests there after a bot check. It wraps ErrBotCheck.
type RoutesRestError struct {
	Site string
	// Until is when the first of them may be used again.
	Until time.Time
}

// Error implements error.
func (e *RoutesRestError) Error() string {
	return fmt.Sprintf("every route to %s rests after a bot check, the first until %s", e.Site, e.Until.UTC().Format(time.RFC3339))
}

// Unwrap returns ErrBotCheck.
func (e *RoutesRestError) Unwrap() error { return ErrBotCheck }

// RouteRest says that a route is not used for a site before Until.
type RouteRest struct {
	Route, Site string
	Until       time.Time
	// Strikes counts the bot checks in a row.
	Strikes int
	// Since is when the last one came.
	Since time.Time
}

// RouteState says in one word how a route does.
type RouteState string

// States of a route.
const (
	RouteUnused RouteState = "unused" // not used since the program started
	RouteUp     RouteState = "up"
	RouteDown   RouteState = "down"   // tried again by itself
	RouteBroken RouteState = "broken" // its settings or files do not suffice
	RouteIsOff  RouteState = "off"
)

// RouteStatus describes a route for its owner. It holds no secret.
type RouteStatus struct {
	Name, Kind string
	// Via is the host and port of a proxy or VPN server, never with a login.
	Via     string
	State   RouteState
	Problem RouteProblem
	// Line is where in its file the problem is, or 0.
	Line int
	// Ignored are the names of settings in its file that have no effect, such as PostUp.
	Ignored []string
	// Rests are the sites that asked for a bot check on it.
	Rests []RouteRest
}

// RouteTest is what the test of a route has found out.
type RouteTest struct {
	Route string
	OK    bool
	// Problem is set when the route itself does not work.
	Problem RouteProblem
	// Address is what sites see, and Direct what they see without the route; empty
	// when it is not known.
	Address, Direct string
	Connect         time.Duration
	// BytesPerSecond is 0 when the speed was not measured.
	BytesPerSecond int64
	// Site is the video site that was asked, and SiteError why it did not answer
	// as hoped.
	Site      string
	SiteError string
}

// RouteTicket keeps the requests for one video on one route: the addresses of its
// media are often bound to the address that asked for them. It names a route and
// permits nothing: the gate decides about every request.
type RouteTicket struct {
	mu     sync.Mutex
	route  string
	loose  bool
	choose sync.Mutex
}

// NewRouteTicket returns a ticket for one video.
func NewRouteTicket() *RouteTicket { return &RouteTicket{} }

// Choosing makes the requests of one video take turns while a route is chosen.
func (t *RouteTicket) Choosing() (done func()) {
	t.choose.Lock()
	return t.choose.Unlock
}

// Route returns the route of the video, or "" while none was chosen. loose reports
// that another one may take its place.
func (t *RouteTicket) Route() (name string, loose bool) {
	if t == nil {
		return "", false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.route, t.loose
}

// Keep binds the video to a route.
func (t *RouteTicket) Keep(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.route, t.loose = name, false
}

// Loosen lets the next request choose another route, for example the next round of a
// recording after one that failed. A nil ticket stays as it is.
func (t *RouteTicket) Loosen() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.loose = t.route != ""
}
