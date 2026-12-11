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
}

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

// rules are checked in order; the first match wins. The bot check comes
// first because YouTube's rate-limit text starts with "Video unavailable",
// and members-only comes before unavailable for the same reason.
func rules() []rule {
	return []rule{
		{domain.ErrBotCheck, botFragments()},
		{domain.ErrAgeRestricted, []string{
			"sign in to confirm your age", "age-restricted", "inappropriate for some users",
		}},
		{domain.ErrMembersOnly, []string{
			"members-only", "join this channel", "available to this channel's members",
			"subscriber_only", "premium", "requires payment",
		}},
		{domain.ErrAccessTimeout, []string{
			"the read operation timed out", "<urlopen error timed out>",
			"connection timed out", "read timed out", "connecttimeout", "readtimeout",
		}},
		{domain.ErrUnavailable, []string{
			"video unavailable", "video is unavailable", "this video is private", "account associated with this video has been terminated", "private video", "has been removed", "available in your country",
			"not available from your location", "this live event will begin", "premieres in",
			"no longer available", "this video is not available",
		}},
		{domain.ErrUnsupportedURL, []string{"unsupported url", "is not a valid url"}},
	}
}

func botFragments() []string {
	return []string{
		"confirm you're not a bot", "http error 429", "http error 403",
		"rate-limited", "try again later",
	}
}

// Classify maps yt-dlp's stderr to a domain sentinel error, or nil when the
// failure is not one of the known kinds. ERROR lines decide; other lines
// (retry notices, warnings) only count as evidence of a bot check, so that a
// warning such as "premium-only playlists exist" never misclassifies. When
// there is no ERROR line (a crash), every line except warnings decides.
// URLs are removed first, so that ".../premium/..." in an "Unsupported URL"
// message is not read as a members-only error.
func Classify(stderr string) error {
	normalized := urlPattern.ReplaceAllString(normalize(stderr), "")
	var errLines, crashLines, otherLines []string
	for _, line := range strings.Split(normalized, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "error:"):
			errLines = append(errLines, line)
		case strings.HasPrefix(trimmed, "warning:"):
			otherLines = append(otherLines, line)
		default:
			crashLines = append(crashLines, line)
			otherLines = append(otherLines, line)
		}
	}
	if len(errLines) == 0 {
		errLines = crashLines
	}
	errText := strings.Join(errLines, "\n")
	for _, r := range rules() {
		if containsAny(errText, r.fragments) {
			return r.kind
		}
	}
	if containsAny(strings.Join(otherLines, "\n"), botFragments()) {
		return domain.ErrBotCheck
	}
	return nil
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

// urlPattern matches URLs in normalized (lowercase) text.
var urlPattern = regexp.MustCompile(`[a-z][a-z0-9+.-]*://\S+`)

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

// redactor removes proxy details, cookie paths and cookie values from text.
type redactor struct {
	secrets []string
}

func newRedactor(opts domain.FetchOptions) redactor {
	var r redactor
	for _, secret := range []string{opts.Proxy, opts.CookiesFile} {
		if secret != "" {
			r.secrets = append(r.secrets, secret)
		}
	}
	r.addProxySecrets(opts.Proxy)
	for _, line := range strings.Split(string(opts.CookieData), "\n") {
		fields := strings.Split(strings.TrimSuffix(line, "\r"), "\t")
		if len(fields) == 7 {
			for _, secret := range []string{line, fields[5], fields[6], fields[5] + "=" + fields[6]} {
				if secret != "" {
					r.secrets = append(r.secrets, secret)
				}
			}
		}
	}
	return r
}

func (r *redactor) addProxySecrets(proxy string) {
	u, err := url.Parse(proxy)
	if proxy != "" && err == nil {
		for _, secret := range []string{u.Host, u.Hostname()} {
			if secret != "" {
				r.secrets = append(r.secrets, secret)
			}
		}
	}
	if proxy != "" && err == nil && u.User != nil {
		// Longest first, so the whole user:password pair is replaced before its parts.
		userinfo, _, _ := strings.Cut(strings.TrimPrefix(proxy, u.Scheme+"://"), "@")
		_, escaped, _ := strings.Cut(userinfo, ":")
		pass, _ := u.User.Password()
		for _, s := range []string{userinfo, escaped, pass, u.User.Username()} {
			if s != "" {
				r.secrets = append(r.secrets, s)
			}
		}
	}
}

func (r redactor) redact(s string) string {
	for _, secret := range r.secrets {
		s = strings.ReplaceAll(s, secret, "****")
	}
	return cookieHeader.ReplaceAllString(s, "${1}****")
}
