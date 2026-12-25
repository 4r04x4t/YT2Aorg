package metadata

import (
	"encoding/json"
	"maps"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// twitchDocs have the form of yt-dlp's real answers of 2026-12-23, with invented
// values. changes replaces fields; nil removes one.
func twitchDoc(t *testing.T, kind string, changes map[string]any) domain.Info {
	t.Helper()
	const folder = "https://d3stzm2eumvgb4.cloudfront.net/402d8c972894f35bd268_example_streamer_316000000001_1798021352/chunked/index-dvr.m3u8"
	doc := map[string]any{
		"uploader": "Example_Streamer", "uploader_id": "example_streamer", "description": nil, "upload_date": "20261223", "_type": "video",
	}
	switch kind {
	case "video":
		maps.Copy(doc, map[string]any{
			"id": "v2960555530", "display_id": "v2960555530", "extractor": "twitch:vod", "extractor_key": "TwitchVod",
			"title": "Invented <title>", "webpage_url": "https://www.twitch.tv/videos/2960555530?t=1h2m", "live_status": "was_live",
			"is_live": false, "timestamp": 1798021359, "duration": 5436, "formats": []any{map[string]any{"url": folder}},
			"chapters": []any{
				map[string]any{"title": "Just Chatting", "start_time": 0, "end_time": 3000},
				map[string]any{"title": "Rock & <Roll>", "start_time": 3000, "end_time": 5000},
				map[string]any{"title": "Just Chatting", "start_time": 5000, "end_time": 5436},
			},
		})
	case "stream":
		maps.Copy(doc, map[string]any{
			"id": "316000000001", "display_id": "example_streamer", "extractor": "twitch:stream", "extractor_key": "TwitchStream",
			"title": "Example_Streamer (live) 2026-12-23 15:39", "description": "What the stream is called",
			"webpage_url": "https://www.twitch.tv/example_streamer", "live_status": "is_live", "is_live": true, "timestamp": 1798021352,
		})
	case "clip":
		maps.Copy(doc, map[string]any{
			"id": "3207364882", "display_id": "BraveKudu-TiZ_-ix", "extractor": "twitch:clips", "extractor_key": "TwitchClips",
			"title": "A clip", "webpage_url": "https://clips.twitch.tv/BraveKudu-TiZ_-ix", "creator": "Example_Streamer",
			"uploader": "Cutter", "uploader_id": "8", "channel": "Example_Streamer", "categories": []any{"Art"}, "duration": 30,
			"timestamp": 1798021359, "live_status": "not_live",
		})
	}
	for key, value := range changes {
		if doc[key] = value; value == nil {
			delete(doc, key)
		}
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	info, err := domain.ParseInfo(raw)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestTwitchIdentifiers(t *testing.T) {
	for want, info := range map[string]domain.Info{
		"twitch-vod-v2960555530":         twitchDoc(t, "video", nil),
		"twitch-stream-316000000001":     twitchDoc(t, "stream", nil),
		"twitch-clips-BraveKudu-TiZ_-ix": twitchDoc(t, "clip", nil),
		// What is known from a link alone, before Twitch is asked.
		"twitch-vod-v2960555531":     {ID: "v2960555531", Extractor: "twitch:vod"},
		"twitch-stream-316000000002": {ID: "316000000002", Extractor: "twitch:stream"},
		"twitch-clips-BraveKudu":     {ID: "BraveKudu", Extractor: "twitch:clips"},
	} {
		if got := Identifier(info); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}

func TestTwitchMetadata(t *testing.T) {
	today := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		info domain.Info
		want map[string]string
	}{
		"past broadcast": {twitchDoc(t, "video", nil), map[string]string{
			"title": "Invented <title>", "originalurl": "https://www.twitch.tv/videos/2960555530",
			"channel": "https://www.twitch.tv/example_streamer", "creator": "Example_Streamer", "date": "2026-12-23",
			"subject": "TwitchVod;video;Just Chatting;Rock & <Roll>;",
			"description": "Past broadcast of the Twitch channel Example_Streamer<br>Began: 2026-12-23 10:22 UTC<br>Length: 1:30:36<br><br>" +
				"0:00:00 Just Chatting<br>0:50:00 Rock &amp; &lt;Roll&gt;<br>1:23:20 Just Chatting",
		}},
		"one game": {twitchDoc(t, "video", map[string]any{
			"formats": []any{}, "uploader": "<b>", "chapters": []any{map[string]any{"title": "Art", "start_time": 0, "end_time": 5436}},
		}), map[string]string{
			// It may be a highlight: yt-dlp does not tell.
			"description": "Video of the Twitch channel &lt;b&gt;<br>Began: 2026-12-23 10:22 UTC<br>Length: 1:30:36<br>Game: Art",
			"subject":     "TwitchVod;video;Art;",
		}},
		"nothing known": {twitchDoc(t, "video", map[string]any{
			"formats": "x", "uploader": nil, "uploader_id": nil, "chapters": []any{"x", map[string]any{"title": 5}}, "duration": nil, "timestamp": nil,
		}), map[string]string{
			"description": "Video of a Twitch channel", "subject": "TwitchVod;video;", "channel": "", "creator": "tubeup.py",
		}},
		"running, recorded": {twitchDoc(t, "video", map[string]any{"is_live": true, "live_status": "is_live", "title": "Day 5 2026-12-23 15:39"}),
			map[string]string{"title": "Day 5", "subject": "TwitchVod;video;Just Chatting;Rock & <Roll>;",
				// The description never changes, so it must not name the length of this moment.
				"description": "Past broadcast of the Twitch channel Example_Streamer<br>Began: 2026-12-23 10:22 UTC<br>Recorded while it was live"}},
		"a title that ends with a time": {twitchDoc(t, "video", map[string]any{"title": "Recorded 2026-12-23 15:39"}),
			map[string]string{"title": "Recorded 2026-12-23 15:39"}},
		"own description": {twitchDoc(t, "video", map[string]any{"description": "Mine\nand more"}),
			map[string]string{"description": "Mine<br>and more"}},
		"direct stream": {twitchDoc(t, "stream", nil), map[string]string{
			"title": "What the stream is called", "originalurl": "https://www.twitch.tv/example_streamer?stream=316000000001",
			"channel": "https://www.twitch.tv/example_streamer", "description": "What the stream is called", "subject": "TwitchStream;video;",
		}},
		"direct stream without a title": {twitchDoc(t, "stream", map[string]any{"description": ""}), map[string]string{
			"title": "Example_Streamer", "description": "Stream of the Twitch channel Example_Streamer<br>Began: 2026-12-23 10:22 UTC<br>Recorded while it was live",
		}},
		"clip": {twitchDoc(t, "clip", nil), map[string]string{
			"title": "A clip", "originalurl": "https://clips.twitch.tv/BraveKudu-TiZ_-ix", "creator": "Example_Streamer", "channel": "",
			"subject": "TwitchClips;video;Art;", "description": "", // like tubeup
		}},
	} {
		got := Build(tc.info, BuildOptions{Today: today})
		for key, want := range tc.want {
			if value := got.Get(key); value != want {
				t.Errorf("%s: %s = %q\nwant %q", name, key, value, want)
			}
		}
	}
}

// What the user sets wins, and other sites stay exactly like tubeup.
func TestTwitchMetadataStaysOutOfTheWay(t *testing.T) {
	got := Build(twitchDoc(t, "video", nil), BuildOptions{Custom: map[string][]string{"description": {"own"}, "subject": {"own"}}})
	if got.Get("description") != "own" || got.Get("subject") != "own" {
		t.Errorf("custom values: %v", got)
	}
	other := twitchDoc(t, "video", map[string]any{"extractor": "youtube", "extractor_key": "Youtube", "webpage_url": "https://www.youtube.com/watch?v=a&t=1"})
	got = Build(other, BuildOptions{})
	if got.Get("description") != "" || got.Get("subject") != "Youtube;video;" || got.Get("originalurl") != "https://www.youtube.com/watch?v=a&t=1" ||
		got.Get("channel") != "" {
		t.Errorf("another site: %v", got)
	}
	// Known only from saved fields, without yt-dlp's document.
	about := "What the stream is called"
	got = Build(domain.Info{ID: "316000000001", Extractor: "twitch:stream", Title: about, Description: &about,
		WebpageURL: "https://www.twitch.tv/example_streamer?stream=316000000001"}, BuildOptions{})
	if got.Get("originalurl") != "https://www.twitch.tv/example_streamer?stream=316000000001" || got.Get("title") != about {
		t.Errorf("without the document: %v", got)
	}
}
