package routewg

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	keyA = "yAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk="
	keyB = "xTIBA5rboUvnH4htodjb6e697QjLERt1NAB4mZqp8Dg="
	keyC = "TrMvSoP4jYQlY6RIzBgbssQqY3vxI2Pi+y71lOWWXX0="
)

const usual = `[Interface]
PrivateKey = ` + keyA + `
Address = 10.9.0.2/32, fd09::2/128
DNS = 10.9.0.1

[Peer]
PublicKey = ` + keyB + `
AllowedIPs = 0.0.0.0/0, ::/0
Endpoint = vpn.example:51820
`

func read(text string, dns ...netip.Addr) (*profile, error) {
	p, err := parse(text)
	if err != nil {
		return nil, err
	}
	return p, p.narrow(dns)
}

func TestEveryKeyOfWgQuick(t *testing.T) {
	p, err := read("\ufeff" + strings.ReplaceAll(`# a comment
[interface]
privatekey=`+keyA+`
Address = 10.9.0.2/24
address = fd09::2
DNS = 10.9.0.1, fd09::1, example.lan
DNS = 1.1.1.1 # another one
MTU = 1380
ListenPort = 51820
FwMark = 0xca6c
Table = 123
PreUp = echo a = b; true
PostUp = iptables -A FORWARD -i %i -j ACCEPT
PostUp = sysctl -w net.ipv4.ip_forward=1
PreDown = true
PostDown = true
SaveConfig = true

[Peer]
PublicKey = `+keyB+`
PresharedKey = `+keyC+`
AllowedIPs = 0.0.0.0/1, 128.0.0.0/1
AllowedIPs = ::/0
Endpoint = [2001:db8::5]:51820
PersistentKeepalive = 25
`, "\n", "\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.addresses) != 2 || p.addresses[0].String() != "10.9.0.2" || len(p.dns) != 3 || p.mtu != 1380 {
		t.Errorf("profile: %v %v %d", p.addresses, p.dns, p.mtu)
	}
	if want := []string{"ListenPort", "FwMark", "Table", "PreUp", "PostUp", "PreDown", "PostDown", "SaveConfig"}; !slices.Equal(p.ignored, want) {
		t.Errorf("without effect: %v", p.ignored)
	}
	one := p.peers[0]
	if one.host != "2001:db8::5" || one.port != "51820" || one.keepalive != 25 || len(one.allowed) != 3 {
		t.Errorf("peer: %s %s %d %v", one.host, one.port, one.keepalive, one.allowed)
	}
	settings := p.settings([]netip.AddrPort{netip.MustParseAddrPort("[2001:db8::5]:51820")})
	for _, want := range []string{
		"private_key=c809f3e5317e9575c9b5ed78b638b7ce530dabe85ddab6142202418", "preshared_key=4eb32f", "endpoint=[2001:db8::5]:51820\n",
		"persistent_keepalive_interval=25\n", "allowed_ip=128.0.0.0/1\n",
	} {
		if !strings.Contains(settings, want) {
			t.Errorf("the settings have no %s", want)
		}
	}
	for _, foreign := range []string{"iptables", "51820\nl", "fwmark", "listen_port"} {
		if strings.Contains(settings, foreign) {
			t.Errorf("the settings have %s", foreign)
		}
	}
}

func TestWrongFiles(t *testing.T) {
	const invalid = domain.RouteProfileInvalid
	change := func(old, now string) string { return strings.Replace(usual, old, now, 1) }
	for name, tt := range map[string]struct {
		text    string
		problem domain.RouteProblem
		line    int
	}{
		"good":               {usual, "", 0},
		"nothing":            {"", invalid, 0},
		"a login file":       {"user\npassword\n", invalid, 1},
		"unknown setting":    {change("DNS =", "Jc = 4\nDNS ="), invalid, 4},
		"unknown section":    {usual + "[Proxy]\n", invalid, 10},
		"no equals sign":     {change("DNS = 10.9.0.1", "DNS"), invalid, 4},
		"outside a section":  {"MTU = 1400\n" + usual, invalid, 1},
		"short key":          {change(keyA, "c2hvcnQ="), invalid, 2},
		"no key":             {change("PrivateKey = "+keyA, ""), invalid, 0},
		"bad public key":     {change(keyB, "MARKER"), invalid, 7},
		"no public key":      {change("PublicKey = "+keyB, ""), invalid, 6},
		"bad address":        {change("10.9.0.2/32", "10.9.0.2/33"), invalid, 3},
		"no address":         {change("Address = 10.9.0.2/32, fd09::2/128", ""), invalid, 0},
		"bad network":        {change("0.0.0.0/0", "everything"), invalid, 8},
		"endpoint, no port":  {change("vpn.example:51820", "vpn.example"), invalid, 9},
		"endpoint, port 0":   {change(":51820", ":0"), invalid, 9},
		"endpoint, address":  {change("vpn.example", "https://vpn.example"), invalid, 9},
		"no endpoint":        {change("Endpoint = vpn.example:51820", ""), invalid, 6},
		"small MTU":          {change("DNS =", "MTU = 100\nDNS ="), invalid, 4},
		"keepalive":          {usual + "PersistentKeepalive = often\n", invalid, 10},
		"no peer":            {usual[:strings.Index(usual, "[Peer]")], invalid, 0},
		"the same peer":      {usual + usual[strings.Index(usual, "[Peer]"):], invalid, 10},
		"no DNS":             {change("DNS = 10.9.0.1", ""), domain.RouteDNSMissing, 0},
		"only a domain":      {change("DNS = 10.9.0.1", "DNS = example.lan"), domain.RouteDNSMissing, 0},
		"DNS of the machine": {change("DNS = 10.9.0.1", "DNS = 127.0.0.53, ::1"), domain.RouteDNSMissing, 0},
		"DNS out of reach":   {change("0.0.0.0/0, ::/0", "11.0.0.0/8"), domain.RouteDNSMissing, 0},
		"private only":       {change("0.0.0.0/0, ::/0", "10.9.0.0/24, 192.168.0.0/16, fd00::/8"), domain.RouteProfileNarrow, 0},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := read(tt.text)
			var refusal *Refusal
			if tt.problem == "" {
				if err != nil {
					t.Error(err)
				}
				return
			}
			if !errors.As(err, &refusal) || refusal.Problem != tt.problem || refusal.Line != tt.line {
				t.Fatalf("error = %v, want %s in line %d", err, tt.problem, tt.line)
			}
			if strings.Contains(err.Error(), "MARKER") {
				t.Errorf("the error quotes the file: %v", err)
			}
		})
	}
}

func TestOnlyUsefulPeersAreAsked(t *testing.T) {
	home := "\n[Peer]\nPublicKey = " + keyC + "\nAllowedIPs = 192.168.7.0/24\nEndpoint = home.example:1\n"
	p, err := read(usual + home)
	if err != nil || len(p.peers) != 1 || p.peers[0].host != "vpn.example" {
		t.Errorf("%d peers, %v", len(p.peers), err)
	}
	server := netip.MustParseAddr("192.168.7.1")
	if p, err = read(usual+home, server); err != nil || len(p.peers) != 2 || !slices.Equal(p.dns, []netip.Addr{server}) {
		t.Errorf("with a DNS server there: %d peers, %v", len(p.peers), err)
	}
	small, err := read(strings.Replace(usual, "DNS =", "MTU = 1200\nDNS =", 1))
	if err != nil || small.has(true) {
		t.Errorf("IPv6 over packets that are too small: %v, %v", small.addresses, err)
	}
}

func TestKeysHaveNoText(t *testing.T) {
	p, err := read(usual)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{fmt.Sprintf("%v %+v %#v", p, p, p), fmt.Sprintf("%s %+v %x", p.private, p.peers[0], p.private)} {
		if strings.Contains(text, string(p.private)) || strings.Contains(text, keyA) {
			t.Errorf("a key shows: %s", text)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(usual)
	f.Add("[Peer]\nEndpoint=a:1\n[Interface]\nPostUp=x")
	f.Fuzz(func(t *testing.T, text string) {
		p, err := read(text)
		if err != nil {
			if !errors.As(err, new(*Refusal)) {
				t.Errorf("error of another kind: %T", err)
			}
			return
		}
		servers := make([]netip.AddrPort, len(p.peers))
		for line := range strings.Lines(p.settings(servers)) {
			name, _, _ := strings.Cut(line, "=")
			if !slices.Contains([]string{
				"private_key", "public_key", "preshared_key", "endpoint", "persistent_keepalive_interval", "allowed_ip",
			}, name) {
				t.Errorf("the library gets %q", name)
			}
		}
	})
}
