package links

import "testing"

func TestSingleVideo(t *testing.T) {
	for link, want := range map[string]string{
		"https://www.youtube.com/shorts/" + vid:                  "https://www.youtube.com/watch?v=" + vid,
		"https://m.twitch.tv/videos/2960555530?t=1h":             "https://www.twitch.tv/videos/2960555530",
		"https://www.twitch.tv/examplestreamer/clip/Invented-1":  "https://clips.twitch.tv/Invented-1",
		"https://www.twitch.tv/examplestreamer":                  "",
		"https://www.twitch.tv/examplestreamer?stream=316341660": "",
		"https://www.twitch.tv/collections/Abc123":               "",
		"https://www.youtube.com/@invented":                      "",
		"https://vimeo.com/76979871":                             "",
		"javascript:alert(1)":                                    "",
	} {
		got, ok := SingleVideo(link)
		if ok != (want != "") || ok && got != want {
			t.Errorf("SingleVideo(%q) = %q, %t; want %q", link, got, ok, want)
		}
	}
}
