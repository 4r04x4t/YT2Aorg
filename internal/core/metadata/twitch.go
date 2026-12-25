package metadata

import (
	"encoding/json"
	"fmt"
	"html"
	"slices"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// maxChapters is how many chapters a description lists.
const maxChapters = 200

// completeTwitch fills in v, the document of a Twitch video, what yt-dlp leaves
// empty and tubeup therefore, too: the channel, a description and the games. It
// takes out what depends on the moment of the request. Everything else stays as
// tubeup would send it. Of a clip that is everything but its address.
func completeTwitch(v map[string]any, info domain.Info) {
	if !twitch.FromHere(info.Extractor) {
		return
	}
	page, _ := v["webpage_url"].(string)
	if target, ok := links.Twitch(page); ok {
		v["webpage_url"] = target.Canonical
	}
	if info.Extractor == twitch.ExtractorClip {
		return
	}
	login, _ := v["uploader_id"].(string)
	channel, known := links.Twitch(links.TwitchSectionURL(login, links.TwitchBroadcasts))
	known = known && channel.Kind == links.TwitchChannel
	if known && twitch.IsStream(info) {
		v["webpage_url"] = links.TwitchStreamURL(channel.Login, info.ID)
	}
	if _, ok := v["uploader_url"]; known && !ok {
		v["uploader_url"] = channel.Canonical
	}
	v["title"] = plainTwitchTitle(v, info)
	chapters := twitchChapters(v["chapters"])
	if !truthy(v["categories"]) {
		var games []any
		for _, chapter := range chapters {
			if !slices.Contains(games, any(chapter.game)) {
				games = append(games, chapter.game)
			}
		}
		v["categories"] = games
	}
	if !truthy(v["description"]) {
		v["description"] = twitchDescription(v, info, chapters)
	}
}

// plainTwitchTitle reads the document and not info, whose title may be plain
// already.
func plainTwitchTitle(v map[string]any, info domain.Info) string {
	document := domain.Info{Extractor: info.Extractor, Title: optStr(v, "title"), IsLive: v["is_live"] == true}
	if about, ok := v["description"].(string); ok {
		document.Description = &about
	}
	return twitch.PlainTitle(document)
}

type twitchChapter struct {
	game  string
	start time.Duration
}

// twitchChapters returns the parts of a broadcast, which are named after the games.
func twitchChapters(raw any) []twitchChapter {
	list, _ := raw.([]any)
	var chapters []twitchChapter
	for _, item := range list {
		chapter, _ := item.(map[string]any)
		game, _ := chapter["title"].(string)
		if game = strings.TrimSpace(game); game != "" {
			chapters = append(chapters, twitchChapter{game: game, start: secondsOf(chapter["start_time"])})
		}
	}
	return chapters
}

func secondsOf(raw any) time.Duration {
	seconds := 0.0
	switch number := raw.(type) {
	case float64:
		seconds = number
	case json.Number:
		seconds, _ = number.Float64()
	}
	return time.Duration(seconds * float64(time.Second))
}

// twitchDescription says in HTML what the page of the video shows.
func twitchDescription(v map[string]any, info domain.Info, chapters []twitchChapter) string {
	broadcast := twitch.BroadcastOfInfo(info)
	kind, channel := "Video", "a Twitch channel"
	switch {
	case twitch.IsStream(info):
		kind = "Stream"
	case broadcast.StreamID != "":
		kind = "Past broadcast"
	}
	if name, _ := v["uploader"].(string); name != "" {
		channel = "the Twitch channel " + html.EscapeString(name)
	}
	lines := []string{kind + " of " + channel}
	if !broadcast.StartedAt.IsZero() {
		lines = append(lines, "Began: "+broadcast.StartedAt.Format("2006-01-02 15:04")+" UTC")
	}
	if info.IsLive || info.LiveStatus == "is_live" {
		// archive.org takes the description only with the first file of a recording.
		// What it says about length and chapters now would be wrong later.
		return strings.Join(append(lines, "Recorded while it was live"), "\n")
	}
	if length := secondsOf(v["duration"]); length > 0 {
		lines = append(lines, "Length: "+clock(length))
	}
	switch {
	case len(chapters) > 1:
		lines = append(lines, "")
		for _, chapter := range chapters[:min(len(chapters), maxChapters)] {
			lines = append(lines, clock(chapter.start)+" "+html.EscapeString(chapter.game))
		}
	case len(chapters) == 1:
		lines = append(lines, "Game: "+html.EscapeString(chapters[0].game))
	}
	return strings.Join(lines, "\n")
}

// clock writes a position in a video as h:mm:ss.
func clock(at time.Duration) string {
	seconds := int64(at / time.Second)
	return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}
