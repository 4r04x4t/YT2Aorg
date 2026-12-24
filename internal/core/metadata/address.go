package metadata

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// This file finds and replaces IP addresses in text.

// Replacement addresses for scrubbed IPs.
const (
	scrubbedIPv4 = "0.0.0.0"
	scrubbedIPv6 = "::"
)

var (
	// ipContextRE finds the value of an ip= query parameter (plain, or
	// percent-encoded once or more inside another URL) or of an ip/<addr>
	// path segment, as used by YouTube's signed media URLs. Colons and dots
	// of the value may be percent-encoded too.
	ipContextRE = regexp.MustCompile(`(?i)ip(?:=|/|%(?:25)*(?:3D|2F))((?:[0-9A-F.:]|%(?:25)*(?:3A|2E))+)`)
	// numericIPRE finds an ip= (or Bilibili's oi=) value that is an IPv4
	// address written as a decimal or hexadecimal number.
	numericIPRE = regexp.MustCompile(
		`(?i)(?:^|[^A-Z0-9]|%(?:25)*[0-9A-F]{2})(?:ip|oi)(?:=|/|%(?:25)*(?:3D|2F))(0x[0-9A-F]{1,8}|\d{8,10})\b`)
	// ipv6RunRE finds candidate IPv6 literals.
	ipv6RunRE = regexp.MustCompile(`(?i)(?:[0-9A-F.:]|%(?:25)*3A)+`)
	// ipv4RE finds candidate dotted-quad IPv4 literals; the dots may be
	// percent-encoded.
	ipv4RE = regexp.MustCompile(`(?i)\d{1,3}(?:(?:\.|%(?:25)*2E)\d{1,3}){3}`)
	// ipv4PrefixRE is a dotted quad at the start of a string.
	ipv4PrefixRE = regexp.MustCompile(`^\d{1,3}(?:\.\d{1,3}){3}`)
	// colonRE is a colon, plain or percent-encoded once or more.
	colonRE = regexp.MustCompile(`(?i):|%(?:25)*3A`)
	// encodedColonRE and encodedDotRE are a percent-encoded colon and dot.
	encodedColonRE = regexp.MustCompile(`(?i)%(?:25)*3A`)
	encodedDotRE   = regexp.MustCompile(`(?i)%(?:25)*2E`)
	// escapeStartRE and escapeEndRE are a percent-encoded character at the
	// start and at the end of a string.
	escapeStartRE = regexp.MustCompile(`(?i)^%(?:25)*[0-9A-F]{2}`)
	escapeEndRE   = regexp.MustCompile(`(?i)%(?:25)*[0-9A-F]{2}$`)
	// productTokenRE matches a "Name/" product token right before a version
	// number, as in "Chrome/146.0.0.0", which is not an IP address. Only
	// versions ending in ".0.0" are exempt: such a value is a network
	// address, never a host's. The text may be percent-encoded.
	productTokenRE = regexp.MustCompile(
		`(?i)(?:^|[\s(;,+]|%(?:25)*(?:20|28|2C|3B))[A-Z][A-Z0-9_-]*(?:/|%(?:25)*2F)$`)
)

// scrubString replaces the IP addresses in s.
func scrubString(s string) string {
	s = replaceIPContexts(s)
	s = replaceNumericIPs(s)
	s = replaceIPv6Literals(s)
	return replaceIPv4Literals(s)
}

// replaceIPContexts replaces ip= and /ip/ values that are IP addresses.
func replaceIPContexts(s string) string {
	return replaceMatches(s, ipContextRE, func(s string, loc []int) (int, int, string) {
		start, end := loc[2], loc[3]
		value := s[start:end]
		if repl, ok := ipReplacement(value); ok {
			return start, end, repl
		}
		if v4 := ipv4PrefixRE.FindString(value); v4 != "" && lenientIPv4(v4) {
			return start, start + len(v4), scrubbedIPv4
		}
		return 0, 0, ""
	})
}

// replaceNumericIPs replaces ip= values that are an IPv4 address written as a
// number, such as 3405803785 or 0xCB007109.
func replaceNumericIPs(s string) string {
	return replaceMatches(s, numericIPRE, func(s string, loc []int) (int, int, string) {
		if start, end := loc[2], loc[3]; isNumericIPv4(s[start:end]) {
			return start, end, scrubbedIPv4
		}
		return 0, 0, ""
	})
}

// isNumericIPv4 reports whether s is a number that stands for an IPv4 address
// from 1.0.0.0 on.
func isNumericIPv4(s string) bool {
	n, err := strconv.ParseUint(s, 0, 32)
	return err == nil && n >= 1<<24
}

// isAddress reports whether s as a whole is an IP address in any notation.
func isAddress(s string) bool {
	_, ok := ipReplacement(s)
	return ok || lenientIPv4(s) || isNumericIPv4(s)
}

// maxIPv6Len is the length of the longest IPv6 text form
// ("ffff:ffff:ffff:ffff:ffff:ffff:255.255.255.255").
const maxIPv6Len = 45

// maxIPv6Colons is the most colons an IPv6 address holds ("1:2:3:4:5:6:7::").
const maxIPv6Colons = 8

// ipv6Match is the [start, end) range of an IPv6 address and its replacement.
type ipv6Match struct {
	start, end int
	repl       string
}

// replaceIPv6Literals replaces free-standing IPv6 addresses. A run of hex
// digits, dots and colons that is not an address as a whole may still hold
// one between its colons, as in "ip:2001:db8::7" or "2001:db8::7:"; the
// leftmost, longest such address is replaced and the search goes on after it.
func replaceIPv6Literals(s string) string {
	var b strings.Builder
	last := 0
	for _, loc := range ipv6RunRE.FindAllStringIndex(s, -1) {
		start, end := loc[0], loc[1]
		for end > start && s[end-1] == '.' {
			end--
		}
		// The first digits may belong to an escape, as in "%222001:db8::7".
		escaped := false
		if start > 0 && s[start-1] == '%' {
			if esc := escapeStartRE.FindString(s[start-1 : end]); esc != "" {
				start, escaped = start-1+len(esc), true
			}
		}
		for _, m := range ipv6InRun(s, start, end, escaped) {
			b.WriteString(s[last:m.start])
			b.WriteString(m.repl)
			last = m.end
		}
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// ipv6InRun returns the IPv6 addresses in s[start:end], a candidate run,
// left to right and without overlap. An address starts at the run's start or
// at a colon and ends at the run's end or at a colon; where it touches no
// colon it must not touch a letter, digit or '_' either, unless these are the
// end of a percent-encoded character (escaped).
func ipv6InRun(s string, start, end int, escaped bool) []ipv6Match {
	cuts := ipv6Cuts(s, start, end)
	cuts[0].after = cuts[0].after || escaped
	var found []ipv6Match
	from := start
	for i, lo := range cuts {
		if lo.pos < from || (!lo.after && (isWordByte(s, lo.pos-1) || byteAt(s, lo.pos-1) == '%')) {
			continue
		}
		if m, ok := longestIPv6(s, lo, cuts[i+1:]); ok {
			found = append(found, m)
			from = m.end
		}
	}
	return found
}

// ipv6Cut is a place where an IPv6 address may start or end inside a run.
type ipv6Cut struct {
	pos           int
	before, after bool // a colon starts at pos / ends right before pos
	colons        int  // colons of the run that end at or before pos
}

// ipv6Cuts returns the cuts of s[start:end]: its ends and both sides of
// every (possibly percent-encoded) colon, in order and without duplicates.
func ipv6Cuts(s string, start, end int) []ipv6Cut {
	cuts := []ipv6Cut{{pos: start}}
	add := func(c ipv6Cut) {
		if last := &cuts[len(cuts)-1]; last.pos == c.pos {
			last.before = last.before || c.before
			last.after = last.after || c.after
			last.colons = c.colons
			return
		}
		cuts = append(cuts, c)
	}
	n := 0
	for _, c := range colonRE.FindAllStringIndex(s[start:end], -1) {
		add(ipv6Cut{pos: start + c[0], before: true, colons: n})
		n++
		add(ipv6Cut{pos: start + c[1], after: true, colons: n})
	}
	add(ipv6Cut{pos: end, colons: n})
	return cuts
}

// longestIPv6 returns the longest IPv6 address that starts at lo and ends at
// one of the later cuts. An address has at most maxIPv6Colons colons and
// maxIPv6Len characters (each colon may be percent-encoded as "%253A"), which
// keeps the search short.
func longestIPv6(s string, lo ipv6Cut, later []ipv6Cut) (ipv6Match, bool) {
	best, ok := ipv6Match{}, false
	for _, hi := range later {
		if hi.colons-lo.colons > maxIPv6Colons || hi.pos-lo.pos > 5*maxIPv6Len {
			break
		}
		if !hi.before && isWordByte(s, hi.pos) {
			continue
		}
		if repl, valid := ipv6Replacement(s[lo.pos:hi.pos]); valid {
			best, ok = ipv6Match{lo.pos, hi.pos, repl}, true
		}
	}
	return best, ok
}

// ipv6Replacement returns the replacement for value when it is an IPv6
// address, colons possibly percent-encoded, that holds a digit (so "a::b"
// in "std::map"-like text is kept).
func ipv6Replacement(value string) (string, bool) {
	if !strings.ContainsAny(value, "0123456789") {
		return "", false
	}
	decoded := value
	if strings.IndexByte(value, '%') >= 0 {
		decoded = encodedColonRE.ReplaceAllString(value, ":")
	}
	if len(decoded) > maxIPv6Len || strings.Count(decoded, ":") < 2 || strings.Contains(decoded, ":::") {
		return "", false
	}
	return ipReplacement(value)
}

// replaceIPv4Literals replaces free-standing IPv4 addresses, but not version
// numbers such as "vp09.00.40.08", "1.2.3.4.5" or "Chrome/146.0.0.0".
func replaceIPv4Literals(s string) string {
	return replaceMatches(s, ipv4RE, func(s string, loc []int) (int, int, string) {
		start, end := loc[0], loc[1]
		escaped := false
		if p, ok := afterEscape(s, start); ok && p < end && validIPv4(s[p:end]) {
			start, escaped = p, true
		}
		value := s[start:end]
		if (!escaped && (isAlnum(byteAt(s, start-1)) || byteAt(s, start-1) == '.')) || isAlnum(byteAt(s, end)) ||
			(byteAt(s, end) == '.' && isDigit(byteAt(s, end+1))) ||
			(strings.HasSuffix(value, ".0.0") && productTokenRE.MatchString(s[:start])) ||
			!validIPv4(value) {
			return 0, 0, ""
		}
		return start, end, scrubbedIPv4
	})
}

// maxEscapeLen is the longest percent-encoded character afterEscape looks for
// ("%25252522").
const maxEscapeLen = 9

// afterEscape returns the end of the percent-encoded character that ends at
// start or whose hexadecimal digits reach past it, as in "%2F203.0.113.9" and
// "%2293.184.216.34", where the digits "22" are not part of the address.
func afterEscape(s string, start int) (int, bool) {
	for p := start; p <= min(start+2, len(s)); p++ {
		window := s[max(0, p-maxEscapeLen):p]
		if strings.Contains(window, "%") && escapeEndRE.MatchString(window) {
			return p, true
		}
	}
	return 0, false
}

// replaceMatches rewrites s: for every match of re, decide returns the byte
// range to replace and its replacement, or an empty range to keep it.
func replaceMatches(s string, re *regexp.Regexp, decide func(s string, loc []int) (int, int, string)) string {
	var b strings.Builder
	last := 0
	for _, loc := range re.FindAllStringSubmatchIndex(s, -1) {
		start, end, repl := decide(s, loc)
		if start == end {
			continue
		}
		b.WriteString(s[last:start])
		b.WriteString(repl)
		last = end
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// ipReplacement returns the replacement for value when it is an IP address,
// keeping the percent-encoding of its colons.
func ipReplacement(value string) (string, bool) {
	decoded := encodedDotRE.ReplaceAllString(encodedColonRE.ReplaceAllString(value, ":"), ".")
	addr, err := netip.ParseAddr(decoded)
	if err != nil {
		return "", false
	}
	if addr.Is4() {
		return scrubbedIPv4, true
	}
	if enc := encodedColonRE.FindString(value); enc != "" {
		return strings.ReplaceAll(scrubbedIPv6, ":", enc), true
	}
	return scrubbedIPv6, true
}

func validIPv4(s string) bool {
	addr, err := netip.ParseAddr(encodedDotRE.ReplaceAllString(s, "."))
	return err == nil && addr.Is4()
}

// byteAt returns s[i], or 0 outside s.
func byteAt(s string, i int) byte {
	if i < 0 || i >= len(s) {
		return 0
	}
	return s[i]
}

// lenientIPv4 reports whether s is a dotted quad with octets 0-255,
// accepting zero-padded octets such as "009", which netip rejects.
func lenientIPv4(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n > 255 {
			return false
		}
	}
	return true
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isAlnum(c byte) bool { return isDigit(c) || (c|0x20 >= 'a' && c|0x20 <= 'z') }

// isWordByte reports whether s[i] is an ASCII letter, digit or underscore.
func isWordByte(s string, i int) bool {
	c := byteAt(s, i)
	return isDigit(c) || c == '_' || (c|0x20 >= 'a' && c|0x20 <= 'z')
}
