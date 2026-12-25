package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const twitchVideoURL = "https://www.twitch.tv/videos/2960555530"

func twitchVideo() domain.Info {
	return domain.Info{
		ID: "v2960555530", Extractor: "twitch:vod", WebpageURL: twitchVideoURL, Title: "Invented title", LiveStatus: "was_live",
		StreamID: "316000000001", FilesizeApprox: 100,
	}
}

// yt-dlp writes a video that arrives in fragments a second time, to repair it.
// That needs the room twice, whether the size is known or not.
func TestNeedForRewrittenVideos(t *testing.T) {
	const size = 20_000_000_000
	for name, tc := range map[string]struct {
		protocol string
		streams  int
		mode     domain.StreamMode
		copies   uint64
	}{
		"HLS":                       {"m3u8_native", 1, domain.StreamsMux, 2},
		"HLS, separate files":       {"m3u8_native", 1, domain.StreamsSeparate, 2},
		"HTTP":                      {"https", 1, domain.StreamsMux, 1},
		"not told":                  {"", 1, domain.StreamsMux, 1},
		"HTTP, two streams":         {"https+https", 2, domain.StreamsMux, 2},
		"HTTP, two separate files":  {"https+https", 2, domain.StreamsSeparate, 1},
		"mixed, two separate files": {"https+m3u8_native", 2, domain.StreamsSeparate, 2},
		"storyboards only":          {"mhtml", 1, domain.StreamsMux, 2},
	} {
		info := domain.Info{FilesizeApprox: size, Raw: fmt.Appendf(nil, `{"protocol":%q}`, tc.protocol)}
		if tc.streams > 1 {
			info.RequestedFormats = make([]domain.Format, tc.streams)
			for i := range info.RequestedFormats {
				info.RequestedFormats[i].Filesize = size / int64(tc.streams)
			}
		}
		got, err := (&Archiver{}).needFor(info, tc.mode)
		if err != nil || got.disk != tc.copies*size || got.data != 2*size || !got.known {
			t.Errorf("%s: %+v %v, want %d copies", name, got, err, tc.copies)
		}
	}
}

func TestRunningTwitchBroadcastWaitsForItsEnd(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*domain.Info)
		kept   bool
	}{
		"kept by the site":           {func(i *domain.Info) { i.LiveStatus, i.KeptBySite = "is_live", true }, true},
		"just over":                  {func(i *domain.Info) { i.LiveStatus = "post_live" }, true},
		"to be recorded":             {func(i *domain.Info) { i.LiveStatus = "is_live" }, false},
		"another site, not finished": {func(i *domain.Info) { i.LiveStatus, i.Extractor = "post_live", "youtube" }, false},
	} {
		info := twitchVideo()
		tc.change(&info)
		err := checkStream(info)
		if !errors.Is(err, ErrLiveNotFinished) || errors.Is(err, ErrLiveKept) != tc.kept || !strings.Contains(err.Error(), info.LiveStatus) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := checkStream(twitchVideo()); err != nil {
		t.Errorf("finished: %v", err)
	}
}

// The archive is asked about the stream before Twitch is asked about anything.
func TestFirstLookKnowsTheStream(t *testing.T) {
	const channel = "https://www.twitch.tv/examplestreamer/videos"
	e := newEnv()
	info := twitchVideo()
	e.resolver.entries[channel] = []ports.Entry{{
		ID: info.ID, Extractor: info.Extractor, URL: twitchVideoURL, StreamID: info.StreamID, StartedAt: time.Unix(1798021352, 0), Expires: true,
	}}
	a := e.archiver(t)
	store := &streamAskedArchive{fakeArchive: e.archive}
	a.Store = store
	if _, err := a.Archive(t.Context(), channel, Options{DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if len(store.asked) == 0 || store.asked[0].StreamID != info.StreamID || store.asked[0].ID != info.ID {
		t.Errorf("asked for %+v", store.asked)
	}
}

// The link of a broadcast does not tell its stream. When its page does, the archive is
// asked for a recording of that stream before anything is downloaded.
func TestLinkedBroadcastOfARecordedStreamIsSkipped(t *testing.T) {
	e := newEnv()
	e.resolver.infos[twitchVideoURL] = twitchVideo()
	a := e.archiver(t)
	store := &streamAskedArchive{fakeArchive: e.archive, recorded: "316000000001"}
	a.Store = store
	report, err := a.Archive(t.Context(), twitchVideoURL, Options{})
	if err != nil || len(report.Results) != 1 {
		t.Fatalf("report %+v, %v", report, err)
	}
	if got := report.Results[0]; got.Status != StatusSkipped || got.Identifier != "twitch-stream-316000000001" || len(e.downloader.downloaded) > 0 {
		t.Errorf("result %s %s, %v after %v", got.Status, got.Identifier, got.Err, e.downloader.downloaded)
	}
	if len(store.asked) != 2 || store.asked[0].StreamID != "" || store.asked[1].StreamID != "316000000001" {
		t.Errorf("asked for %+v", store.asked)
	}
}

type streamAskedArchive struct {
	*fakeArchive
	asked []domain.Info
	// recorded is a stream that was recorded.
	recorded string
}

func (a *streamAskedArchive) Find(ctx context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	a.asked = append(a.asked, info)
	if a.recorded != "" && info.StreamID == a.recorded {
		return domain.ExistingItem{Identifier: "twitch-stream-" + a.recorded, HasMedia: true}, true, nil
	}
	return a.fakeArchive.Find(ctx, info)
}
