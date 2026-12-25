package routeovpn

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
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
		return fmt.Sprintf("the OpenVPN file cannot be used (%s)", r.Problem)
	}
	return fmt.Sprintf("the OpenVPN file cannot be used (%s, line %d)", r.Problem, r.Line)
}

// profile is what the program uses of an OpenVPN file. openvpn never sees the file
// itself, only what settings writes from the parts that were understood.
type profile struct {
	lines []string
	// remotes are the lines for each server, and via the host and port of the first.
	remotes [][]string
	via     string
	login   bool // the server wants a user name and a password
	user    string
	pass    string
	dns     []netip.Addr
	mtu     int
	// ignored are the settings of the file that have no effect here.
	ignored []string
}

// Format implements fmt.Formatter, so that no text shows a key.
func (*profile) Format(state fmt.State, _ rune) { _, _ = state.Write([]byte("(hidden)")) }

// rule describes the values of a setting that goes on to openvpn.
type rule struct {
	least, most int
	value       *regexp.Regexp
}

var (
	portText = regexp.MustCompile(`^([1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5])$`)
	number   = regexp.MustCompile(`^[0-9]{1,10}$`)
	word     = regexp.MustCompile(`^[A-Za-z0-9?][A-Za-z0-9.:_+?@=!-]*$`)
	anything = regexp.MustCompile(`^[\x20-\x7e]+$`)
	hostName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)
	protocol = regexp.MustCompile(`^(udp|tcp|tcp-client)$|^(udp|tcp)[46]$|^tcp[46]-client$`)
	print256 = regexp.MustCompile(`^[0-9A-Fa-f]{2}(:[0-9A-Fa-f]{2}){31}$`)
	pemLine  = regexp.MustCompile(`^[A-Za-z0-9+/=:,. -]*$`)
)

// passed are the settings that go on to openvpn. Everything that is not in one of these
// lists refuses the file.
var passed = map[string]rule{
	"proto": {1, 1, protocol}, "port": {1, 1, portText}, "rport": {1, 1, portText},
	"remote-random": {}, "remote-random-hostname": {}, "float": {},
	"key-direction": {1, 1, regexp.MustCompile(`^[01]$`)},
	"cipher":        {1, 1, word}, "data-ciphers": {1, 1, word}, "data-ciphers-fallback": {1, 1, word}, "auth": {1, 1, word},
	"tls-version-min": {1, 2, word}, "tls-version-max": {1, 1, word},
	"tls-cipher": {1, 1, word}, "tls-ciphersuites": {1, 1, word}, "tls-groups": {1, 1, word}, "tls-cert-profile": {1, 1, word},
	"remote-cert-tls": {1, 1, regexp.MustCompile(`^(server|client)$`)}, "remote-cert-eku": {1, 1, anything}, "remote-cert-ku": {0, 8, word},
	"verify-x509-name": {1, 2, anything},
	"reneg-sec":        {1, 2, number}, "reneg-bytes": {1, 1, number}, "reneg-pkts": {1, 1, number},
	"hand-window": {1, 1, number}, "tran-window": {1, 1, number}, "tls-timeout": {1, 1, number},
	"ping": {1, 1, number}, "ping-restart": {1, 1, number}, "keepalive": {2, 2, number},
	"tun-mtu": {1, 1, number}, "mssfix": {0, 2, word}, "fragment": {1, 2, word}, "explicit-exit-notify": {0, 1, number},
	"replay-window": {1, 2, number}, "sndbuf": {1, 1, number}, "rcvbuf": {1, 1, number},
	// These only keep the form of packets that old servers want. Real compression can give
	// away what is inside.
	"comp-lzo": {1, 1, regexp.MustCompile(`^no$`)}, "compress": {0, 1, regexp.MustCompile(`^stub(-v2)?$`)},
}

// inConnection are the settings that a <connection> may hold.
var inConnection = []string{"proto", "port", "rport", "float", "tun-mtu", "mssfix", "fragment", "explicit-exit-notify"}

// decided are the settings that this program chooses itself, or that change nothing worth
// a word.
var decided = []string{
	"client", "tls-client", "pull", "dev", "dev-type", "nobind", "persist-key", "persist-tun", "resolv-retry", "connect-retry",
	"connect-retry-max", "connect-timeout", "server-poll-timeout", "auth-nocache", "auth-retry", "verb", "mute", "mute-replay-warnings",
	"ping-exit", "ping-timer-rem", "fast-io", "disable-dco", "ignore-unknown-option", "tls-exit", "push-peer-info",
}

// ineffective are the settings that would change the network of the computer or the
// rights of openvpn. The owner is told about them.
var ineffective = []string{
	"route", "route-ipv6", "route-gateway", "route-metric", "route-delay", "route-method", "route-nopull", "route-noexec",
	"redirect-gateway", "redirect-private", "topology", "dhcp-option", "dns", "block-outside-dns", "block-ipv6", "register-dns",
	"allow-pull-fqdn", "pull-filter", "setenv", "setenv-safe", "user", "group", "ip-win32", "tap-sleep", "txqueuelen", "windows-driver",
}

// dangerous are the settings that run a program, load code, or read and write other
// files. They have an answer of their own, because owners meet them: some providers let a
// script change the DNS of the computer.
var dangerous = []string{
	"up", "down", "up-delay", "up-restart", "down-pre", "route-up", "route-pre-down", "ipchange", "tls-verify", "auth-user-pass-verify",
	"client-connect", "client-disconnect", "learn-address", "tls-crypt-v2-verify", "plugin", "script-security", "dns-updown", "iproute",
	"config", "cd", "chroot", "log", "log-append", "status", "writepid", "daemon", "syslog", "replay-persist", "tls-export-cert", "tmp-dir",
	"dev-node", "engine", "providers", "management", "management-client", "management-external-key", "management-external-cert",
	"pkcs11-providers", "pkcs11-id", "pkcs11-id-management", "askpass", "x509-track", "mlock", "nice",
}

// blobs are the settings with the content of a file: here in the file itself, or in
// another one beside it.
var blobs = []string{
	"ca", "cert", "key", "extra-certs", "pkcs12", "tls-auth", "tls-crypt", "tls-crypt-v2", "peer-fingerprint", "crl-verify", "auth-user-pass",
}

// public are the blobs that everybody may see.
var public = []string{"ca", "cert", "extra-certs", "crl-verify"}

// reader reads a file that a profile names. One with a secret must be closed to others.
type reader func(name string, secret bool) ([]byte, domain.RouteProblem)

// parser reads one profile.
type parser struct {
	*profile
	read       reader
	client     bool
	pull       bool
	trusted    bool // something tells which server is the right one
	device     string
	deviceType string
	seen       map[string]bool
	plain      [][]string // servers outside of <connection>
	plainVia   string
	at         int // the line that is read
	connection *[]string
}

// parse reads a file in the format of openvpn(8).
func parse(text string, read reader) (*profile, error) {
	p := &parser{profile: &profile{mtu: deviceLimit}, read: read, seen: map[string]bool{}}
	lines := strings.Split(strings.TrimPrefix(text, "\ufeff"), "\n")
	for next := 0; next < len(lines); {
		p.at = next + 1
		words, ok := split(strings.TrimRight(lines[next], "\r"))
		next++
		if !ok {
			return nil, p.refuse(domain.RouteProfileInvalid)
		}
		if len(words) == 0 {
			continue
		}
		name := strings.TrimPrefix(words[0], "--")
		var err error
		if tag, found := strings.CutPrefix(name, "<"); found && strings.HasSuffix(tag, ">") && len(words) == 1 {
			var used int
			used, err = p.block(strings.TrimSuffix(tag, ">"), lines[next:])
			next += used
		} else {
			err = p.setting(name, words[1:])
		}
		if err != nil {
			return nil, err
		}
	}
	return p.finish()
}

// block reads what begins with a line such as <ca>, and returns how many of the lines
// after it belong to it.
func (p *parser) block(tag string, lines []string) (used int, err error) {
	switch {
	case tag == "connection" && p.connection == nil:
		p.connection = &[]string{}
		return 0, nil
	case tag == "/connection" && p.connection != nil:
		return 0, p.endConnection()
	}
	end := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "</"+tag+">") })
	if end < 0 || !slices.Contains(blobs, tag) || p.connection != nil {
		return 0, p.refuse(p.verdict(tag))
	}
	return end + 1, p.blob(tag, strings.Join(lines[:end], "\n"))
}

func (p *parser) refuse(problem domain.RouteProblem) error {
	return &Refusal{Problem: problem, Line: p.at}
}

// verdict is the problem of a setting that is not used.
func (p *parser) verdict(name string) domain.RouteProblem {
	if slices.Contains(dangerous, name) || strings.HasPrefix(name, "management") || strings.HasPrefix(name, "pkcs11-") {
		return domain.RouteProfileForbidden
	}
	return domain.RouteProfileInvalid
}

func (p *parser) setting(name string, values []string) error {
	if name == "ncp-ciphers" { // its name before OpenVPN 2.5
		name = "data-ciphers"
	}
	switch {
	case p.connection != nil && name != "remote" && !slices.Contains(inConnection, name) && !slices.Contains(decided, name):
		return p.refuse(p.verdict(name))
	case name == "remote":
		return p.remote(values)
	case slices.Contains(blobs, name):
		return p.file(name, values)
	case slices.Contains(decided, name):
		return p.decide(name, values)
	case slices.Contains(ineffective, name):
		p.dns = append(p.dns, nameServers(append([]string{name}, values...))...)
		if !slices.Contains(p.ignored, name) {
			p.ignored = append(p.ignored, name)
		}
		return nil
	}
	return p.handOn(name, values)
}

// handOn writes a setting for openvpn when its values have the right form.
func (p *parser) handOn(name string, values []string) error {
	allowed, known := passed[name]
	if !known {
		return p.refuse(p.verdict(name))
	}
	if len(values) < allowed.least || len(values) > allowed.most ||
		slices.ContainsFunc(values, func(value string) bool { return !allowed.value.MatchString(value) }) {
		return p.refuse(domain.RouteProfileInvalid)
	}
	if name == "tun-mtu" {
		size, err := strconv.Atoi(values[0])
		if err != nil || size < leastMTU {
			return p.refuse(domain.RouteProfileInvalid)
		}
		p.mtu = min(p.mtu, size)
	}
	p.put(write(name, values...))
	return nil
}

// put adds a line for openvpn.
func (p *parser) put(line string) {
	if p.connection != nil {
		*p.connection = append(*p.connection, line)
		return
	}
	p.lines = append(p.lines, line)
}

// decide notes what the file says about a setting that the program chooses itself.
func (p *parser) decide(name string, values []string) error {
	first := ""
	if len(values) > 0 {
		first = values[0]
	}
	switch name {
	case "client":
		p.client, p.pull = true, true
	case "tls-client":
		p.client = true
	case "pull":
		p.pull = true
	case "dev":
		p.device = first
	case "dev-type":
		p.deviceType = first
	}
	return nil
}

func (p *parser) remote(values []string) error {
	if len(values) < 1 || len(values) > 3 || !hostName.MatchString(values[0]) {
		return p.refuse(domain.RouteProfileInvalid)
	}
	port := ""
	if len(values) > 1 {
		if port = values[1]; !portText.MatchString(port) {
			return p.refuse(domain.RouteProfileInvalid)
		}
	}
	if len(values) > 2 && !protocol.MatchString(values[2]) {
		return p.refuse(domain.RouteProfileInvalid)
	}
	via, line := values[0], write("remote", values...)
	if port != "" {
		via = net.JoinHostPort(values[0], port)
	}
	if p.connection == nil {
		p.plain = append(p.plain, []string{line})
		if p.plainVia == "" {
			p.plainVia = via
		}
		return nil
	}
	if slices.ContainsFunc(*p.connection, func(line string) bool { return strings.HasPrefix(line, "remote ") }) {
		return p.refuse(domain.RouteProfileInvalid)
	}
	p.put(line)
	if p.via == "" {
		p.via = via
	}
	return nil
}

func (p *parser) endConnection() error {
	lines := *p.connection
	if !slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "remote ") }) {
		return p.refuse(domain.RouteProfileInvalid)
	}
	p.remotes = append(p.remotes, append(append([]string{"<connection>"}, lines...), "</connection>"))
	p.connection = nil
	return nil
}

// file reads the file that a setting names.
func (p *parser) file(name string, values []string) error {
	switch {
	case name == "auth-user-pass" && len(values) == 0:
		p.login = true
		return nil
	case name == "peer-fingerprint" && len(values) == 1:
		return p.blob(name, values[0])
	case name == "tls-auth" && len(values) == 2 && passed["key-direction"].value.MatchString(values[1]):
		p.put(write("key-direction", values[1]))
	case len(values) != 1:
		return p.refuse(domain.RouteProfileInvalid)
	}
	content, problem := p.read(values[0], !slices.Contains(public, name))
	if problem != "" {
		return p.refuse(problem)
	}
	if name == "pkcs12" {
		return p.blob(name, base64.StdEncoding.EncodeToString(content))
	}
	return p.blob(name, string(content))
}

// blob takes over the content of a file. Only known forms go on: a line such as </ca> in
// it could smuggle settings past the lists.
func (p *parser) blob(name, content string) error {
	content = strings.ReplaceAll(content, "\r", "")
	if p.seen[name] {
		return p.refuse(domain.RouteProfileInvalid)
	}
	p.seen[name] = true
	if name == "auth-user-pass" {
		return p.takeLogin(content)
	}
	if name == "key" && strings.Contains(content, "ENCRYPTED") {
		return p.refuse(domain.RouteKeyLocked)
	}
	var lines []string
	switch name {
	case "peer-fingerprint":
		lines = fingerprints(content)
	case "pkcs12":
		lines = base64Lines(content)
	default:
		lines = pem(content)
	}
	if len(lines) == 0 {
		return p.refuse(domain.RouteProfileInvalid)
	}
	p.trusted = p.trusted || slices.Contains([]string{"ca", "peer-fingerprint", "pkcs12"}, name)
	p.lines = append(p.lines, "<"+name+">")
	p.lines = append(append(p.lines, lines...), "</"+name+">")
	return nil
}

func (p *parser) takeLogin(content string) error {
	lines := strings.Split(strings.Trim(content, "\n"), "\n")
	if len(lines) != 2 || strings.TrimSpace(lines[0]) == "" || lines[1] == "" {
		return p.refuse(domain.RouteFileInvalid)
	}
	p.login, p.user, p.pass = true, strings.TrimSpace(lines[0]), lines[1]
	return nil
}

func fingerprints(content string) []string {
	lines := strings.Fields(content)
	if slices.ContainsFunc(lines, func(line string) bool { return !print256.MatchString(line) }) {
		return nil
	}
	return lines
}

// base64Lines returns the lines of a file in base64.
func base64Lines(content string) (lines []string) {
	raw, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(content), ""))
	if err != nil {
		return nil
	}
	for chunk := range slices.Chunk([]byte(base64.StdEncoding.EncodeToString(raw)), 64) {
		lines = append(lines, string(chunk))
	}
	return lines
}

// pem returns the lines between and with -----BEGIN and -----END, or nil. The words that
// some programs write around them are left out.
func pem(content string) (lines []string) {
	inside := false
	for line := range strings.SplitSeq(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "-----BEGIN ") {
			inside = true
		}
		if !inside {
			continue
		}
		if !pemLine.MatchString(line) {
			return nil
		}
		lines = append(lines, line)
		if strings.HasPrefix(line, "-----END ") {
			inside = false
		}
	}
	if inside {
		return nil
	}
	return lines
}

// finish looks at the file as a whole.
func (p *parser) finish() (*profile, error) {
	p.at = 0
	if len(p.remotes) == 0 { // openvpn prefers <connection>, too
		p.remotes, p.via = p.plain, p.plainVia
	}
	tun := p.deviceType == "tun" || p.deviceType == "" && strings.HasPrefix(p.device, "tun")
	if !p.client || !p.pull || !tun || !p.trusted || len(p.remotes) == 0 || p.connection != nil {
		return nil, p.refuse(domain.RouteProfileInvalid)
	}
	return p.profile, nil
}

// settings returns the file for openvpn, beginning with the server number first.
func (p *profile) settings(first int) string {
	var text strings.Builder
	line := func(line string) { text.WriteString(line + "\n") }
	line("client")
	line("nobind")
	if p.login {
		line("auth-user-pass")
	}
	for _, one := range p.lines {
		line(one)
	}
	for i := range min(len(p.remotes), mostRemotes) {
		for _, one := range p.remotes[(first+i)%len(p.remotes)] {
			line(one)
		}
	}
	return text.String()
}

// nameServers returns the IPv4 addresses of DNS servers in one setting, as a file or a
// server writes it.
func nameServers(words []string) (found []netip.Addr) {
	switch {
	case len(words) >= 3 && words[0] == "dhcp-option" && strings.EqualFold(words[1], "DNS"):
		words = words[2:3]
	case len(words) >= 5 && words[0] == "dns" && words[1] == "server" && words[3] == "address":
		words = words[4:]
	default:
		return nil
	}
	for _, text := range words {
		if address, err := netip.ParseAddr(strings.TrimSuffix(text, ":53")); err == nil && address.Is4() {
			found = append(found, address)
		}
	}
	return found
}

// write returns a line for openvpn. Everything is in quotes, so that no value can be read
// as something else.
func write(name string, values ...string) string {
	for _, value := range values {
		name += ` "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
	}
	return name
}

// split takes a line apart like parse_line of OpenVPN: values in quotes, a backslash
// before a special character, and # or ; before a comment.
func split(line string) (words []string, ok bool) {
	s := splitter{}
	for _, c := range line {
		if !s.take(c) {
			return nil, false
		}
		if s.comment {
			return s.words, true
		}
	}
	if s.inside {
		s.end()
	}
	return s.words, s.quote == 0 && !s.escaped
}

type splitter struct {
	words   []string
	word    strings.Builder
	inside  bool // of a word without quotes
	quote   rune
	escaped bool
	comment bool
}

func (s *splitter) end() {
	s.words = append(s.words, s.word.String())
	s.word.Reset()
	s.inside, s.quote = false, 0
}

func (s *splitter) take(c rune) (ok bool) {
	space := c == ' ' || c == '\t' || c == '\v' || c == '\f'
	switch {
	case s.escaped:
		s.word.WriteRune(c)
		s.inside, s.escaped = s.quote == 0, false
		return c == '\\' || c == '"' || space
	case c == '\\' && s.quote != '\'':
		s.escaped = true
	case s.quote != 0:
		if c == s.quote {
			s.end()
		} else {
			s.word.WriteRune(c)
		}
	case s.inside:
		if space {
			s.end()
		} else {
			s.word.WriteRune(c)
		}
	case !space:
		s.begin(c)
	}
	return true
}

// begin looks at the first character of a word.
func (s *splitter) begin(c rune) {
	switch c {
	case '#', ';':
		s.comment = true
	case '"', '\'':
		s.quote = c
	default:
		s.word.WriteRune(c)
		s.inside = true
	}
}
