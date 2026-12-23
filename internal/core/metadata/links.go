package metadata

import (
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
)

// This file decides which web addresses of an info.json may be published.
// There are two kinds:
//
//   - media addresses (formats, manifests, subtitles, fragments) are temporary
//     and often made for one downloader. Sites put the client's address,
//     account number and signature there under ever-changing names, so the rule
//     looks at the structure: only an address without a query string and
//     without a signed path segment is kept (isTemporaryMedia). Emptying a
//     harmless one does little damage, so doubtful values count as signed;
//   - links to pages, channels and thumbnails stay usable: only credentials,
//     client addresses, signatures, tokens and personal share IDs are taken
//     out of them (cleanLink). A doubtful value may be what names the video,
//     so it is only taken out when something else shows that the link is
//     signed.

// mediaKeys hold media addresses in yt-dlp's info.json: "url" of the document,
// its formats, subtitles and fragments, "path" of fragments, "uri" of hls_aes,
// and the parts of an RTMP address.
var mediaKeys = map[string]bool{
	"url":               true,
	"path":              true,
	"manifest_url":      true,
	"fragment_base_url": true,
	"uri":               true,
	"app":               true,
	"play_path":         true,
	"player_url":        true,
	"tc_url":            true,
}

// secretParams are parameter names, in normalName form, that always hold a
// client address, a signature or a credential.
var secretParams = map[string]bool{
	// The client's address; Bilibili's oi is an IPv4 address as a number.
	"ip": true, "ipbits": true, "cip": true, "uip": true, "oi": true, "xff": true,
	// Signatures.
	"sig": true, "sigh": true, "lsig": true, "upsig": true, "uparams": true, "sparams": true,
	"lsparams": true, "policy": true, "keypairid": true, "hdnts": true, "hdnea": true,
	"hdntl": true, "hdntk": true, "pot": true,
	// Credentials. yt-dlp's own smuggled data may hold request headers.
	"pass": true, "pwd": true, "otp": true, "sso": true, "email": true, "youtubedlsmuggle": true,
}

// shareParams are parameters that sites add when a link is copied; they name
// the account or device that shared it.
var shareParams = map[string]bool{"si": true, "igsh": true, "igshid": true, "fbclid": true}

// bilibiliShareParams are the shareParams of Bilibili. A link with one of them
// also has the account that shared it, in one of the accountParams.
var bilibiliShareParams = map[string]bool{"vdsource": true, "buvid": true, "uniquek": true}

// accountParams hold the number of the account that shared a Bilibili link.
// On other sites the names are harmless; mid is often a media ID.
var accountParams = map[string]bool{"mid": true, "uid": true}

// secretParamParts mark a parameter as secret wherever they occur in its
// normalName, as in "x-amz-signature", "access_token" or "userIp".
var secretParamParts = []string{
	"token", "signature", "password", "passwd", "secret", "credential", "sessionid", "sessid",
	"sessdata", "apikey", "accesskey", "cookie", "hmac", "jwt", "csrf", "xsrf", "xamz", "xgoog",
	"clientip", "userip", "remoteip", "ipaddr",
}

// sessionParams name a session or signature, but sites also use them for
// harmless short values; they are secret when the value is opaque. ks is a
// Kaltura session.
var sessionParams = map[string]bool{"ks": true, "session": true, "sid": true, "sign": true, "ticket": true}

// ambiguousParams hold a signature on some sites and the video's ID on
// others; an opaque value is secret only in a signed link.
var ambiguousParams = map[string]bool{"code": true, "key": true, "md5": true, "s": true, "st": true}

// companionParams mean something harmless on their own, but belong to the
// client's session or the signature in a signed link.
var companionParams = map[string]bool{
	"acl": true, "cpn": true, "deadline": true, "deviceid": true, "ei": true, "exp": true,
	"expire": true, "expires": true, "login": true, "mid": true, "trid": true, "uid": true,
	"uipk": true, "user": true, "userid": true, "username": true,
}

// expiryParams hold the time until which a signed link works.
var expiryParams = map[string]bool{
	"deadline": true, "e": true, "exp": true, "expire": true, "expires": true, "expiry": true, "validto": true,
}

// signedPathNames are path segments whose next segment is a signature, as in
// "/sig/<signature>/".
var signedPathNames = map[string]bool{
	"sig": true, "lsig": true, "hmac": true, "hdnts": true, "hdnea": true, "hdntl": true, "hdntk": true,
}

var (
	// signedPathRE finds signed paths of media servers: a hash and an expiry
	// time side by side, "/<hash>/<time>/", "/<hash>,<time>/", "/<time>/<hash>/"
	// or "/<time>-0x<hash>/" (Vimeo), also with a hexadecimal time (lighttpd);
	// "/sec(<hash>)/" (Dailymotion); and a JWT or other base64 JSON object.
	signedPathRE = regexp.MustCompile(
		`(?i)/(?:[0-9a-f]{32,}|[\w-]{22})[/,]1\d{9}(?:/|$)|/1\d{9}/(?:[0-9a-f]{32,}|[\w-]{22})(?:/|$)|/1\d{9}-0x[0-9a-f]+` +
			`|/(?:[0-9a-f]{32,}|[\w-]{27}|[\w-]{43})/[4-7][0-9a-f]{7}(?:/|$)` +
			`|/sec\([^/)]+\)|/(?-i:eyJ)[\w-]{13,}`)
	// opaqueRE matches the alphabet of random values (hex, base64, JWT).
	opaqueRE = regexp.MustCompile(`^[\w.~=+/|:,-]{16,}$`)
	// hexRE matches a hexadecimal number, also written as a UUID.
	hexRE = regexp.MustCompile(`(?i)^(?:[0-9a-f]+|[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})$`)
	// expiryRE matches a Unix time in seconds.
	expiryRE = regexp.MustCompile(`^[1-9]\d{9}$`)
	// bloggerVideoRE matches Blogger's public player address; its token is the
	// only name of the video.
	bloggerVideoRE = regexp.MustCompile(`^/video\.g\?token=[\w-]+$`)
	// nameFolder drops the characters that normalName ignores.
	nameFolder = strings.NewReplacer("-", "", "_", "", ".", "", " ", "")
)

// googlevideoHost is YouTube's media domain. The full host name of a media
// address names the cache server next to the downloader, so it is private.
const googlevideoHost = "googlevideo.com"

// isTemporaryMedia reports whether the media address s must not be published:
// it carries a query string, a signed path segment, credentials or the name of
// a YouTube cache server.
func isTemporaryMedia(s string) bool {
	return strings.Contains(s, "?") || signedPathRE.MatchString(decodePercent(s)) || cleanAddress(s, true) != s
}

// cleanLink removes credentials, client addresses, signatures, tokens and
// personal share IDs from a link and keeps every other byte of it. Of a
// YouTube media address only the domain is left.
func cleanLink(s string) string { return cleanAddress(s, false) }

// cleanAddress is cleanLink. With signed, doubtful values are removed too, as
// they are when the link itself shows that it is signed.
func cleanAddress(s string, signed bool) string {
	scheme, host, rest := splitLink(s)
	switch {
	case inDomain(host, googlevideoHost):
		return scheme + googlevideoHost
	case inDomain(host, "blogger.com") && bloggerVideoRE.MatchString(rest):
		return scheme + host + rest
	}
	bilibili := inDomain(host, "bilibili.com")
	if scheme == "" { // a relative link or an ID: its first part may be secret too
		host, rest = "", s
	}
	parts := splitParts(rest)
	if bilibili {
		markParams(parts, accountParams, anyValue)
	}
	markPrivate(parts, signed)
	return scheme + host + joinParts(parts)
}

// withoutShareIDs removes only the personal share IDs from s.
func withoutShareIDs(s string) string {
	parts := splitParts(s)
	markParams(parts, shareParams, anyValue)
	return joinParts(parts)
}

// publicLink is cleanLink for a link that is published as item metadata: it
// also replaces IP addresses after the host. The host itself stays, since it
// is the address of the site, not of the downloader.
func publicLink(s string) string {
	scheme, host, rest := splitLink(cleanLink(s))
	return scheme + host + scrubString(rest)
}

// splitLink splits s into the scheme with its slashes, the host with its port
// and the rest. A user name and password before the host are left out. Without
// "//" everything up to the first separator counts as the host, as in
// "youtube.com/watch?v=x".
func splitLink(s string) (scheme, host, rest string) {
	if i := len(schemeRE.FindString(s)); strings.HasPrefix(s[i:], "//") {
		scheme, s = s[:i+2], s[i+2:]
	}
	host = s
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		host, rest = s[:i], s[i:]
	}
	if i := strings.LastIndexByte(host, '@'); scheme != "" && i > 0 { // not "lbry://@channel"
		host = host[i+1:]
	}
	return scheme, host, rest
}

// inDomain reports whether host, with or without a port, is domain or one of
// its subdomains.
func inDomain(host, domain string) bool {
	host, _, _ = strings.Cut(strings.ToLower(host), ":")
	return host == domain || strings.HasSuffix(host, "."+domain)
}

// linkPart is a piece of a link and the separator before it: a path segment
// ("/"), a parameter ("?", "&", ";") or a fragment ("#").
type linkPart struct {
	sep  byte // 0 for the text before the first separator
	text string
	drop bool
}

// markPrivate marks the parts that must not be published and reports whether
// there are any. signed says that doubtful values count as secret, as they do
// when the link has a secret or an expiry time.
func markPrivate(parts []linkPart, signed bool) bool {
	markParams(parts, shareParams, anyValue)
	if markParams(parts, bilibiliShareParams, anyValue) {
		markParams(parts, accountParams, anyValue)
	}
	if markSecrets(parts, signed) || isTimeLimited(parts) {
		markSecrets(parts, true)
		markParams(parts, companionParams, anyValue)
		markParams(parts, expiryParams, expiryRE.MatchString)
	}
	return slices.ContainsFunc(parts, func(p linkPart) bool { return p.drop })
}

// isTimeLimited reports whether the link has an expiry time and a value that
// may be the signature for it.
func isTimeLimited(parts []linkPart) bool {
	has := func(names map[string]bool, matches func(string) bool) bool {
		return slices.ContainsFunc(parts, func(p linkPart) bool { return isParam(p.text, names, matches) })
	}
	return has(expiryParams, expiryRE.MatchString) && has(ambiguousParams, isOpaque)
}

// markParams marks the parameters with one of names and a value that matches,
// and reports whether there are any.
func markParams(parts []linkPart, names map[string]bool, matches func(value string) bool) bool {
	found := false
	for i, p := range parts {
		if isParam(p.text, names, matches) {
			parts[i].drop, found = true, true
		}
	}
	return found
}

func anyValue(string) bool { return true }

// isParam reports whether text is a "name=value" with one of names, in
// normalName form, and a value that matches.
func isParam(text string, names map[string]bool, matches func(value string) bool) bool {
	name, value, ok := strings.Cut(decodePercent(text), "=")
	return ok && names[normalName(name)] && matches(value)
}

// splitParts splits s at its separators. A slash only separates path segments;
// after the first "?" or "#" it is part of a value.
func splitParts(s string) []linkPart {
	parts := []linkPart{{}}
	start, seps := 0, "/;&?#"
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(seps, s[i]) < 0 {
			continue
		}
		parts[len(parts)-1].text = s[start:i]
		parts = append(parts, linkPart{sep: s[i]})
		start = i + 1
		if s[i] == '?' || s[i] == '#' {
			seps = ";&?#"
		}
	}
	parts[len(parts)-1].text = s[start:]
	return parts
}

// markSecrets marks the secret parts and reports whether it marked any. signed
// says that the link is signed, so that doubtful values count as secret.
func markSecrets(parts []linkPart, signed bool) bool {
	found := false
	var path []int // kept path segments so far
	for i := range parts {
		p := &parts[i]
		isPath := p.sep == '/' || p.sep == 0
		switch {
		case p.drop:
		case isSecretPart(p.text, signed),
			// The rest of a secret value that holds a ";" or "?" itself.
			i > 0 && parts[i-1].drop && parts[i-1].sep != '/' && p.sep != '&' && p.sep != '#' &&
				!strings.Contains(p.text, "="):
			p.drop, found = true, true
		case isPath && len(path) > 0 && isSecretPair(parts[path[len(path)-1]].text, p.text, signed):
			parts[path[len(path)-1]].drop = true
			path = path[:len(path)-1]
			p.drop, found = true, true
		case isPath:
			path = append(path, i)
		}
	}
	return found
}

// joinParts puts the kept parts together again. When the first parameter was
// dropped, the next one takes over its "?" or "#".
func joinParts(parts []linkPart) string {
	var b strings.Builder
	var lead byte
	for _, p := range parts {
		opens := p.sep == '?' || p.sep == '#'
		if p.drop {
			if opens {
				lead = p.sep
			}
			continue
		}
		if lead != 0 && !opens {
			p.sep = lead
		}
		lead = 0
		if p.sep != 0 {
			b.WriteByte(p.sep)
		}
		b.WriteString(p.text)
	}
	return b.String()
}

// isSecretPart reports whether a path segment or parameter is a "name=value"
// with a secret name, a "~"-separated list with one (Akamai's
// "exp=1~acl=*~hmac=ff"), or holds a percent-encoded link with a private part.
func isSecretPart(text string, signed bool) bool {
	decoded := decodePercent(text)
	for part := range strings.SplitSeq(decoded, "~") {
		if name, value, ok := strings.Cut(part, "="); ok && isSecretParam(normalName(name), value, signed) {
			return true
		}
	}
	if decoded == text || !strings.ContainsAny(decoded, "/?#&;") {
		return false
	}
	// Nobody encodes a link this often to have it read.
	tooDeep := decodePercentOnce(decoded) != decoded
	return tooDeep || markPrivate(splitParts(decoded), signed)
}

func isSecretParam(name, value string, signed bool) bool {
	if sessionParams[name] || (signed && ambiguousParams[name]) {
		return isOpaque(value)
	}
	if secretParams[name] || isAuthName(name) || strings.HasSuffix(name, "session") {
		return true
	}
	for _, part := range secretParamParts {
		if strings.Contains(name, part) {
			return true
		}
	}
	return false
}

// isAuthName reports whether name is about authorization ("auth_key",
// "oauth"), not about an author.
func isAuthName(name string) bool {
	return strings.HasSuffix(name, "auth") || strings.HasPrefix(name, "authorization") ||
		(strings.HasPrefix(name, "auth") && !strings.HasPrefix(name, "author"))
}

// isSecretPair reports whether two neighbouring path segments are the name and
// value of a client address, a signature or an expiry time, as in YouTube's
// "/expire/1796918215/ip/203.0.113.7/sig/…". Users may have such names too, as
// in "/sig/my-track", so unless the link is signed the value must be random.
func isSecretPair(name, value string, signed bool) bool {
	name, value = normalName(decodePercent(name)), decodePercent(value)
	switch {
	case signedPathNames[name]:
		return isRandom(value) || (signed && value != "")
	case name == "ip":
		return isAddress(value)
	case name == "expire" || name == "expires":
		return expiryRE.MatchString(value)
	case name == "signature" || name == "token" || name == "policy" || name == "ks":
		return isRandom(value) || (signed && isOpaque(value))
	}
	return false
}

// normalName folds the spellings of a parameter name: "Key-Pair-Id",
// "key_pair_id" and "keyPairId" all become "keypairid", and "flashvars[ks]"
// becomes "ks".
func normalName(name string) string {
	if inner, ok := strings.CutSuffix(name, "]"); ok {
		if inner = inner[strings.LastIndexByte(inner, '[')+1:]; inner != "" {
			name = inner
		}
	}
	return strings.ToLower(nameFolder.Replace(name))
}

// isOpaque reports whether value may be a random key: at least 16 characters
// without spaces, some of them digits.
func isOpaque(value string) bool {
	return opaqueRE.MatchString(value) && strings.ContainsAny(value, "0123456789")
}

// isRandom reports whether value is opaque and does not read like the title in
// a page address ("summer-mix-2024-vol-3"): it is a hexadecimal number or mixes
// lower and upper case.
func isRandom(value string) bool {
	return isOpaque(value) &&
		(hexRE.MatchString(value) || (strings.ToLower(value) != value && strings.ToUpper(value) != value))
}

// maxPercentRounds is how often a value may be percent-encoded before
// decodePercent gives up.
const maxPercentRounds = 5

// decodePercent undoes the percent-encoding of s, also when it was applied
// several times. Invalid escapes stay as they are.
func decodePercent(s string) string {
	for range maxPercentRounds {
		if !strings.Contains(s, "%") {
			break
		}
		next := decodePercentOnce(s)
		if len(next) == len(s) {
			break
		}
		s = next
	}
	return s
}

func decodePercentOnce(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if b, err := hex.DecodeString(s[i+1 : i+3]); err == nil {
				out = append(out, b...)
				i += 2
				continue
			}
		}
		out = append(out, s[i])
	}
	return string(out)
}
