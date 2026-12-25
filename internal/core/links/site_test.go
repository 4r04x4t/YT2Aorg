package links

import "testing"

func TestSite(t *testing.T) {
	for link, want := range map[string]string{
		"https://youtu.be/aaaaaaaaaaa":           "youtube.com",
		"https://music.YouTube.com/watch?v=a":    "youtube.com",
		"https://www.youtube.com./watch?v=a":     "youtube.com",
		"https://video.example.co.uk/1":          "example.co.uk",
		"https://co.uk/1":                        "co.uk",
		"https://player.vimeo.com/video/1":       "vimeo.com",
		"http://localhost:8080/a":                "localhost",
		"https://www.twitch.tv/videos/123?a=b.c": "twitch.tv",
		"no address":                             "no address",
		"https://%zz":                            "https://%zz",
	} {
		if got := Site(link); got != want {
			t.Errorf("Site(%q) = %q, want %q", link, got, want)
		}
	}
}
