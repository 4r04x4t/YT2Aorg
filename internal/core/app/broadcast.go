package app

import (
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// BroadcastStart returns when the stream began that the video is a copy of, for
// a site that deletes such videos after some time. A job of such a video gets
// this time as its NotBefore: the queue then takes the oldest one first, before
// the videos that nobody deletes. It is zero for every other video, also for a
// highlight, which stays.
func BroadcastStart(info domain.Info) time.Time {
	if !twitch.IsVideo(info) || info.StreamID == "" {
		return time.Time{}
	}
	return twitch.BroadcastOfInfo(info).StartedAt
}

// ChannelVanishes reports a watched channel of which nobody keeps the videos: its site
// deletes them after a while, and so does the collection.
func ChannelVanishes(channel domain.Channel) bool {
	return slices.Contains(channel.Options.Sections, string(links.TwitchBroadcasts)) &&
		NobodyKeeps(channel.Collection, channel.URL)
}

// TestCollection is the collection of archive.org for trying things out. Its items
// are deleted after about 30 days.
const TestCollection = "test_collection"

// NobodyKeeps reports that a link leads to something that Twitch deletes after
// some time and that the collection does not keep either. Then the archived copy
// would be gone, too, and nobody could make another one.
func NobodyKeeps(collection string, addresses ...string) bool {
	return collection == TestCollection && slices.ContainsFunc(addresses, func(address string) bool {
		target, ok := links.Twitch(address)
		switch {
		case !ok:
			return false
		case target.Kind == links.TwitchChannel:
			return !slices.Contains([]links.TwitchSection{links.TwitchHighlights, links.TwitchUploads, links.TwitchClips}, target.Section)
		default:
			return target.Kind == links.TwitchVideo || target.Kind == links.TwitchStream
		}
	})
}
