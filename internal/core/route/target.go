package route

import (
	"errors"
	"net"
	"net/netip"
	"strings"
)

// errPrivateTarget reports a target on this computer or in a private network. A site
// must not be able to send yt-dlp there: the proxy may stand next to such services.
var errPrivateTarget = errors.New("the target is not on the public Internet")

// publicTarget refuses an address, host and port, that is not on the public Internet,
// as far as that can be told without asking for the name.
func publicTarget(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil || !publicHost(host) {
		return errPrivateTarget
	}
	return nil
}

func publicHost(host string) bool {
	if literal, err := netip.ParseAddr(host); err == nil {
		return PublicAddress(literal)
	}
	name := strings.TrimSuffix(strings.ToLower(host), ".")
	labels := strings.Split(name, ".")
	last := labels[len(labels)-1]
	if len(labels) < 2 || last == "" {
		return false // a name without a dot is one of the own network
	}
	// Programs read names such as 127.1 or 0x7f.1 as addresses.
	if last[0] >= '0' && last[0] <= '9' {
		return false
	}
	switch last {
	case "local", "localhost", "internal", "lan", "home", "intranet", "private":
		return false
	}
	return !strings.HasSuffix(name, ".home.arpa")
}

// PublicAddress reports whether an address is on the public Internet. A route that looks
// up names itself asks this about the result: a site must not lead yt-dlp into the network
// of a VPN.
func PublicAddress(address netip.Addr) bool {
	address = address.Unmap()
	if !address.IsValid() || address.Zone() != "" || !address.IsGlobalUnicast() || address.IsPrivate() {
		return false
	}
	for _, network := range reservedNetworks {
		if network.Contains(address) {
			return false
		}
	}
	return true
}

// reservedNetworks are not private by name and still no part of the public Internet, or
// they lead to an IPv4 address that cannot be judged here.
var reservedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
}
