package links

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Kind classifies what a link points to.
type Kind string

// The kinds of link Parse recognises.
const (
	// KindVideo is a single video, short or live stream.
	KindVideo Kind = "video"
	// KindPlaylist is a playlist.
	KindPlaylist Kind = "playlist"
	// KindChannel is a channel or one section of it.
	KindChannel Kind = "channel"
	// KindClip is a clip cut from a video.
	KindClip Kind = "clip"
	// KindPost is a channel post (formerly a community post).
	KindPost Kind = "post"
	// KindOther is a link Parse does not interpret: another site, or a
	// YouTube page that yt-dlp resolves itself. Canonical holds the cleaned
	// link.
	KindOther Kind = "other"
)

// Target is the canonical form of a link.
type Target struct {
	// Kind says what the link points to.
	Kind Kind
	// VideoID is the 11-character YouTube video ID.
	VideoID string
	// PlaylistID is the playlist ID; a video link may carry one too.
	PlaylistID string
	// ChannelID is the permanent "UC…" channel ID when the link names it.
	ChannelID string
	// Handle is the channel handle without the leading "@".
	Handle string
	// ClipID is the clip ID.
	ClipID string
	// PostID is the post ID.
	PostID string
	// Section is the channel section the link names, if any.
	Section Section
	// StartSeconds is the start time from a t= or start= parameter.
	StartSeconds int
	// Canonical is the canonical URL to pass to yt-dlp.
	Canonical string
}

// youtubeBase is the origin of every canonical YouTube URL.
const youtubeBase = "https://www.youtube.com"

// Parse normalises any link a user may paste into a Target. Besides full
// URLs it accepts links without a scheme, a bare "@handle" and a bare
// 11-character video ID. Links to other sites come back as KindOther. Empty
// input, malformed YouTube links and non-http(s) schemes such as
// "javascript:" fail with domain.ErrUnsupportedURL.
func Parse(raw string) (Target, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fail("empty link")
	}
	if hasControl(s) {
		return fail("link contains control characters")
	}
	if isVideoID(s) {
		return videoTarget(s), nil
	}
	if strings.HasPrefix(s, "@") {
		s = youtubeBase + "/" + s
	}
	u, err := toURL(s)
	if err != nil {
		return Target{}, err
	}
	switch u.Host {
	case "youtube.com", "youtube-nocookie.com":
		return parseYouTube(u, true)
	case "youtu.be":
		return parseShortLink(u)
	}
	if twitch, ok := Twitch(s); ok {
		return Target{Kind: KindOther, Canonical: twitch.Canonical}, nil
	}
	// url.Parse keeps a raw query as typed; escape spaces so the canonical
	// link is a single, stable token.
	u.RawQuery = dropShareIDs(u.Hostname(), strings.ReplaceAll(u.RawQuery, " ", "%20"))
	return Target{Kind: KindOther, Canonical: u.String()}, nil
}

// dropShareIDs removes the parameters that some sites add when a link is
// copied. They name the account or device that shared the link, not the video;
// on sites that yt-dlp only knows generically they would become part of the
// item's name. Every other byte of query is kept.
func dropShareIDs(host, query string) string {
	host = "." + strings.ToLower(host)
	kept := make([]string, 0, strings.Count(query, "&")+1)
	for _, parameter := range strings.Split(query, "&") {
		name, _, _ := strings.Cut(parameter, "=")
		switch strings.ToLower(name) {
		case "fbclid", "igsh", "igshid":
			continue
		case "si": // elsewhere it may mean something else
			if strings.HasSuffix(host, ".soundcloud.com") {
				continue
			}
		}
		kept = append(kept, parameter)
	}
	return strings.Join(kept, "&")
}

// WithoutPersonalParts returns link without the parts that name the person who
// opened or shared it and never the video: a user name with its password, and
// the share IDs that Parse removes. Every other link stays as it is.
func WithoutPersonalParts(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return link
	}
	query := dropShareIDs(u.Hostname(), u.RawQuery)
	if u.User == nil && query == u.RawQuery {
		return link
	}
	u.User, u.RawQuery = nil, query
	return u.String()
}

// fail returns an ErrUnsupportedURL with a reason. The link itself is left
// out of the message because it may carry private query parameters.
func fail(reason string) (Target, error) {
	return Target{}, errUnsupported(reason)
}

// errUnsupported wraps domain.ErrUnsupportedURL with a reason.
func errUnsupported(reason string) error {
	return fmt.Errorf("%w: %s", domain.ErrUnsupportedURL, reason)
}

// toURL parses s, adding "https://" when it has no scheme, and normalises the
// scheme and host. Only http and https links without credentials pass.
func toURL(s string) (*url.URL, error) {
	switch {
	case strings.HasPrefix(s, "//"):
		s = "https:" + s
	case !hasScheme(s):
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, errUnsupported("malformed link")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errUnsupported("only http and https links are supported")
	}
	if u.User != nil {
		return nil, errUnsupported("links with credentials are not supported")
	}
	host := normalizeHost(u.Hostname())
	if host == "" {
		return nil, errUnsupported("link has no host")
	}
	u.Host = strings.ToLower(u.Host)
	if isYouTubeHost(host) {
		u.Host = host // canonical YouTube links carry no port
	}
	return u, nil
}

// hasScheme reports whether s starts with "scheme:". A prefix that contains a
// dot ("youtube.com:443/…") is a host with a port unless "//" follows it.
func hasScheme(s string) bool {
	i := strings.IndexByte(s, ':')
	if i <= 0 {
		return false
	}
	scheme := s[:i]
	for j, r := range scheme {
		letter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		other := (r >= '0' && r <= '9') || r == '+' || r == '-' || r == '.'
		if !letter && (j == 0 || !other) {
			return false
		}
	}
	return !strings.Contains(scheme, ".") || strings.HasPrefix(s[i+1:], "//")
}

// normalizeHost lowercases host, drops a trailing dot and folds the www., m.
// and music. variants of YouTube hosts onto the bare domain.
func normalizeHost(host string) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, prefix := range []string{"www.", "m.", "music."} {
		if bare := strings.TrimPrefix(host, prefix); isYouTubeHost(bare) {
			return bare
		}
	}
	return host
}

// isYouTubeHost reports whether host is a bare YouTube domain.
func isYouTubeHost(host string) bool {
	switch host {
	case "youtube.com", "youtube-nocookie.com", "youtu.be":
		return true
	}
	return false
}

// hasControl reports whether s contains ASCII control characters, which
// browsers strip silently and which can hide a different scheme.
func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}
