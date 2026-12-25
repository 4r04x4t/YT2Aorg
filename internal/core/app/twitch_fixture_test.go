package app

import (
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	watchedLogin    = "examplestreamer"
	watchedTwitch   = "https://www.twitch.tv/" + watchedLogin
	watchedArchives = watchedTwitch + "/videos?filter=archives&sort=time"
)

func broadcastURL(number int) string { return fmt.Sprintf("https://www.twitch.tv/videos/%d", number) }

func directURL(stream string) string { return watchedTwitch + "?stream=" + stream }

// pastBroadcast is what the resolver tells about a finished past broadcast. As on
// the real site, nothing says whether it is public.
func pastBroadcast(number int, stream string, started time.Time) domain.Info {
	return domain.Info{
		ID: fmt.Sprintf("v%d", number), DisplayID: fmt.Sprintf("v%d", number),
		Extractor: "twitch:vod", ExtractorKey: "TwitchVod",
		Title: fmt.Sprintf("Broadcast %d", number), WebpageURL: broadcastURL(number),
		LiveStatus: "was_live", WasLive: true, StreamID: stream, Filesize: 1_000,
		Raw: fmt.Appendf(nil, `{"uploader_id":%q,"timestamp":%d}`, watchedLogin, started.Unix()),
	}
}

// runningBroadcast is a past broadcast that Twitch is still writing.
func runningBroadcast(number int, stream string, started time.Time) domain.Info {
	info := pastBroadcast(number, stream, started)
	info.LiveStatus, info.IsLive, info.KeptBySite = "is_live", true, true
	info.ReleaseTimestamp = started.Unix()
	return info
}

// listedBroadcast is a finished past broadcast in the list of a channel.
func listedBroadcast(number int, stream string, started time.Time) ports.Entry {
	return ports.Entry{
		ID: fmt.Sprintf("v%d", number), Extractor: "twitch:vod", URL: broadcastURL(number),
		Title: fmt.Sprintf("Broadcast %d", number), StartedAt: started, StreamID: stream, Expires: true,
	}
}

// listedRunning is the past broadcast of the stream that runs now. The list
// does not tell when it began.
func listedRunning(number int) ports.Entry {
	return ports.Entry{
		ID: fmt.Sprintf("v%d", number), Extractor: "twitch:vod", URL: broadcastURL(number),
		Title: fmt.Sprintf("Broadcast %d", number), Running: true, Expires: true,
	}
}

// listedStream is a running stream of which Twitch keeps no public video.
func listedStream(stream string) ports.Entry {
	return ports.Entry{
		ID: stream, Extractor: "twitch:stream", URL: directURL(stream), Title: "Stream " + stream,
		Kind: domain.JobLive, Running: true, StreamID: stream,
	}
}
