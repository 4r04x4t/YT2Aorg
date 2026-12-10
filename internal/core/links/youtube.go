package links

import (
	"net/url"
	"strings"
)

// route parses a YouTube URL whose first path segment selected it. segs holds
// the non-empty path segments, including the first.
type route func(u *url.URL, segs []string) (Target, error)

// parseYouTube parses a link on youtube.com or youtube-nocookie.com.
// followAttribution allows one level of attribution_link redirection.
func parseYouTube(u *url.URL, followAttribution bool) (Target, error) {
	segs := pathSegments(u.Path)
	if len(segs) == 0 {
		return fail("YouTube link names no video, playlist or channel")
	}
	r := routeFor(segs[0], followAttribution)
	if r == nil {
		return fail("unrecognised YouTube link")
	}
	return r(u, segs)
}

// routeFor selects the parser for the first path segment.
func routeFor(first string, followAttribution bool) route {
	if strings.HasPrefix(first, "@") {
		return parseHandle
	}
	switch strings.ToLower(first) {
	case "watch":
		return parseWatch
	case "shorts", "live", "embed", "v", "e":
		return parsePathVideo
	case "playlist":
		return parsePlaylist
	case "channel", "browse":
		return parseChannelID
	case "c", "user":
		return parseLegacyChannel
	case "clip":
		return parseClip
	case "post":
		return parsePost
	case "attribution_link":
		if followAttribution {
			return parseAttribution
		}
	}
	return nil
}

// parseShortLink parses youtu.be/<id>.
func parseShortLink(u *url.URL) (Target, error) {
	segs := pathSegments(u.Path)
	if len(segs) != 1 || !isVideoID(segs[0]) {
		return fail("youtu.be link has no valid video ID")
	}
	return videoFromURL(u, segs[0]), nil
}

// parseWatch parses /watch?v=<id>.
func parseWatch(u *url.URL, segs []string) (Target, error) {
	q := u.Query()
	id := q.Get("v")
	if len(segs) == 1 && id == "" && q.Has("list") {
		return parsePlaylist(u, segs)
	}
	if len(segs) != 1 || !isVideoID(id) {
		return fail("watch link has no valid video ID")
	}
	return videoFromURL(u, id), nil
}

// parsePathVideo parses /shorts/<id>, /live/<id>, /embed/<id>, /v/<id> and
// /e/<id>.
func parsePathVideo(u *url.URL, segs []string) (Target, error) {
	if len(segs) == 2 && strings.EqualFold(segs[0], "embed") && segs[1] == "videoseries" {
		return parsePlaylist(u, segs[:1])
	}
	if len(segs) != 2 {
		return fail("link has no valid video ID")
	}
	id, legacy, hasLegacy := strings.Cut(segs[1], "&")
	if hasLegacy && !isEmbedRoute(segs[0]) {
		return fail("link has no valid video ID")
	}
	if !isVideoID(id) {
		return fail("link has no valid video ID")
	}
	if hasLegacy {
		u = withLegacyParams(u, legacy)
	}
	return videoFromURL(u, id), nil
}

// isEmbedRoute reports whether first names an embed route (/embed, /v, /e),
// whose old Flash form puts parameters in the path after an '&'.
func isEmbedRoute(first string) bool {
	switch strings.ToLower(first) {
	case "embed", "v", "e":
		return true
	}
	return false
}

// withLegacyParams returns a copy of u whose query also holds the parameters
// an old embed link put in its path ("/v/<id>&hl=en&start=30"). The real
// query wins over them.
func withLegacyParams(u *url.URL, legacy string) *url.URL {
	q, _ := url.ParseQuery(legacy)
	for k, vs := range u.Query() {
		q[k] = vs
	}
	c := *u
	c.RawQuery = q.Encode()
	return &c
}

// parseAttribution follows /attribution_link?u=<relative YouTube URL> once.
func parseAttribution(u *url.URL, _ []string) (Target, error) {
	ref, err := url.Parse(u.Query().Get("u"))
	if err != nil || ref.Scheme != "" || ref.Host != "" || ref.Path == "" {
		return fail("attribution link has no relative YouTube target")
	}
	base := &url.URL{Scheme: "https", Host: "youtube.com", Path: "/"}
	return parseYouTube(base.ResolveReference(ref), false)
}

// videoTarget is the Target of a video ID.
func videoTarget(id string) Target {
	return Target{Kind: KindVideo, VideoID: id, Canonical: youtubeBase + "/watch?v=" + id}
}

// videoFromURL builds a video Target and keeps the playlist ID and start time
// the link carries.
func videoFromURL(u *url.URL, id string) Target {
	t := videoTarget(id)
	q := u.Query()
	if list := q.Get("list"); isListID(list) {
		t.PlaylistID = list
	}
	t.StartSeconds = startSeconds(q, u.Fragment)
	return t
}

// startSeconds reads the start time from t=, start= or a #t= fragment.
func startSeconds(q url.Values, fragment string) int {
	for _, key := range []string{"t", "start"} {
		if v := q.Get(key); v != "" {
			return parseTimestamp(v)
		}
	}
	frag, _ := url.ParseQuery(fragment)
	return parseTimestamp(frag.Get("t"))
}

// pathSegments splits a decoded path into its non-empty segments.
func pathSegments(path string) []string {
	return strings.FieldsFunc(path, func(r rune) bool { return r == '/' })
}

// isVideoID reports whether s is exactly 11 characters of [A-Za-z0-9_-].
func isVideoID(s string) bool {
	return len(s) == 11 && isIDChars(s)
}

// isListID reports whether s looks like a playlist ID (PL…, UU…, OLAK5uy_…,
// RD… mixes and the like).
func isListID(s string) bool {
	return len(s) >= 2 && len(s) <= 128 && isIDChars(s)
}

// isOpaqueID reports whether s looks like a clip or post ID.
func isOpaqueID(s string) bool {
	return isListID(s)
}

// isChannelID reports whether s is "UC" followed by 22 ID characters.
func isChannelID(s string) bool {
	return len(s) == 24 && strings.HasPrefix(s, "UC") && isIDChars(s)
}

// isIDChars reports whether s consists only of [A-Za-z0-9_-].
func isIDChars(s string) bool {
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
		if !ok {
			return false
		}
	}
	return true
}
