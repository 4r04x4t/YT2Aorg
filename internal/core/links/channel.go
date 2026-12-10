package links

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxHandleRunes bounds handles and legacy channel names.
const maxHandleRunes = 100

// parsePlaylist parses /playlist?list=<id>.
func parsePlaylist(u *url.URL, segs []string) (Target, error) {
	id := u.Query().Get("list")
	if len(segs) != 1 || !isListID(id) {
		return fail("link has no valid playlist ID")
	}
	return Target{Kind: KindPlaylist, PlaylistID: id, Canonical: youtubeBase + "/playlist?list=" + id}, nil
}

// parseHandle parses /@handle[/section].
func parseHandle(u *url.URL, segs []string) (Target, error) {
	handle := strings.TrimPrefix(segs[0], "@")
	if !isHandle(handle) {
		return fail("link has no valid channel handle")
	}
	t := Target{Kind: KindChannel, Handle: handle}
	return channelSection(u, t, youtubeBase+"/@"+url.PathEscape(handle), segs[1:])
}

// parseChannelID parses /channel/UC…[/section] and music.youtube.com's
// /browse/UC….
func parseChannelID(u *url.URL, segs []string) (Target, error) {
	if len(segs) < 2 || !isChannelID(segs[1]) {
		return fail("link has no valid channel ID")
	}
	t := Target{Kind: KindChannel, ChannelID: segs[1]}
	return channelSection(u, t, youtubeBase+"/channel/"+segs[1], segs[2:])
}

// parseLegacyChannel parses /c/<name>[/section] and /user/<name>[/section].
// The name is not a handle, so the canonical URL keeps the legacy form. A name
// of dots only is refused: "." and ".." would be dot segments in that URL.
func parseLegacyChannel(u *url.URL, segs []string) (Target, error) {
	if len(segs) < 2 || !isHandle(segs[1]) || strings.Trim(segs[1], ".") == "" {
		return fail("link has no valid channel name")
	}
	base := youtubeBase + "/" + strings.ToLower(segs[0]) + "/" + url.PathEscape(segs[1])
	return channelSection(u, Target{Kind: KindChannel}, base, segs[2:])
}

// channelSection completes a channel Target from the path after the channel
// reference: nothing or "featured" (the whole channel), a section name, "live"
// (the current live stream, left to yt-dlp) or a legacy community post link.
func channelSection(u *url.URL, t Target, base string, rest []string) (Target, error) {
	t.Canonical = base
	if len(rest) == 0 {
		return t, nil
	}
	if len(rest) > 1 {
		return fail("unrecognised channel link")
	}
	name := strings.ToLower(rest[0])
	switch name {
	case "featured":
		return t, nil
	case "live":
		t.Kind, t.Canonical = KindOther, base+"/live"
		return t, nil
	case "community":
		if lb := u.Query().Get("lb"); lb != "" {
			return postTarget(lb, t)
		}
	}
	s, ok := ParseSection(name)
	if !ok {
		return fail("unsupported channel section")
	}
	t.Section, t.Canonical = s, base+"/"+string(s)
	return t, nil
}

// parseClip parses /clip/<id>.
func parseClip(_ *url.URL, segs []string) (Target, error) {
	if len(segs) != 2 || !isOpaqueID(segs[1]) {
		return fail("link has no valid clip ID")
	}
	return Target{Kind: KindClip, ClipID: segs[1], Canonical: youtubeBase + "/clip/" + segs[1]}, nil
}

// parsePost parses /post/<id>.
func parsePost(_ *url.URL, segs []string) (Target, error) {
	if len(segs) != 2 {
		return fail("link has no valid post ID")
	}
	return postTarget(segs[1], Target{})
}

// postTarget builds a post Target, keeping the channel the link named.
func postTarget(id string, channel Target) (Target, error) {
	if !isOpaqueID(id) {
		return fail("link has no valid post ID")
	}
	return Target{
		Kind:      KindPost,
		PostID:    id,
		ChannelID: channel.ChannelID,
		Handle:    channel.Handle,
		Canonical: youtubeBase + "/post/" + id,
	}, nil
}

// isHandle reports whether s is a plausible channel handle or legacy channel
// name: letters and digits in any script plus "_", "-" and ".".
func isHandle(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > maxHandleRunes {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' && r != '.' {
			return false
		}
	}
	return true
}
