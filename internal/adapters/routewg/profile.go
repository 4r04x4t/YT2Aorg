package routewg

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// usualMTU is what wg-quick takes on a line with packets of 1500 bytes.
	usualMTU       = 1420
	minMTU, maxMTU = 576, 65456
	// minMTU6 is the smallest that IPv6 works with. Below it Linux switches IPv6 off.
	minMTU6 = 1280
)

// Refusal says why a file cannot be used. It never quotes the file, which holds keys.
type Refusal struct {
	Problem domain.RouteProblem
	// Line is where the trouble is, or 0.
	Line int
}

// Error implements error.
func (r *Refusal) Error() string {
	if r.Line == 0 {
		return fmt.Sprintf("the WireGuard file cannot be used (%s)", r.Problem)
	}
	return fmt.Sprintf("the WireGuard file cannot be used (%s, line %d)", r.Problem, r.Line)
}

// profile is what the program uses of a wg-quick file.
type profile struct {
	private   secretKey
	addresses []netip.Addr
	dns       []netip.Addr
	mtu       int
	peers     []*peer
	// ignored are the settings of the file that have no effect here.
	ignored []string
}

type peer struct {
	line              int // of its [Peer]
	public, preshared secretKey
	allowed           []netip.Prefix
	host, port        string
	keepalive         int
}

// secretKey is a key as the library wants it: in hexadecimal digits.
type secretKey string

// hidden is what a text shows instead of a key and of everything that holds one.
var hidden = []byte("(hidden)")

// Format implements fmt.Formatter.
func (secretKey) Format(state fmt.State, _ rune) { _, _ = state.Write(hidden) }

// Format implements fmt.Formatter: a key in a field would be shown in spite of its own.
func (*profile) Format(state fmt.State, _ rune) { _, _ = state.Write(hidden) }

// Format implements fmt.Formatter.
func (*peer) Format(state fmt.State, _ rune) { _, _ = state.Write(hidden) }

// ineffective are the settings of wg-quick that would change the computer or run a
// command, and the port, which is always chosen freely here: a fixed one could be taken.
var ineffective = map[string]string{
	"preup": "PreUp", "postup": "PostUp", "predown": "PreDown", "postdown": "PostDown",
	"table": "Table", "fwmark": "FwMark", "saveconfig": "SaveConfig", "listenport": "ListenPort",
}

// parse reads a file in the format of wg-quick(8) and wg(8).
func parse(text string) (*profile, error) {
	p := &profile{mtu: usualMTU}
	section := ""
	for i, line := range strings.Split(strings.TrimPrefix(text, "\ufeff"), "\n") {
		line, _, _ = strings.Cut(line, "#")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		bad := &Refusal{Problem: domain.RouteProfileInvalid, Line: i + 1}
		if strings.HasPrefix(line, "[") {
			switch section = strings.ToLower(line); section {
			case "[interface]":
			case "[peer]":
				p.peers = append(p.peers, &peer{line: i + 1})
			default:
				return nil, bad
			}
			continue
		}
		key, value, found := strings.Cut(line, "=")
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		understood := false
		switch {
		case !found:
		case section == "[interface]":
			understood = p.set(key, value)
		case section == "[peer]":
			understood = p.peers[len(p.peers)-1].set(key, value)
		}
		if !understood {
			return nil, bad
		}
	}
	if p.private == "" || len(p.addresses) == 0 || len(p.peers) == 0 {
		return nil, &Refusal{Problem: domain.RouteProfileInvalid}
	}
	return p, nil
}

func (p *profile) set(key, value string) (understood bool) {
	if name := ineffective[key]; name != "" {
		if !slices.Contains(p.ignored, name) {
			p.ignored = append(p.ignored, name)
		}
		return true
	}
	switch key {
	case "privatekey":
		p.private, understood = readKey(value)
	case "address":
		networks, ok := readNetworks(value)
		for _, network := range networks {
			p.addresses = append(p.addresses, network.Addr())
		}
		return ok
	case "dns":
		for _, entry := range list(value) {
			// Anything else is a search domain, which only unfinished names need.
			if address, err := netip.ParseAddr(entry); err == nil {
				p.dns = append(p.dns, address)
			}
		}
		return true
	case "mtu":
		p.mtu, understood = readNumber(value, minMTU, maxMTU)
	}
	return understood
}

func (p *peer) set(key, value string) (understood bool) {
	switch key {
	case "publickey":
		p.public, understood = readKey(value)
	case "presharedkey":
		p.preshared, understood = readKey(value)
	case "allowedips":
		networks, ok := readNetworks(value)
		for _, network := range networks {
			p.allowed = append(p.allowed, network.Masked())
		}
		return ok
	case "endpoint":
		var err error
		if p.host, p.port, err = net.SplitHostPort(value); err == nil && p.host != "" && !strings.ContainsAny(p.host, " \t/@") {
			_, understood = readNumber(p.port, 1, 65535)
		}
	case "persistentkeepalive":
		if strings.EqualFold(value, "off") {
			return true
		}
		p.keepalive, understood = readNumber(value, 0, 65535)
	}
	return understood
}

func readKey(value string) (secretKey, bool) {
	raw, err := base64.StdEncoding.DecodeString(value)
	return secretKey(hex.EncodeToString(raw)), err == nil && len(raw) == 32
}

func readNumber(value string, least, most int) (int, bool) {
	number, err := strconv.Atoi(value)
	return number, err == nil && number >= least && number <= most
}

func list(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
}

// readNetworks reads addresses with or without the length of their prefix.
func readNetworks(value string) ([]netip.Prefix, bool) {
	var networks []netip.Prefix
	for _, entry := range list(value) {
		network, err := netip.ParsePrefix(entry)
		if err != nil {
			address, err := netip.ParseAddr(entry)
			if err != nil || address.Zone() != "" {
				return nil, false
			}
			network = netip.PrefixFrom(address, address.BitLen())
		}
		networks = append(networks, network)
	}
	return networks, true
}

// narrow keeps what downloads need: the DNS servers that the tunnel reaches, and the
// peers that lead to them or to the Internet. instead, when set, replaces the servers.
func (p *profile) narrow(instead []netip.Addr) error {
	if p.mtu < minMTU6 {
		p.addresses = slices.DeleteFunc(p.addresses, netip.Addr.Is6)
	}
	if len(instead) > 0 {
		p.dns = instead
	}
	p.dns = slices.DeleteFunc(slices.Clone(p.dns), func(server netip.Addr) bool {
		return server.IsLoopback() || server.IsUnspecified() || !p.reaches(server)
	})
	if !slices.ContainsFunc(p.peers, (*peer).public4or6) {
		return &Refusal{Problem: domain.RouteProfileNarrow}
	}
	if len(p.dns) == 0 {
		return &Refusal{Problem: domain.RouteDNSMissing}
	}
	p.peers = slices.DeleteFunc(p.peers, func(one *peer) bool {
		return !one.public4or6() && !slices.ContainsFunc(p.dns, one.allows)
	})
	seen := map[secretKey]bool{}
	for _, one := range p.peers {
		if one.public == "" || one.host == "" || seen[one.public] {
			return &Refusal{Problem: domain.RouteProfileInvalid, Line: one.line}
		}
		seen[one.public] = true
	}
	return nil
}

// reaches reports whether packets to an address have a way through the tunnel.
func (p *profile) reaches(address netip.Addr) bool {
	return p.has(address.Is6()) && slices.ContainsFunc(p.peers, func(one *peer) bool { return one.allows(address) })
}

// has reports whether the tunnel has an address of the family.
func (p *profile) has(six bool) bool {
	return slices.ContainsFunc(p.addresses, func(address netip.Addr) bool { return address.Is6() == six })
}

func (p *peer) allows(address netip.Addr) bool {
	return slices.ContainsFunc(p.allowed, func(network netip.Prefix) bool { return network.Contains(address) })
}

// public4or6 reports whether the peer leads to more than private networks.
func (p *peer) public4or6() bool {
	shared := netip.MustParsePrefix("100.64.0.0/10")
	return slices.ContainsFunc(p.allowed, func(network netip.Prefix) bool {
		first := network.Addr()
		return !first.IsPrivate() && !first.IsLinkLocalUnicast() && !first.IsLoopback() && !first.IsMulticast() && !shared.Contains(first)
	})
}

// settings are the commands of the configuration protocol of WireGuard,
// https://www.wireguard.com/xplatform/#configuration-protocol. The library would quote a
// line that it does not understand, so its errors must not be shown.
func (p *profile) settings(servers []netip.AddrPort) string {
	var text strings.Builder
	set := func(name, value string) { text.WriteString(name + "=" + value + "\n") }
	set("private_key", string(p.private))
	for i, one := range p.peers {
		set("public_key", string(one.public))
		if one.preshared != "" {
			set("preshared_key", string(one.preshared))
		}
		set("endpoint", servers[i].String()) // #nosec G602 -- there is one for each peer
		set("persistent_keepalive_interval", strconv.Itoa(one.keepalive))
		for _, network := range one.allowed {
			set("allowed_ip", network.String())
		}
	}
	return text.String()
}
