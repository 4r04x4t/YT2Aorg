package ytdlp

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// maxMessage caps the length of the yt-dlp message kept in an Error.
const maxMessage = 2000

// Error is a failed yt-dlp run. Kind is one of the domain sentinel errors
// when the failure could be classified, otherwise nil; errors.Is works
// through Unwrap. Message is yt-dlp's own error text with proxy credentials
// and cookie values removed.
type Error struct {
	Kind     error
	Message  string
	ExitCode int

	pieces pieceLoss
}

// pieceLoss tells whether parts of a file that yt-dlp had located, which it
// then could not fetch, are the only reason why it failed.
type pieceLoss int

const (
	otherFailure  pieceLoss = iota
	piecesGone              // missing, or refused with a status that a retry with fresh URLs may cure
	piecesLimited           // refused because of too many requests (429)
)

// Error implements the error interface.
func (e *Error) Error() string {
	if e.Kind != nil {
		return fmt.Sprintf("yt-dlp: %v: %s", e.Kind, e.Message)
	}
	return fmt.Sprintf("yt-dlp exited with status %d: %s", e.ExitCode, e.Message)
}

// Unwrap returns the classification sentinel, or nil.
func (e *Error) Unwrap() error { return e.Kind }

// rule maps message fragments (lowercase, straight apostrophes) to a sentinel.
type rule struct {
	kind      error
	fragments []string
}

// rules are checked in order; the first match wins. They come after the bot
// check, because YouTube's rate-limit text starts with "Video unavailable", and
// after refusal, because a members-only text can do so, too.
func rules() []rule {
	return []rule{
		{domain.ErrUnavailable, []string{
			"video unavailable", "video is unavailable", "account associated with this video has been terminated", "has been removed", "available in your country",
			"not available from your location", "this live event will begin", "premieres in",
			"no longer available", "this video is not available",
			"this live stream recording is not available", "this live event has ended",
		}},
		{domain.ErrNotLive, []string{"is not currently live"}},
		{domain.ErrUnsupportedURL, []string{"unsupported url", "is not a valid url"}},
		{domain.ErrSiteUnreachable, []string{
			"timed out", "connection refused", "connection reset", "network is unreachable", "no route to host",
			"failed to resolve", "name or service not known", "temporary failure in name resolution",
			"getaddrinfo failed", "nodename nor servname provided", "no address associated with hostname",
		}},
	}
}

// botFragments leave out the apostrophe of "you're not a bot": it is a curly
// one, which is lost or garbled when the text went through an old code page.
func botFragments() []string {
	return append([]string{"http error 429", "http error 403"}, pageRefusals()...)
}

// pageRefusals are the texts with which YouTube's page itself asks for a bot check.
func pageRefusals() []string {
	return []string{
		"re not a bot", "rate-limited", "exceeded the rate-limit", "try again later", "captcha challenge", "ip is likely being blocked",
	}
}

// Classify maps yt-dlp's stderr to a domain sentinel error, or nil when the
// failure is not one of the known kinds. ERROR lines decide; other lines
// (retry notices, warnings) only count as evidence of a bot check, so that a
// warning such as "premium-only playlists exist" never misclassifies. When
// there is no ERROR line (a crash), every line except warnings decides.
// URLs and the "[extractor] id:" prefix are removed first, so that a page or
// channel called "premium" is not read as a members-only error. A blocked
// thumbnail or subtitle says nothing about the video, so those warnings do not
// count.
func Classify(stderr string) error {
	normalized := urlPattern.ReplaceAllString(normalize(stderr), "")
	var errLines, crashLines, otherLines []string
	site := ""
	for _, line := range strings.Split(normalized, "\n") {
		if site == "" {
			site = siteName(line)
		}
		if twitchPreviewWarning.MatchString(line) {
			continue
		}
		if twitchGone.MatchString(line) {
			return domain.ErrUnavailable
		}
		line = sourcePrefix.ReplaceAllString(line, "$1 ")
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "error:"):
			errLines = append(errLines, line)
		case strings.HasPrefix(trimmed, "warning:"):
			if !aboutSideFile(trimmed) {
				otherLines = append(otherLines, line)
			}
		default:
			crashLines = append(crashLines, line)
			otherLines = append(otherLines, line)
		}
	}
	if len(errLines) == 0 {
		errLines = crashLines
	}
	errText := strings.Join(errLines, "\n")
	if missingTab.MatchString(errText) {
		return domain.ErrSectionMissing
	}
	if kind := blocked(errText); kind != nil {
		return kind
	}
	if kind := refusal(site, errText); kind != nil {
		return kind
	}
	for _, r := range rules() {
		if containsAny(errText, r.fragments) {
			return r.kind
		}
	}
	return blocked(strings.Join(otherLines, "\n"))
}

// blocked tells a site that asks for a bot check from one that only wants fewer
// requests, and returns nil for any other text.
func blocked(text string) error {
	switch {
	case containsAny(text, []string{"re not a bot", "captcha challenge", "ip is likely being blocked"}):
		return domain.ErrBotCheck
	case containsAny(text, botFragments()):
		return domain.ErrRateLimited
	}
	return nil
}

// aboutSideFile reports whether a normalized warning concerns a file that is
// not the video itself.
func aboutSideFile(line string) bool {
	return strings.Contains(line, "thumbnail") || strings.Contains(line, "subtitle")
}

// piecesLost reads from yt-dlp's stderr whether lost parts of a file are the
// only errors.
func piecesLost(stderr string) pieceLoss {
	loss := otherFailure
	for _, line := range strings.Split(normalize(stderr), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "error:") {
			continue
		}
		if !pieceError.MatchString(line) {
			return otherFailure
		}
		if loss == otherFailure {
			loss = piecesGone
		}
		if strings.Contains(line, "http error 429") {
			loss = piecesLimited
		}
	}
	return loss
}

func normalize(s string) string {
	s = stripANSI(s)
	s = strings.NewReplacer("’", "'", "‘", "'", "\r", "").Replace(s)
	return strings.ToLower(s)
}

func containsAny(s string, fragments []string) bool {
	for _, f := range fragments {
		if strings.Contains(s, f) {
			return true
		}
	}
	return false
}

// These patterns match normalized (lowercase) text.
var (
	urlPattern = regexp.MustCompile(`[a-z][a-z0-9+.-]*://\S+`)
	// sourcePrefix is the "[extractor] id: " in front of a message. IDs have
	// no spaces, except the page names the generic extractor uses.
	sourcePrefix = regexp.MustCompile(`^\s*(error:|warning:)\s*\[(?:generic\] [^:]*: |[^\]]*\] (?:\S+: )?)`)
	missingTab   = regexp.MustCompile(`this channel does not have an? \S+ tab`)
	pieceError   = regexp.MustCompile(`^error:\s*(?:\[download\] got error: |fragment \d+ not found|write to closed file)`)
)

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

func stripANSI(s string) string { return ansiPattern.ReplaceAllString(s, "") }

// message extracts the human-readable failure text from stderr: the ERROR
// lines when there are any, otherwise the last three non-empty lines. Secrets
// are redacted before the text is cut to maxMessage, so that a secret
// straddling the cut cannot leave a prefix behind.
func message(stderr string, red redactor) string {
	var errLines, all []string
	for _, line := range strings.Split(stripANSI(stderr), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		all = append(all, line)
		if rest, ok := strings.CutPrefix(line, "ERROR:"); ok {
			errLines = append(errLines, strings.TrimSpace(rest))
		}
	}
	lines := errLines
	if len(lines) == 0 {
		lines = all[max(0, len(all)-3):]
	}
	msg := red.redact(strings.Join(lines, "\n"))
	if len(msg) > maxMessage {
		msg = msg[:maxMessage] + "…"
	}
	return msg
}

var cookieHeader = regexp.MustCompile(`(?i)((?:set-)?cookie:\s*)[^\r\n]*`)

// routeLogin is the login of a loopback proxy in front of a route. It ends with the run, but
// nobody has to see it before.
var routeLogin = regexp.MustCompile(`(http://)[0-9a-f]{32}:[0-9a-f]{32}@`)

// redactor removes proxy credentials and cookie values from text.
type redactor struct {
	secrets []string
}

func newRedactor(opts domain.FetchOptions) redactor {
	var r redactor
	u, err := url.Parse(opts.Proxy)
	if opts.Proxy == "" || err != nil || u.User == nil {
		return r
	}
	// Longest first, so the whole user:password pair is replaced before its parts.
	userinfo, _, _ := strings.Cut(strings.TrimPrefix(opts.Proxy, u.Scheme+"://"), "@")
	_, escaped, _ := strings.Cut(userinfo, ":")
	pass, _ := u.User.Password()
	for _, s := range []string{userinfo, escaped, pass, u.User.Username()} {
		if s != "" {
			r.secrets = append(r.secrets, s)
		}
	}
	return r
}

func (r redactor) redact(s string) string {
	for _, secret := range r.secrets {
		s = strings.ReplaceAll(s, secret, "****")
	}
	s = routeLogin.ReplaceAllString(s, "${1}****@")
	return cookieHeader.ReplaceAllString(s, "${1}****")
}
