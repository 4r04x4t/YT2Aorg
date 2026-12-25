package links

import "testing"

// A Twitch link stays a link to another site for everything that expects
// YouTube, but its address is the canonical one, so that every form of a link
// finds the same job.
func TestParseTwitch(t *testing.T) {
	runParseCases(t, []parseCase{
		{"past broadcast with a start time", "https://m.twitch.tv/videos/2960555530?t=1h2m3s", other("https://www.twitch.tv/videos/2960555530")},
		{"old form", "twitch.tv/ExampleStreamer/v/2960555530", other("https://www.twitch.tv/videos/2960555530")},
		{"player", "https://player.twitch.tv/?video=v2960555530&parent=x.example", other("https://www.twitch.tv/videos/2960555530")},
		{"clip on a channel page", "https://www.twitch.tv/ExampleStreamer/clip/InventedClipName-abc_1", other("https://clips.twitch.tv/InventedClipName-abc_1")},
		{"channel", "https://www.twitch.tv/ExampleStreamer?referrer=raid", other("https://www.twitch.tv/examplestreamer")},
		{"past broadcasts", "https://www.twitch.tv/ExampleStreamer/videos?filter=archives&sort=time", other("https://www.twitch.tv/examplestreamer/videos?filter=archives&sort=time")},
		{"one stream", "https://www.twitch.tv/examplestreamer?stream=316341660369", other("https://www.twitch.tv/examplestreamer?stream=316341660369")},
		{"surrounded by spaces", "  twitch.tv/examplestreamer/live ", other("https://www.twitch.tv/examplestreamer/live")},
		{"page without videos", "https://www.twitch.tv/directory/all?sort=x", other("https://www.twitch.tv/directory/all?sort=x")},
		{"another site", "https://twitch.tv.example.org/videos/1?t=2", other("https://twitch.tv.example.org/videos/1?t=2")},
	})
}

func TestParseTwitchIsStable(t *testing.T) {
	for _, section := range append(TwitchSections(), TwitchLive) {
		address := TwitchSectionURL("examplestreamer", section)
		if got, err := Parse(address); err != nil || got.Canonical != address {
			t.Errorf("Parse(%q) = %q, %v; want no change", address, got.Canonical, err)
		}
	}
}
