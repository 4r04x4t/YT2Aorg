package ytdlp

import (
	"regexp"

	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// This file holds what is special about yt-dlp's answers for Twitch.

// These patterns match normalized (lowercase) lines that still name their source.
var (
	// twitchPreviewWarning is about the pictures of the seek bar, which a running
	// broadcast does not have yet. yt-dlp says "metadata", but it is not the
	// metadata of the video: without that, yt-dlp fails.
	twitchPreviewWarning = regexp.MustCompile(`^\s*warning:\s*\[twitch:vod\] \S+: unable to download json metadata`)
	// twitchGone matches the messages for a video or a channel that is not there.
	// yt-dlp reports the last one while it reads a list, without its source.
	twitchGone = regexp.MustCompile(
		`^\s*error:\s*(?:\[twitch:[a-z:]+\] \S+: (?:video \d+|[a-z0-9_]+) does not exist|(?:\[twitch:[a-z:]+\] (?:\S+: )?)?channel "[^"]*" not found)\s*$`)
)

// twitchEntry completes an entry of a Twitch listing, which names the extractor
// by its class. The preview picture tells which stream a past broadcast belongs
// to, or that it still runs. Entries of other sites stay as they are.
func twitchEntry(entry ports.Entry, listed *flatEntry) ports.Entry {
	extractor, ok := twitch.ExtractorOf(listed.IEKey)
	if !ok {
		return entry
	}
	entry.Extractor = extractor
	switch extractor {
	case twitch.ExtractorVideo:
		entry.Running = twitch.StillRunning(listed.Thumbnail)
		if broadcast, ok := twitch.BroadcastOf(listed.Thumbnail); ok {
			entry.StreamID, entry.StartedAt = broadcast.StreamID, broadcast.StartedAt
		}
	case twitch.ExtractorClip:
		// The list gives the number of a clip. Links and items use its name.
		if target, ok := links.Twitch(entry.URL); ok && target.Kind == links.TwitchClip {
			entry.ID, entry.URL = target.ID, target.Canonical
		}
	}
	return entry
}
