package links

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// TwitchKind says what a Twitch link points to.
type TwitchKind string

// The kinds of Twitch links.
const (
	// TwitchVideo is a past broadcast, a highlight or an upload. The link does not
	// tell which of them.
	TwitchVideo      TwitchKind = "video"
	TwitchClip       TwitchKind = "clip"
	TwitchCollection TwitchKind = "collection"
	// TwitchChannel is a channel or one section of it.
	TwitchChannel TwitchKind = "channel"
	// TwitchStream is one broadcast that is recorded while it runs.
	TwitchStream TwitchKind = "stream"
)

// TwitchSection is one kind of videos of a Twitch channel.
type TwitchSection string

// The sections of a Twitch channel that can be selected. Their values are what
// users type.
const (
	// TwitchBroadcasts are the past broadcasts and the stream that is running now.
	TwitchBroadcasts TwitchSection = "broadcasts"
	TwitchHighlights TwitchSection = "highlights"
	TwitchUploads    TwitchSection = "uploads"
	TwitchClips      TwitchSection = "clips"
	// TwitchLive is only the stream that is running now.
	TwitchLive TwitchSection = "live"
)

// twitchBase is the origin of every canonical Twitch address but those of clips.
const twitchBase = "https://www.twitch.tv/"

// TwitchTarget is the canonical form of a Twitch link.
type TwitchTarget struct {
	Kind TwitchKind
	// ID is the number of a video or a stream, the name of a clip, or the ID of a
	// collection.
	ID string
	// Login is the channel in lower case, when the link names it.
	Login string
	// Section is the section that the link names. It is "" for the channel itself
	// and for lists that cannot be selected, such as all videos together.
	Section TwitchSection
	// Canonical is the address for yt-dlp, jobs and items. The same video always
	// has the same one.
	Canonical string
}

var (
	twitchLogin  = regexp.MustCompile(`^[a-z0-9_]{1,25}$`)
	twitchNumber = regexp.MustCompile(`^[0-9]{1,20}$`)
	twitchWord   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
)

// twitchPages are first path segments that are no channel.
var twitchPages = []string{
	"directory", "downloads", "drops", "friends", "inventory", "jobs", "login", "moderator", "p", "popout",
	"prime", "search", "settings", "signup", "store", "subscriptions", "team", "turbo", "wallet",
}

// Twitch reads a link to Twitch. ok is false for every other link, and for pages
// of Twitch that show no video.
func Twitch(raw string) (target TwitchTarget, ok bool) {
	u, err := toURL(strings.TrimSpace(raw))
	if err != nil {
		return TwitchTarget{}, false
	}
	segs, query := pathSegments(u.Path), u.Query()
	switch strings.TrimSuffix(strings.ToLower(u.Hostname()), ".") {
	case "twitch.tv", "www.twitch.tv", "m.twitch.tv", "go.twitch.tv":
		return twitchPage(segs, query)
	case "clips.twitch.tv":
		if len(segs) > 0 && segs[0] == "embed" {
			return twitchClip(query.Get("clip"))
		}
		if len(segs) > 0 {
			return twitchClip(segs[len(segs)-1])
		}
	case "player.twitch.tv":
		if id := query.Get("video"); id != "" {
			return twitchVideo(strings.TrimPrefix(id, "v"))
		}
		return twitchChannel(query.Get("channel"), "", nil)
	}
	return TwitchTarget{}, false
}

func twitchPage(segs []string, query url.Values) (TwitchTarget, bool) {
	if len(segs) == 0 || slices.Contains(twitchPages, strings.ToLower(segs[0])) {
		return TwitchTarget{}, false
	}
	switch segs[0] {
	case "videos", "collections", "clip":
		return twitchItem(segs)
	}
	page := ""
	if len(segs) > 1 {
		page = strings.ToLower(segs[1])
	}
	switch {
	case page == "clip" && len(segs) == 3:
		return twitchClip(segs[2])
	case (page == "v" || page == "video") && len(segs) == 3:
		return twitchVideo(segs[2])
	case page == "schedule" && query.Get("vodID") != "":
		return twitchVideo(query.Get("vodID"))
	}
	return twitchChannel(segs[0], page, query)
}

// twitchItem reads a path that names no channel: /videos/<number>,
// /collections/<id> or /clip/<name>.
func twitchItem(segs []string) (TwitchTarget, bool) {
	if len(segs) != 2 {
		return TwitchTarget{}, false
	}
	switch id := segs[1]; segs[0] {
	case "videos":
		return twitchVideo(id)
	case "clip":
		return twitchClip(id)
	default:
		return TwitchTarget{Kind: TwitchCollection, ID: id, Canonical: twitchBase + "collections/" + id}, twitchWord.MatchString(id)
	}
}

func twitchVideo(id string) (TwitchTarget, bool) {
	return TwitchTarget{Kind: TwitchVideo, ID: id, Canonical: twitchBase + "videos/" + id}, twitchNumber.MatchString(id)
}

func twitchClip(slug string) (TwitchTarget, bool) {
	return TwitchTarget{Kind: TwitchClip, ID: slug, Canonical: "https://clips.twitch.tv/" + slug}, twitchWord.MatchString(slug)
}

// twitchChannel reads the page of a channel. Pages without videos, such as
// "about", stand for the channel itself.
func twitchChannel(login, page string, query url.Values) (TwitchTarget, bool) {
	login = strings.ToLower(login)
	target := TwitchTarget{Kind: TwitchChannel, Login: login, Canonical: twitchBase + login}
	if !twitchLogin.MatchString(login) {
		return TwitchTarget{}, false
	}
	if id := query.Get("stream"); page == "" && id != "" {
		target.Kind, target.ID, target.Canonical = TwitchStream, id, TwitchStreamURL(login, id)
		return target, twitchNumber.MatchString(id)
	}
	filter := ""
	switch page {
	case "live":
		target.Section = TwitchLive
	case "clips":
		target.Section = TwitchClips
	case "videos", "profile":
		filter = query.Get("filter")
		switch filter {
		case "archives":
			target.Section = TwitchBroadcasts
			target.Canonical = twitchList(login, filter)
			return target, true
		case "highlights", "uploads", "clips":
			target.Section = TwitchSection(filter)
		case "collections", "past_premieres":
			target.Canonical = twitchList(login, filter)
		default:
			target.Canonical = twitchList(login, "all")
		}
	}
	if target.Section != "" {
		target.Canonical = TwitchSectionURL(login, target.Section)
	}
	return target, true
}

func twitchList(login, filter string) string {
	return twitchBase + login + "/videos?filter=" + filter + "&sort=time"
}

// TwitchStreamURL is the address of one broadcast of a channel. Browsers show the
// channel. The number keeps one broadcast apart from the next one.
func TwitchStreamURL(login, streamID string) string {
	return twitchBase + login + "?stream=" + streamID
}

// TwitchSectionURL is the address that lists a section of a channel. The one of
// TwitchBroadcasts is the channel itself: its past broadcasts and what runs now.
func TwitchSectionURL(login string, section TwitchSection) string {
	switch section {
	case TwitchHighlights, TwitchUploads:
		return twitchList(login, string(section))
	case TwitchClips:
		return twitchBase + login + "/clips?filter=clips&range=all"
	case TwitchLive:
		return twitchBase + login + "/live"
	}
	return twitchBase + login
}

// TwitchSections returns the sections that a watched channel can have, in the
// order in which they are shown. The first one is the default.
func TwitchSections() []TwitchSection {
	return []TwitchSection{TwitchBroadcasts, TwitchHighlights, TwitchUploads, TwitchClips}
}

// ParseTwitchSection reads a section as users write it.
func ParseTwitchSection(name string) (TwitchSection, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	switch name {
	case "archives", "past-broadcasts", "past_broadcasts", "vods", "streams":
		return TwitchBroadcasts, true
	}
	section := TwitchSection(name)
	return section, section == TwitchLive || slices.Contains(TwitchSections(), section)
}
