package metadata

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Replacement addresses for scrubbed IPs.
const (
	scrubbedIPv4 = "0.0.0.0"
	scrubbedIPv6 = "::"
)

// pathKeys hold local file paths in yt-dlp's info.json; absolute paths are
// reduced to their base name.
var pathKeys = map[string]bool{
	"filename":          true,
	"_filename":         true,
	"filepath":          true,
	"infojson_filename": true,
	"__finaldir":        true,
}

// signedURLKeys hold media URLs in yt-dlp's info.json; signed ones are
// emptied. The url and path of a fragments entry are handled too.
var signedURLKeys = map[string]bool{
	"url":               true,
	"manifest_url":      true,
	"fragment_base_url": true,
}

var (
	// expireParamRE and signatureParamRE find the expire= and the sig=,
	// signature= or lsig= query parameters of a signed URL.
	expireParamRE    = regexp.MustCompile(`(?i)(?:^|[?&;])expire=`)
	signatureParamRE = regexp.MustCompile(`(?i)(?:^|[?&;])(?:sig|signature|lsig)=`)
	// ipContextRE finds the value of an ip= query parameter (plain, or
	// percent-encoded once or twice inside another URL) or of an ip/<addr>
	// path segment, as used by YouTube's signed media URLs. Colons of IPv6
	// values may be percent-encoded too.
	ipContextRE = regexp.MustCompile(`(?i)ip(?:=|%3D|%253D|/)((?:[0-9A-F.:]|%(?:25)?3A)+)`)
	// ipv6RunRE finds candidate IPv6 literals.
	ipv6RunRE = regexp.MustCompile(`(?i)(?:[0-9A-F.:]|%(?:25)?3A)+`)
	// ipv4RE finds candidate dotted-quad IPv4 literals.
	ipv4RE = regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`)
	// ipv4PrefixRE is a dotted quad at the start of a string.
	ipv4PrefixRE = regexp.MustCompile(`^\d{1,3}(?:\.\d{1,3}){3}`)
	// colonRE is a colon, plain or percent-encoded once or twice.
	colonRE = regexp.MustCompile(`(?i):|%(?:25)?3A`)
	// encodedColonRE is a percent-encoded (once or twice) colon.
	encodedColonRE = regexp.MustCompile(`(?i)%(?:25)?3A`)
	// productTokenRE matches a "Name/" product token right before a version
	// number, as in "Chrome/146.0.0.0", which is not an IP address. Only
	// versions ending in ".0.0" are exempt: such a value is a network
	// address, never a host's.
	productTokenRE = regexp.MustCompile(`(?:^|[\s(;,])[A-Za-z][A-Za-z0-9_-]*/$`)
	// windowsAbsRE matches an absolute Windows path.
	windowsAbsRE = regexp.MustCompile(`^(?:[A-Za-z]:[\\/]|\\\\)`)
)

// Scrub removes private data from a raw yt-dlp info.json document (D32) and
// returns the cleaned JSON:
//
//   - IP addresses in ip= query parameters and /ip/<addr>/ path segments of
//     signed media URLs, in plain or percent-encoded form, and any other
//     literal IPv4 or IPv6 address in any string become 0.0.0.0 or ::;
//   - signed media URLs, which work as bearer links until they expire, are
//     emptied: the url, manifest_url and fragment_base_url values and the url
//     and path of fragments entries whose host ends in googlevideo.com or
//     that carry expire= together with sig=, signature= or lsig=;
//   - request headers are limited to common non-authentication headers, and
//     every "cookies" key is removed;
//   - absolute local paths in filename, _filename, filepath, infojson_filename,
//     __finaldir and __files_to_move are reduced to their base names.
//
// Everything else is kept, numbers with their exact digits. Object keys are
// sorted, so the output is stable. Invalid JSON yields domain.ErrInvalidInfo.
func Scrub(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrInvalidInfo, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing data after JSON document", domain.ErrInvalidInfo)
	}

	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(scrubValue(doc)); err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrInvalidInfo, err)
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// scrubValue cleans v recursively.
func scrubValue(v any) any {
	switch v := v.(type) {
	case map[string]any:
		return scrubObject(v)
	case []any:
		for i, x := range v {
			v[i] = scrubValue(x)
		}
		return v
	case string:
		return scrubString(v)
	default:
		return v
	}
}

func scrubObject(m map[string]any) map[string]any {
	for k, x := range m {
		switch {
		case strings.EqualFold(k, "cookies"):
			delete(m, k)
		case signedURLKeys[k] && isSignedMediaURL(x):
			m[k] = ""
		case k == "fragments":
			m[k] = scrubValue(blankSignedFragments(x))
		case strings.EqualFold(k, "http_headers"):
			if headers, ok := safeRequestHeaders(x); ok {
				m[k] = scrubValue(headers)
			} else {
				delete(m, k)
			}
		case pathKeys[k]:
			m[k] = scrubValue(baseIfAbs(x))
		case k == "__files_to_move":
			m[k] = scrubValue(filesToMove(x))
		default:
			m[k] = scrubValue(x)
		}
	}
	return m
}

// blankSignedFragments empties the signed url and path values of the entries
// of a fragments list.
func blankSignedFragments(v any) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}
	for _, x := range list {
		frag, ok := x.(map[string]any)
		if !ok {
			continue
		}
		for _, k := range []string{"url", "path"} {
			if isSignedMediaURL(frag[k]) {
				frag[k] = ""
			}
		}
	}
	return list
}

// isSignedMediaURL reports whether v is a string holding a signed media URL:
// one whose host ends in googlevideo.com, or that carries an expire=
// parameter together with sig=, signature= or lsig=.
func isSignedMediaURL(v any) bool {
	s, ok := v.(string)
	if !ok || s == "" {
		return false
	}
	if u, err := url.Parse(s); err == nil {
		host := strings.ToLower(u.Hostname())
		if host == "googlevideo.com" || strings.HasSuffix(host, ".googlevideo.com") {
			return true
		}
	}
	return expireParamRE.MatchString(s) && signatureParamRE.MatchString(s)
}

func safeRequestHeaders(v any) (map[string]any, bool) {
	headers, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	for name, value := range headers {
		switch strings.ToLower(name) {
		case "user-agent", "accept", "accept-language", "accept-encoding", "sec-fetch-mode":
			if _, ok := value.(string); !ok {
				delete(headers, name)
			}
		default:
			delete(headers, name)
		}
	}
	return headers, true
}

// filesToMove reduces the paths of yt-dlp's __files_to_move, an object of
// temporary → final paths (or a list of paths), to base names.
func filesToMove(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			out[FileName(k)] = baseIfAbs(x)
		}
		return out
	case []any:
		for i, x := range v {
			v[i] = baseIfAbs(x)
		}
		return v
	default:
		return v
	}
}

// baseIfAbs returns the base name of an absolute or home-relative path and
// leaves every other value alone.
func baseIfAbs(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") || windowsAbsRE.MatchString(s) {
		return FileName(strings.TrimRight(s, `/\`))
	}
	return s
}

// scrubString replaces the IP addresses in s.
func scrubString(s string) string {
	s = replaceIPContexts(s)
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
		for _, m := range ipv6InRun(s, start, end) {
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
// colon it must not touch a letter, digit or '_' either.
func ipv6InRun(s string, start, end int) []ipv6Match {
	cuts := ipv6Cuts(s, start, end)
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
		value := s[start:end]
		if isAlnum(byteAt(s, start-1)) || byteAt(s, start-1) == '.' || isAlnum(byteAt(s, end)) ||
			(byteAt(s, end) == '.' && isDigit(byteAt(s, end+1))) ||
			(strings.HasSuffix(value, ".0.0") && productTokenRE.MatchString(s[:start])) ||
			!validIPv4(value) {
			return 0, 0, ""
		}
		return start, end, scrubbedIPv4
	})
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
	decoded := encodedColonRE.ReplaceAllString(value, ":")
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
	addr, err := netip.ParseAddr(s)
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
