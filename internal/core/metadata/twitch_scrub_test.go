package metadata

import (
	"strings"
	"testing"
)

// The addresses of a stream carry a token of Twitch, which names the address of the
// viewer, and a signature. The info.json of a recording must hold neither.
func TestScrubRemovesTheTokenOfTwitch(t *testing.T) {
	const viewer = `%7B%22channel%22%3A%22example_streamer%22%2C%22device_id%22%3A%22invented-device%22%2C%22user_ip%22%3A%22203.0.113.9%22%7D`
	raw := `{"id":"316000000001","extractor":"twitch:stream","webpage_url":"https://www.twitch.tv/example_streamer",` +
		`"title":"example_streamer (live)","formats":[{"format_id":"1080p60","protocol":"m3u8_native","ext":"mp4",` +
		`"url":"https://video-weaver.fra02.hls.ttvnw.net/v1/playlist/InventedPlaylistSecret.m3u8",` +
		`"manifest_url":"https://usher.ttvnw.net/api/channel/hls/example_streamer.m3u8?allow_source=true&p=1&sig=0123456789abcdef0123456789abcdef01234567&token=` + viewer + `"}],` +
		`"url":"https://video-weaver.fra02.hls.ttvnw.net/v1/playlist/InventedPlaylistSecret.m3u8"}`
	clean, err := Scrub([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"203.0.113.9", "invented-device", "0123456789abcdef0123456789abcdef01234567", "user_ip"} {
		if strings.Contains(string(clean), secret) {
			t.Errorf("%q is left in %s", secret, clean)
		}
	}
	if !strings.Contains(string(clean), `"1080p60"`) {
		t.Errorf("the formats are gone: %s", clean)
	}
}
