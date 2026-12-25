package ytdlp

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	twitchPicture = "https://static-cdn.jtvnw.net/cf_vods/d3stzm2eumvgb4/" +
		"402d8c972894f35bd268_example_streamer_318000000001_1797970151//thumb/thumb0-320x180.jpg"
	twitchWaiting = "https://vod-secure.twitch.tv/_404/404_processing_320x180.png"
)

// The entries have the form of the real answers of 2026-12-23.
func TestTwitchEntries(t *testing.T) {
	archives := "https://www.twitch.tv/example_streamer/videos?filter=archives&sort=time"
	clips := "https://www.twitch.tv/example_streamer/clips?filter=clips&range=all"
	collections := "https://www.twitch.tv/example_streamer/videos?filter=collections"
	r, f := newFake(t, fakeConfig{ByURL: map[string]fakeResponse{
		archives: {Stdout: `{"_type":"playlist","extractor":"twitch:videos","entries":[
			{"_type":"url_transparent","ie_key":"TwitchVod","id":"v2966000003","url":"https://www.twitch.tv/videos/2966000003","title":"now","thumbnail":"` + twitchWaiting + `"},
			{"_type":"url_transparent","ie_key":"TwitchVod","id":"v2966115958","url":"https://www.twitch.tv/videos/2966115958","title":"then","thumbnail":"` + twitchPicture + `"},
			{"_type":"url_transparent","ie_key":"TwitchVod","id":"v2955915087","url":"https://www.twitch.tv/videos/2955915087","title":"no picture","thumbnail":null}]}`},
		// A list of clips gives the number of a clip, its page gives the name, too.
		clips: {Stdout: `{"_type":"playlist","entries":[
			{"_type":"url_transparent","ie_key":"TwitchClips","id":"3207364882","url":"https://clips.twitch.tv/BraveKudu-TiZ_-ix?x=1","title":"A clip","thumbnail":"https://x.invalid/t.jpg"}]}`},
		collections: {Stdout: `{"_type":"playlist","entries":[
			{"_type":"url_transparent","ie_key":"TwitchCollection","id":"o9zZer3IQBhTJw","url":"https://www.twitch.tv/collections/o9zZer3IQBhTJw","title":"Coll"}]}`},
		"https://www.twitch.tv/collections/o9zZer3IQBhTJw": {Stdout: `{"_type":"playlist","entries":[
			{"_type":"url_transparent","ie_key":"TwitchVod","id":"v2966115958","url":"https://www.twitch.tv/videos/2966115958","title":"then"}]}`},
	}}, Options{})
	started := time.Unix(1797970151, 0).UTC()
	then := ports.Entry{
		ID: "v2966115958", Extractor: "twitch:vod", URL: "https://www.twitch.tv/videos/2966115958", Title: "then",
		StreamID: "318000000001", StartedAt: started,
	}
	inCollection := then
	inCollection.StreamID, inCollection.StartedAt = "", time.Time{}
	for link, want := range map[string][]ports.Entry{
		archives: {
			{ID: "v2966000003", Extractor: "twitch:vod", URL: "https://www.twitch.tv/videos/2966000003", Title: "now", Running: true},
			then,
			{ID: "v2955915087", Extractor: "twitch:vod", URL: "https://www.twitch.tv/videos/2955915087", Title: "no picture"},
		},
		clips:       {{ID: "BraveKudu-TiZ_-ix", Extractor: "twitch:clips", URL: "https://clips.twitch.tv/BraveKudu-TiZ_-ix", Title: "A clip"}},
		collections: {inCollection},
	} {
		got, err := r.Entries(t.Context(), link, domain.FetchOptions{})
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v\nwant %+v", link, got, err, want)
		}
	}

	before := len(f.calls())
	if _, err := r.EntriesUpTo(t.Context(), archives, domain.FetchOptions{}, 5); err != nil {
		t.Fatal(err)
	}
	args := f.calls()[before]
	if at := slices.Index(args, "-I"); at < 0 || args[at+1] != "1:5" || !slices.Contains(args, "--flat-playlist") {
		t.Errorf("args %q", args)
	}
	if slices.Contains(f.calls()[0], "-I") {
		t.Errorf("a complete listing was limited: %q", f.calls()[0])
	}
}

// Messages of yt-dlp 2026.12.12, with invented numbers.
func TestClassifyTwitch(t *testing.T) {
	const preview = "WARNING: [twitch:vod] 2966646927: Unable to download JSON metadata: HTTP Error 403: Forbidden (caused by <HTTPError 403: Forbidden>)\n"
	for name, tc := range map[string]struct {
		stderr string
		want   error
	}{
		"for subscribers": {"ERROR: [twitch:vod] 2960000002: You must be logged into an account that has access to this subscriber-only content." +
			loginHint, domain.ErrMembersOnly},
		"not subscribed":              {"ERROR: [twitch:vod] 2960000002: Your account does not have access to this subscriber-only content", domain.ErrMembersOnly},
		"deleted":                     {"ERROR: [twitch:vod] 2960000002: Video 2960000002 does not exist", domain.ErrUnavailable},
		"deleted, after the preview":  {preview + "ERROR: [twitch:vod] 2960000002: Video 2960000002 does not exist", domain.ErrUnavailable},
		"no such channel":             {"ERROR: [twitch:stream] example_streamer: example_streamer does not exist", domain.ErrUnavailable},
		"no such channel, listed":     {"ERROR: Channel \"example_streamer\" not found", domain.ErrUnavailable},
		"the same with its source":    {"ERROR: [twitch:videos] example_streamer: Channel \"example_streamer\" not found", domain.ErrUnavailable},
		"offline":                     {"ERROR: [twitch:stream] example_streamer: The channel is not currently live", domain.ErrNotLive},
		"clip deleted":                {"ERROR: [twitch:clips] BraveKudu: This clip is no longer available", domain.ErrUnavailable},
		"disk full after the preview": {preview + "ERROR: unable to write data: [Errno 28] No space left on device", nil},
		"blocked for real":            {preview + "ERROR: [twitch:vod] 2966646927: Failed to download m3u8 information: HTTP Error 403: Forbidden", domain.ErrBotCheck},
		"blocked for real, elsewhere": {
			"WARNING: [twitch:videos] example_streamer: Unable to download JSON metadata: HTTP Error 429: Too Many Requests\nERROR: [twitch:videos] x: broken",
			domain.ErrBotCheck,
		},
		// These say something about a part, not about the video.
		"part of a message":  {"ERROR: [twitch:vod] 2960000002: The key 'user' does not exist in the answer", nil},
		"another site":       {"ERROR: [youtube:tab] pl: The playlist does not exist", nil},
		"a file, not a site": {"ERROR: ffmpeg does not exist", nil},
	} {
		if got := Classify(tc.stderr); !errors.Is(got, tc.want) || tc.want == nil && got != nil {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
