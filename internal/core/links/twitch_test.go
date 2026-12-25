package links

import "testing"

func TestTwitch(t *testing.T) {
	const base = "https://www.twitch.tv/"
	video := func(id string) TwitchTarget {
		return TwitchTarget{Kind: TwitchVideo, ID: id, Canonical: base + "videos/" + id}
	}
	clip := TwitchTarget{Kind: TwitchClip, ID: "BraveKudu-TiZ_-ix", Canonical: "https://clips.twitch.tv/BraveKudu-TiZ_-ix"}
	channel := func(section TwitchSection, canonical string) TwitchTarget {
		return TwitchTarget{Kind: TwitchChannel, Login: "examplestreamer", Section: section, Canonical: base + "examplestreamer" + canonical}
	}
	for link, want := range map[string]TwitchTarget{
		"https://www.twitch.tv/videos/2960555530":                               video("2960555530"),
		"https://m.twitch.tv/videos/2960555530?t=1h2m":                          video("2960555530"),
		"twitch.tv/videos/2960555530?filter=archives&sort=time":                 video("2960555530"),
		"https://www.twitch.tv/ExampleStreamer/v/2960555530":                    video("2960555530"),
		"https://www.twitch.tv/examplestreamer/video/2960555530":                video("2960555530"),
		"https://www.twitch.tv/examplestreamer/schedule?vodID=2960555530":       video("2960555530"),
		"https://player.twitch.tv/?video=v2960555530&parent=x":                  video("2960555530"),
		"https://clips.twitch.tv/BraveKudu-TiZ_-ix":                             clip,
		"https://clips.twitch.tv/examplestreamer/BraveKudu-TiZ_-ix":             clip,
		"https://clips.twitch.tv/embed?clip=BraveKudu-TiZ_-ix&parent=x":         clip,
		"https://www.twitch.tv/examplestreamer/clip/BraveKudu-TiZ_-ix?range=7d": clip,
		"https://m.twitch.tv/clip/BraveKudu-TiZ_-ix":                            clip,
		"https://www.twitch.tv/collections/o9zZer3IQBhTJw": {
			Kind: TwitchCollection, ID: "o9zZer3IQBhTJw", Canonical: base + "collections/o9zZer3IQBhTJw"},
		"https://www.twitch.tv/ExampleStreamer":                                   channel("", ""),
		"twitch.tv/examplestreamer/":                                              channel("", ""),
		"https://www.twitch.tv/examplestreamer/about":                             channel("", ""),
		"https://player.twitch.tv/?channel=ExampleStreamer&parent=x":              channel("", ""),
		"https://www.twitch.tv/examplestreamer/live":                              channel(TwitchLive, "/live"),
		"https://www.twitch.tv/examplestreamer/videos?filter=archives&sort=time":  channel(TwitchBroadcasts, "/videos?filter=archives&sort=time"),
		"https://www.twitch.tv/examplestreamer/videos?sort=views&filter=archives": channel(TwitchBroadcasts, "/videos?filter=archives&sort=time"),
		"https://www.twitch.tv/examplestreamer/videos?filter=highlights":          channel(TwitchHighlights, "/videos?filter=highlights&sort=time"),
		"https://www.twitch.tv/examplestreamer/videos?filter=uploads":             channel(TwitchUploads, "/videos?filter=uploads&sort=time"),
		"https://www.twitch.tv/examplestreamer/videos?filter=clips&range=7d":      channel(TwitchClips, "/clips?filter=clips&range=all"),
		"https://www.twitch.tv/examplestreamer/clips?range=24hr":                  channel(TwitchClips, "/clips?filter=clips&range=all"),
		"https://www.twitch.tv/examplestreamer/videos":                            channel("", "/videos?filter=all&sort=time"),
		"https://www.twitch.tv/examplestreamer/videos?filter=collections":         channel("", "/videos?filter=collections&sort=time"),
		"https://www.twitch.tv/examplestreamer?stream=316341660369": {Kind: TwitchStream, ID: "316341660369",
			Login: "examplestreamer", Canonical: base + "examplestreamer?stream=316341660369"},
	} {
		got, ok := Twitch(link)
		if !ok || got != want {
			t.Errorf("%s:\n got %+v %v\nwant %+v", link, got, ok, want)
		}
		if again, ok := Twitch(got.Canonical); !ok || again.Canonical != got.Canonical || again.Kind != got.Kind {
			t.Errorf("%s: the canonical address %s is read as %+v %v", link, got.Canonical, again, ok)
		}
	}
}

func TestTwitchRefusesOtherLinks(t *testing.T) {
	for _, link := range []string{
		"", "https://www.twitch.tv", "https://www.twitch.tv/directory/category/art", "https://www.twitch.tv/videos",
		"https://www.twitch.tv/videos/12ab", "https://www.twitch.tv/a-b", "https://clips.twitch.tv/", "https://clips.twitch.tv/embed",
		"https://www.twitch.tv/name?stream=x", "https://twitch.tv.example/videos/1", "https://www.youtube.com/watch?v=aaaaaaaaaaa",
		"https://help.twitch.tv/s/article/video-on-demand", "https://user:pass@www.twitch.tv/videos/1", "javascript:alert(1)",
		"https://player.twitch.tv/", "https://www.twitch.tv/popout/examplestreamer/chat",
	} {
		if got, ok := Twitch(link); ok {
			t.Errorf("%s: %+v", link, got)
		}
	}
}

func TestTwitchSectionURLs(t *testing.T) {
	for _, section := range append(TwitchSections(), TwitchLive) {
		target, ok := Twitch(TwitchSectionURL("examplestreamer", section))
		if want := section; !ok || target.Section != want && section != TwitchBroadcasts || target.Login != "examplestreamer" {
			t.Errorf("%s: %+v %v", section, target, ok)
		}
		if parsed, ok := ParseTwitchSection(" " + string(section) + " "); !ok || parsed != section {
			t.Errorf("%s: parsed as %q %v", section, parsed, ok)
		}
	}
	if _, ok := ParseTwitchSection("shorts"); ok {
		t.Error("shorts is no section of Twitch")
	}
}
