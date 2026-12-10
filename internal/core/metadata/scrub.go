package metadata

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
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

var (
	// ipContextRE finds the value of an ip= query parameter (plain, or
	// percent-encoded once or twice inside another URL) or of an /ip/<addr>/
	// path segment, as used by YouTube's signed media URLs. Colons of IPv6
	// values may be percent-encoded too.
	ipContextRE = regexp.MustCompile(`(?i)(?:ip(?:=|%3D|%253D)|/ip/)((?:[0-9A-F.:]|%(?:25)?3A)+)`)
	// ipv6RunRE finds candidate IPv6 literals.
	ipv6RunRE = regexp.MustCompile(`(?i)(?:[0-9A-F.:]|%(?:25)?3A)+`)
	// ipv4RE finds candidate dotted-quad IPv4 literals.
	ipv4RE = regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`)
	// ipv4PrefixRE is a dotted quad at the start of a string.
	ipv4PrefixRE = regexp.MustCompile(`^\d{1,3}(?:\.\d{1,3}){3}`)
	// encodedColonRE is a percent-encoded (once or twice) colon.
	encodedColonRE = regexp.MustCompile(`(?i)%(?:25)?3A`)
	// productTokenRE matches a "Name/" product token right before a version
	// number, as in "Chrome/146.0.0.0", which is not an IP address.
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
//   - Cookie headers inside http_headers and every "cookies" key are removed;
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
		case k == "http_headers":
			m[k] = scrubValue(dropCookieHeaders(x))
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

// dropCookieHeaders removes Cookie headers from an http_headers object.
func dropCookieHeaders(v any) any {
	headers, ok := v.(map[string]any)
	if !ok {
		return v
	}
	for name := range headers {
		if strings.EqualFold(name, "Cookie") {
			delete(headers, name)
		}
	}
	return headers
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
		if v4 := ipv4PrefixRE.FindString(value); v4 != "" && validIPv4(v4) {
			return start, start + len(v4), scrubbedIPv4
		}
		return 0, 0, ""
	})
}

// replaceIPv6Literals replaces free-standing IPv6 addresses.
func replaceIPv6Literals(s string) string {
	return replaceMatches(s, ipv6RunRE, func(s string, loc []int) (int, int, string) {
		start, end := loc[0], loc[1]
		for end > start && s[end-1] == '.' {
			end--
		}
		value := s[start:end]
		decoded := encodedColonRE.ReplaceAllString(value, ":")
		if strings.Count(decoded, ":") < 2 || !strings.ContainsAny(decoded, "0123456789") ||
			isWordByte(s, start-1) || byteAt(s, start-1) == '%' || isWordByte(s, end) {
			return 0, 0, ""
		}
		if repl, ok := ipReplacement(value); ok {
			return start, end, repl
		}
		return 0, 0, ""
	})
}

// replaceIPv4Literals replaces free-standing IPv4 addresses, but not version
// numbers such as "vp09.00.40.08", "1.2.3.4.5" or "Chrome/146.0.0.0".
func replaceIPv4Literals(s string) string {
	return replaceMatches(s, ipv4RE, func(s string, loc []int) (int, int, string) {
		start, end := loc[0], loc[1]
		if isWordByte(s, start-1) || byteAt(s, start-1) == '.' || isWordByte(s, end) ||
			(byteAt(s, end) == '.' && isDigit(byteAt(s, end+1))) ||
			productTokenRE.MatchString(s[:start]) || !validIPv4(s[start:end]) {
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

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// isWordByte reports whether s[i] is an ASCII letter, digit or underscore.
func isWordByte(s string, i int) bool {
	c := byteAt(s, i)
	return isDigit(c) || c == '_' || (c|0x20 >= 'a' && c|0x20 <= 'z')
}
