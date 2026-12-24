package rss

import (
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

func FuzzParseFeed(f *testing.F) {
	f.Add([]byte(atomFixture))
	f.Add([]byte(`<feed><entry><videoId>../../etc</videoId><link href="file:///etc/passwd"/></entry></feed>`))
	f.Add([]byte(`<feed/>`))
	f.Fuzz(func(t *testing.T, data []byte) {
		items, err := parseFeed(data)
		if err != nil {
			return
		}
		for _, item := range items {
			target, err := links.Parse(item.ID)
			if err != nil || target.Kind != links.KindVideo || target.VideoID != item.ID ||
				target.Canonical != item.URL {
				t.Fatalf("feed returned a noncanonical video: %+v, %v", item, err)
			}
		}
	})
}
