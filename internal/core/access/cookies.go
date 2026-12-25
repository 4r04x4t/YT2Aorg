package access

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// maxCookieFile is the largest cookies.txt that is read.
	maxCookieFile = 1 << 20
	// maxCookies bounds what is stored for one site; browsers keep fewer.
	maxCookies = 1000

	cookieHeader   = "# Netscape HTTP Cookie File"
	httpOnlyPrefix = "#HttpOnly_"
	utf8Mark       = "\ufeff"
)

// CookieError says why a cookies file cannot be used. It never contains
// anything from the file.
type CookieError struct {
	// Code is "empty", "json", "not_cookies", "other_site", "no_login",
	// "expired" or "too_large". The messages are access.cookies.<code>.
	Code string
	// Line is the number of the first line that is no cookie, for not_cookies.
	Line int
}

// Error implements error.
func (e *CookieError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("cookies file cannot be used: %s in line %d", e.Code, e.Line)
	}
	return "cookies file cannot be used: " + e.Code
}

// Cookies is what is kept of a cookies file.
type Cookies struct {
	// File holds the cookies of the site, in the format yt-dlp reads.
	File []byte
	// ExpiresAt is when the login ends at the latest; zero when the file does
	// not tell.
	ExpiresAt time.Time
	// Foreign counts the cookies of other websites, which are not kept.
	Foreign int
}

// cookie is one line of a cookies file.
type cookie struct {
	domain, path, name, value    string
	subdomains, secure, httpOnly bool
	expires                      int64
}

// key identifies a cookie as a browser does.
func (c cookie) key() [3]string {
	return [3]string{strings.TrimPrefix(c.domain, "."), c.path, c.name}
}

func (c cookie) expired(now time.Time) bool { return c.expires > 0 && c.expires <= now.Unix() }

// belongsTo reports whether a browser may send the cookie to the site.
func (c cookie) belongsTo(site string) bool {
	host := strings.ToLower(strings.TrimPrefix(c.domain, "."))
	return domain.SiteCovers(site, host) || strings.Contains(host, ".") && domain.SiteCovers(host, site)
}

func (c cookie) line() string {
	flag := func(on bool) string { return strings.ToUpper(strconv.FormatBool(on)) }
	prefix := ""
	if c.httpOnly {
		prefix = httpOnlyPrefix
	}
	return prefix + strings.Join([]string{
		c.domain, flag(c.subdomains), c.path, flag(c.secure), strconv.FormatInt(c.expires, 10), c.name, c.value,
	}, "\t") + "\n"
}

// parseCookie reads one line. ok is false for a line that is no cookie.
func parseCookie(text string) (c cookie, ok bool) {
	text, c.httpOnly = strings.CutPrefix(text, httpOnlyPrefix)
	fields := strings.Split(text, "\t")
	if len(fields) != 7 {
		return cookie{}, false
	}
	c.domain, c.path, c.name, c.value = fields[0], fields[2], fields[5], fields[6]
	subdomains, err := parseFlag(fields[1])
	secure, secureErr := parseFlag(fields[3])
	expires, expiresErr := parseExpiry(fields[4])
	if err != nil || secureErr != nil || expiresErr != nil ||
		c.domain == "" || strings.ContainsAny(c.domain, " #") || !strings.HasPrefix(c.path, "/") ||
		strings.ContainsFunc(text, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f }) {
		return cookie{}, false
	}
	c.subdomains, c.secure, c.expires = subdomains, secure, expires
	return c, true
}

func parseFlag(raw string) (bool, error) {
	switch strings.ToUpper(raw) {
	case "TRUE":
		return true, nil
	case "FALSE":
		return false, nil
	}
	return false, strconv.ErrSyntax
}

// parseExpiry accepts what yt-dlp accepts: nothing, or a time with decimals.
func parseExpiry(raw string) (int64, error) {
	raw, _, _ = strings.Cut(raw, ".")
	if raw == "" {
		return 0, nil
	}
	expires, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || expires < 0 {
		return 0, strconv.ErrSyntax
	}
	return expires, nil
}

// parseCookies returns the cookies in a file and the number of the first line
// that is none, or 0.
func parseCookies(data []byte) (cookies []cookie, bad int) {
	number := 0
	for text := range strings.Lines(strings.TrimPrefix(string(data), utf8Mark)) {
		number++
		text = strings.TrimRight(text, "\r\n")
		if strings.TrimSpace(text) == "" || strings.HasPrefix(text, "#") && !strings.HasPrefix(text, httpOnlyPrefix) {
			continue
		}
		c, ok := parseCookie(text)
		switch {
		case ok:
			cookies = append(cookies, c)
		case bad == 0:
			bad = number
		}
	}
	return cookies, bad
}

// ReadCookies takes the cookies of one site out of an exported cookies file. An
// export usually holds the logins of every website the browser knows; those of
// other sites are dropped here and stored nowhere. It fails with a *CookieError
// when the file is no login for the site.
func ReadCookies(data []byte, site string, now time.Time) (Cookies, error) {
	if len(data) > maxCookieFile {
		return Cookies{}, &CookieError{Code: "too_large"}
	}
	all, bad := parseCookies(data)
	if len(all) == 0 {
		switch {
		case bad == 0:
			return Cookies{}, &CookieError{Code: "empty"}
		case json.Valid(bytes.TrimPrefix(data, []byte(utf8Mark))):
			return Cookies{}, &CookieError{Code: "json"}
		default:
			return Cookies{}, &CookieError{Code: "not_cookies", Line: bad}
		}
	}
	own := slices.DeleteFunc(slices.Clone(all), func(c cookie) bool { return !c.belongsTo(site) })
	if len(own) == 0 {
		return Cookies{}, &CookieError{Code: "other_site"}
	}
	valid := slices.DeleteFunc(slices.Clone(own), func(c cookie) bool { return c.expired(now) })
	switch {
	case len(valid) > maxCookies:
		return Cookies{}, &CookieError{Code: "too_large"}
	case loggedIn(site, valid):
	case loggedIn(site, own):
		return Cookies{}, &CookieError{Code: "expired"}
	default:
		return Cookies{}, &CookieError{Code: "no_login"}
	}
	return Cookies{File: writeCookies(valid), ExpiresAt: loginEnds(site, valid), Foreign: len(all) - len(own)}, nil
}

// onlySite returns a cookies file without the cookies of other websites. foreign
// reports that there were some.
func onlySite(site string, file []byte) (own []byte, foreign bool) {
	all, _ := parseCookies(file)
	kept := slices.DeleteFunc(slices.Clone(all), func(c cookie) bool { return !c.belongsTo(site) })
	if len(kept) == len(all) {
		return file, false
	}
	return writeCookies(kept), true
}

// LooksLikeCookies reports whether a file seems to hold cookies, so that a login
// that was sent by mistake is not treated as a list of links.
func LooksLikeCookies(data []byte) bool {
	data = bytes.TrimPrefix(data[:min(len(data), maxCookieFile)], []byte(utf8Mark))
	if bytes.HasPrefix(data, []byte(cookieHeader)) {
		return true
	}
	type exported []struct {
		Domain string `json:"domain"`
		Name   string `json:"name"`
	}
	var list exported
	var wrapped struct {
		Cookies exported `json:"cookies"`
	}
	if json.Unmarshal(data, &wrapped) == nil {
		list = wrapped.Cookies
	} else {
		_ = json.Unmarshal(data, &list) // most files are no JSON
	}
	return len(list) > 0 && list[0].Domain != "" && list[0].Name != "" || cookieLine.Match(data) || cookieText.Match(data)
}

// cookieText is a login as browsers send it: a header, or the well-known names of
// login cookies with their values.
var cookieText = regexp.MustCompile(`(?im)^\s*(?:set-)?cookie:\s*\S|` +
	`(?:^|[\s;"'])(?:__Secure-[\w-]+|LOGIN_INFO|S?SID|HSID|S?APISID|sessionid|auth-token)=[^\s;]`)

// cookieLine is a line of a cookies file, also after a program has turned its
// tabs into spaces.
var cookieLine = regexp.MustCompile(`(?m)^\S*\.\S+\s+(?:TRUE|FALSE)\s+/\S*\s+(?:TRUE|FALSE)\s+\d+(?:\.\d+)?\s+\S+\s`)

func writeCookies(cookies []cookie) []byte {
	var out strings.Builder
	out.WriteString(cookieHeader + "\n\n")
	for _, c := range cookies {
		out.WriteString(c.line())
	}
	return []byte(out.String())
}

// youtubeLogin and youtubeKeys are what yt-dlp looks for to tell whether an
// account is logged in to YouTube: the first one, and one of the others.
const youtubeLogin = "LOGIN_INFO"

func youtubeKeys() []string {
	return []string{"SAPISID", "__Secure-3PAPISID", "__Secure-1PAPISID"}
}

// loggedIn reports whether the cookies hold a login. For most sites nobody can
// tell which cookie that is, so any cookie counts there.
func loggedIn(site string, cookies []cookie) bool {
	if site != "youtube.com" {
		return len(cookies) > 0
	}
	has := func(names ...string) bool {
		return slices.ContainsFunc(cookies, func(c cookie) bool { return slices.Contains(names, c.name) && c.value != "" })
	}
	return has(youtubeLogin) && has(youtubeKeys()...)
}

// loginEnds returns when the login ends at the latest. Short-lived cookies are
// renewed by the site all the time and say nothing about it.
func loginEnds(site string, cookies []cookie) time.Time {
	last := func(names ...string) (expires int64) {
		for _, c := range cookies {
			if len(names) == 0 || slices.Contains(names, c.name) {
				expires = max(expires, c.expires)
			}
		}
		return expires
	}
	ends := last()
	if site == "youtube.com" {
		ends = last(youtubeLogin)
		if keys := last(youtubeKeys()...); keys > 0 && (ends == 0 || keys < ends) {
			ends = keys
		}
	}
	if ends == 0 {
		return time.Time{}
	}
	return time.Unix(ends, 0).UTC()
}

// renewal is the result of a yt-dlp call that may have changed its cookies.
type renewal struct {
	// file holds the cookies to store when changed is set, else the stored ones.
	file    []byte
	changed bool
	// loggedOut means that the site has ended the login. The stored cookies stay,
	// because they are of no use to anybody and a mistake would lose them.
	loggedOut bool
}

// renewCookies adds what a call has changed to the stored cookies. Several calls
// may use one session at the same time, so only the differences between lent,
// the file the call got, and returned, the file it left, are applied. A cookie
// that is missing in returned stays: the call may have been stopped while it
// wrote the file.
func renewCookies(site string, stored, lent, returned []byte, now time.Time) renewal {
	kept := renewal{file: stored}
	whole := bytes.HasSuffix(returned, []byte("\n"))
	if len(returned) > maxCookieFile {
		return kept
	}
	if !whole {
		returned = returned[:bytes.LastIndexByte(returned, '\n')+1]
	}
	before, _ := parseCookies(lent)
	after, _ := parseCookies(returned)
	after = slices.DeleteFunc(after, func(c cookie) bool { return !c.belongsTo(site) })
	if len(after) == 0 {
		return kept
	}
	if whole && loggedIn(site, before) && !loggedIn(site, after) {
		kept.loggedOut = true
		return kept
	}
	current, _ := parseCookies(stored)
	merged, changed := mergeCookies(current, before, after, now)
	if !changed || len(merged) > maxCookies {
		return kept
	}
	return renewal{file: writeCookies(merged), changed: true}
}

// mergeCookies puts what a program changed, which is the difference between
// before and after, into the current cookies.
func mergeCookies(current, before, after []cookie, now time.Time) (merged []cookie, changed bool) {
	known := make(map[[3]string]cookie, len(before))
	for _, c := range before {
		known[c.key()] = c
	}
	for _, c := range after {
		old, had := known[c.key()]
		if c.expired(now) || had && old.value == c.value && old.expires == c.expires {
			continue
		}
		index := slices.IndexFunc(current, func(o cookie) bool { return o.key() == c.key() })
		if index < 0 {
			current = append(current, c)
		} else {
			c.httpOnly = current[index].httpOnly
			current[index] = c
		}
		changed = true
	}
	return current, changed
}
