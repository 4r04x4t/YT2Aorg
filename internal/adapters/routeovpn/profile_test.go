package routeovpn

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	certificate = "-----BEGIN CERTIFICATE-----\nMIIBszCCARygAwIBAgIE\n-----END CERTIFICATE-----"
	privateKey  = "-----BEGIN PRIVATE KEY-----\nc2VjcmV0LWtleS1tYXJrZXI=\n-----END PRIVATE KEY-----"
	staticKey   = "-----BEGIN OpenVPN Static key V1-----\n6acef03f62675b4b1bbd03e53b187727\n-----END OpenVPN Static key V1-----"
)

// smallest is a profile with nothing but what is needed.
const smallest = "client\ndev tun\nremote vpn.example 1194\n<ca>\n" + certificate + "\n</ca>\n"

func noFile(string, bool) ([]byte, domain.RouteProblem) { return nil, domain.RouteFileMissing }

// TestAProviderProfile reads a file like those that providers give out.
func TestAProviderProfile(t *testing.T) {
	t.Parallel()
	text := strings.ReplaceAll(`# made by a provider
client
dev tun
proto udp
remote 192.0.2.7 1194 # the first
remote "vpn.example" 443 tcp
remote-random
resolv-retry infinite
nobind
user nobody
group nogroup
persist-key
persist-tun
;comp-lzo
setenv CLIENT_CERT 0
setenv opt block-outside-dns
redirect-gateway def1
dhcp-option DNS 10.7.0.1
remote-cert-tls server
verify-x509-name 'C=HU, CN=Server 1' subject
cipher AES-256-GCM
ncp-ciphers AES-256-GCM:AES-128-GCM
auth SHA512
tun-mtu 1200
comp-lzo no
reneg-sec 0
verb 3
--auth-user-pass
key-direction 1
<ca>
Subject: C=HU, CN=<nobody>
`+certificate+`
</ca>
<tls-auth>
#
# 2048 bit OpenVPN static key
#
`+staticKey+`
</tls-auth>
`, "\n", "\r\n")
	p, err := parse(text, noFile)
	if err != nil {
		t.Fatal(err)
	}
	if p.via != "192.0.2.7:1194" || !p.login || p.mtu != 1200 || fmt.Sprint(p.dns) != "[10.7.0.1]" {
		t.Errorf("via %s, login %v, mtu %d, dns %v", p.via, p.login, p.mtu, p.dns)
	}
	if want := []string{"user", "group", "setenv", "redirect-gateway", "dhcp-option"}; !slices.Equal(p.ignored, want) {
		t.Errorf("without effect: %v", p.ignored)
	}
	want := `client
nobind
auth-user-pass
proto "udp"
remote-random
remote-cert-tls "server"
verify-x509-name "C=HU, CN=Server 1" "subject"
cipher "AES-256-GCM"
data-ciphers "AES-256-GCM:AES-128-GCM"
auth "SHA512"
tun-mtu "1200"
comp-lzo "no"
reneg-sec "0"
key-direction "1"
<ca>
` + certificate + `
</ca>
<tls-auth>
` + staticKey + `
</tls-auth>
remote "192.0.2.7" "1194"
remote "vpn.example" "443" "tcp"
`
	if got := p.settings(0); got != want {
		t.Errorf("openvpn gets\n%s\nwant\n%s", got, want)
	}
	if got := p.settings(1); !strings.HasSuffix(got, "remote \"vpn.example\" \"443\" \"tcp\"\nremote \"192.0.2.7\" \"1194\"\n") {
		t.Errorf("beginning with the second server:\n%s", got)
	}
	if shown := fmt.Sprintf("%v %+v %#v", p, p, p); strings.Contains(shown, "BEGIN") {
		t.Error("a text shows the keys")
	}
}

// TestCiphers: some files name a level of security, or a cipher that may be missing.
func TestCiphers(t *testing.T) {
	t.Parallel()
	p, err := parse(smallest+"tls-cipher \"DEFAULT:@SECLEVEL=0\"\ndata-ciphers ?CHACHA20-POLY1305:AES-256-GCM\n", noFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.settings(0); !strings.Contains(got, "tls-cipher \"DEFAULT:@SECLEVEL=0\"\ndata-ciphers \"?CHACHA20-POLY1305:AES-256-GCM\"\n") {
		t.Errorf("openvpn gets\n%s", got)
	}
}

func TestServersInBlocks(t *testing.T) {
	t.Parallel()
	p, err := parse(smallest+"<connection>\nremote a.example 1\nproto udp\nconnect-timeout 3\nexplicit-exit-notify 2\n</connection>\n"+
		"<connection>\nproto tcp-client\nremote b.example 2\n</connection>\n", noFile)
	if err != nil {
		t.Fatal(err)
	}
	want := "<connection>\nproto \"tcp-client\"\nremote \"b.example\" \"2\"\n</connection>\n" +
		"<connection>\nremote \"a.example\" \"1\"\nproto \"udp\"\nexplicit-exit-notify \"2\"\n</connection>\n"
	if got := p.settings(3); !strings.HasSuffix(got, want) || strings.Contains(got, "vpn.example") || p.via != "a.example:1" {
		t.Errorf("via %s:\n%s", p.via, got)
	}
}

// TestFilesBesideTheProfile: they are written into the file for openvpn.
func TestFilesBesideTheProfile(t *testing.T) {
	t.Parallel()
	files := map[string]string{"ca.crt": certificate, "me.key": privateKey, "ta.key": staticKey, "me.p12": "\x00\x01binary", "login": "somebody\n pass word \n"}
	secrets := []string{}
	read := func(name string, secret bool) ([]byte, domain.RouteProblem) {
		if secret {
			secrets = append(secrets, name)
		}
		if text, ok := files[name]; ok {
			return []byte(text), ""
		}
		return nil, domain.RouteFileMissing
	}
	p, err := parse("client\ndev tun\nremote vpn.example\nca ca.crt\nkey \"me.key\"\ntls-auth ta.key 1\npkcs12 me.p12\nauth-user-pass login\n", read)
	if err != nil {
		t.Fatal(err)
	}
	got := p.settings(0)
	for _, want := range []string{"<ca>\n" + certificate, "<key>\n" + privateKey, "key-direction \"1\"\n<tls-auth>\n" + staticKey, "<pkcs12>\nAAFiaW5hcnk=\n</pkcs12>"} {
		if !strings.Contains(got, want) {
			t.Errorf("without %q:\n%s", want, got)
		}
	}
	if p.user != "somebody" || p.pass != " pass word " || strings.Contains(got, "somebody") {
		t.Errorf("login %q %q", p.user, p.pass)
	}
	if want := []string{"me.key", "ta.key", "me.p12", "login"}; !slices.Equal(secrets, want) {
		t.Errorf("read as secrets: %v", secrets)
	}
	_, err = parse("client\ndev tun\nremote a\nca other.crt\n", read)
	checkRefusal(t, err, domain.RouteFileMissing, 4)
}

func checkRefusal(t *testing.T, err error, problem domain.RouteProblem, line int) {
	t.Helper()
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Problem != problem || refusal.Line != line {
		t.Errorf("refused with %v, want %s in line %d", err, problem, line)
	}
}

// TestDangerousSettings names every setting that runs a program or loads code, in all the
// ways in which a file can hold it.
func TestDangerousSettings(t *testing.T) {
	t.Parallel()
	for _, setting := range []string{
		"up /etc/openvpn/update-resolv-conf", "down /bin/x", "route-up x", "route-pre-down x", "ipchange x", "tls-verify x", "plugin /tmp/evil.so",
		"script-security 2", "dns-updown /bin/x", "management 0.0.0.0 7505", "management-up-down", "config other.ovpn", "iproute /tmp/ip", "cd /", "chroot /",
		"log /etc/passwd", "log-append x", "status x", "writepid x", "daemon", "engine dynamic", "providers legacy", "pkcs11-providers x", "pkcs11-pin-cache 1",
		"dev-node unix:/bin/x", "askpass x", "auth-user-pass-verify x via-env", "client-connect x", "learn-address x", "tls-export-cert x", "replay-persist x", "tmp-dir /",
		"--up x", `"up" x`, `u\p x`, "'plugin' x", "\t up\tx", "<up>\nx\n</up>", "<plugin>\n</plugin>",
		"<connection>\nup x\n</connection>",
	} {
		_, err := parse(smallest+setting+"\n", noFile)
		line := 9
		switch {
		case strings.Contains(setting, "<connection>"):
			line = 10
		case strings.Contains(setting, `\`): // openvpn does not know this backslash either
			checkRefusal(t, err, domain.RouteProfileInvalid, line)
			continue
		}
		if t.Run(setting, func(t *testing.T) { checkRefusal(t, err, domain.RouteProfileForbidden, line) }); err != nil && strings.Contains(err.Error(), "/") {
			t.Errorf("the error quotes the file: %v", err)
		}
	}
}

func TestMistakes(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		text string
		line int
	}{
		"empty":                       {"", 0},
		"unknown":                     {smallest + "frobnicate 1", 9},
		"no server":                   {"client\ndev tun\n<ca>\n" + certificate + "\n</ca>", 0},
		"no certificate of the other": {"client\ndev tun\nremote a", 0},
		"a server of its own":         {strings.Replace(smallest, "client", "mode server", 1), 1},
		"static key":                  {smallest + "secret x", 9},
		"ethernet":                    {strings.Replace(smallest, "dev tun", "dev tap", 1), 0},
		"ethernet by another name":    {smallest + "dev-type tap", 0},
		"open quote":                  {smallest + `auth "SHA1`, 9},
		"open block":                  {"client\n<ca>\n" + certificate, 2},
		"twice":                       {smallest + "<ca>\n" + certificate + "\n</ca>", 9},
		"open connection":             {smallest + "<connection>\nremote a", 0},
		"connection without server":   {smallest + "<connection>\n</connection>", 10},
		"two servers in a connection": {smallest + "<connection>\nremote a\nremote b\n</connection>", 11},
		"block in a connection":       {smallest + "<connection>\n<ca>\nx\n</ca>\n</connection>", 10},
		"proxy":                       {smallest + "http-proxy a 80", 9},
		"compression":                 {smallest + "comp-lzo", 9},
		"compression by name":         {smallest + "compress lz4", 9},
		"port":                        {smallest + "remote a http", 9},
		"high port":                   {smallest + "remote a 65536", 9},
		"port zero":                   {smallest + "port 0", 9},
		"protocol":                    {smallest + "remote a 1 sctp", 9},
		"host":                        {smallest + "remote a/b", 9},
		"too many words":              {smallest + "cipher a b", 9},
		"word with a space":           {smallest + `cipher "a b"`, 9},
		"tiny packets":                {smallest + "tun-mtu 100", 9},
		"no certificate in the block": {"client\n<ca>\nhello\n</ca>", 2},
		"smuggled block":              {"client\n<ca>\n-----BEGIN X-----\n</key>\n-----END X-----\n</ca>", 2},
		"unfinished certificate":      {"client\n<ca>\n-----BEGIN X-----\nabc\n</ca>", 2},
		"fingerprint":                 {smallest + "peer-fingerprint 00:11", 9},
		"bad pkcs12":                  {smallest + "<pkcs12>\n!!\n</pkcs12>", 9},
	} {
		_, err := parse(tt.text, noFile)
		t.Run(name, func(t *testing.T) { checkRefusal(t, err, domain.RouteProfileInvalid, tt.line) })
	}
	_, err := parse(smallest+"<key>\n-----BEGIN ENCRYPTED PRIVATE KEY-----\nabc\n-----END ENCRYPTED PRIVATE KEY-----\n</key>", noFile)
	checkRefusal(t, err, domain.RouteKeyLocked, 9)
	_, err = parse(smallest+"<auth-user-pass>\nonly the name\n</auth-user-pass>", noFile)
	checkRefusal(t, err, domain.RouteFileInvalid, 9)
}

func TestNameServers(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"dhcp-option DNS 10.0.0.1":                                "[10.0.0.1]",
		"dhcp-option dns fd00::1":                                 "[]",
		"dhcp-option DOMAIN example.lan":                          "[]",
		"dhcp-option DNS":                                         "[]",
		"dns server 0 address 10.0.0.1 10.0.0.2:53 10.0.0.3:5353": "[10.0.0.1 10.0.0.2]",
		"dns search-domains a b c d":                              "[]",
		"dns server 0 resolve-domains 10.0.0.1":                   "[]",
	} {
		if got := fmt.Sprint(nameServers(strings.Fields(text))); got != want {
			t.Errorf("%s: %s", text, got)
		}
	}
}

// FuzzProfile: whatever the file and those beside it hold, openvpn gets only settings of
// the lists, and content that cannot be read as settings.
func FuzzProfile(f *testing.F) {
	f.Add(smallest, certificate)
	f.Add(smallest+"cert x\nverify-x509-name \"a\\\"\\nup x\"\n", "-----BEGIN X-----\n</cert>\nup x\n-----END X-----")
	f.Add(smallest+"<connection>\nremote b\n</connection>\npeer-fingerprint x\npkcs12 y\n", "up /bin/sh")
	f.Add("client\ndev tun\nremote a\nca x\nauth-user-pass y\ntls-auth z 1", certificate+"\r\n"+staticKey)
	f.Fuzz(func(t *testing.T, text, beside string) {
		p, err := parse(text, func(string, bool) ([]byte, domain.RouteProblem) { return []byte(beside), "" })
		if err != nil {
			return
		}
		checkSettings(t, p.settings(1))
	})
}

func checkSettings(t *testing.T, text string) {
	t.Helper()
	block := ""
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		name, _, _ := strings.Cut(line, " ")
		_, known := passed[name]
		switch {
		case block != "" && line == "</"+block+">":
			block = ""
		case block != "":
			if strings.ContainsAny(line, "<\"\\\x00") {
				t.Fatalf("%q in the block %s", line, block)
			}
		case slices.Contains([]string{"<connection>", "</connection>", "client", "nobind", "auth-user-pass"}, line):
		case strings.HasPrefix(line, "<"):
			if block = strings.Trim(line, "<>"); !slices.Contains(blobs, block) {
				t.Fatalf("the block %s", block)
			}
		case !known && name != "remote":
			t.Fatalf("the setting %q", line)
		default:
			if words, ok := split(line); !ok || len(words) > 9 || strings.ContainsAny(line, "\x00\r") {
				t.Fatalf("openvpn would read %q in another way", line)
			}
		}
	}
	if block != "" {
		t.Fatalf("the block %s does not end", block)
	}
}
