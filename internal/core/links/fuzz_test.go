package links

import (
	"errors"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// FuzzParse checks that Parse never panics, fails only with
// ErrUnsupportedURL, and that a canonical URL parses to itself.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		watchURL + "&list=" + listID + "&t=1h2m3s",
		"youtu.be/" + vid + "#t=90",
		"@jawed/community",
		"https://www.youtube.com/channel/" + channelID + "/community?lb=" + postID,
		"https://www.youtube.com/c/JawedKarim/videos",
		"https://www.youtube.com/attribution_link?u=%2Fwatch%3Fv%3D" + vid,
		"https://www.youtube.com/clip/" + clipID,
		"vimeo.com/76979871",
		"javascript:alert(1)",
		"",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		got, err := Parse(raw)
		if err != nil {
			if !errors.Is(err, domain.ErrUnsupportedURL) {
				t.Fatalf("Parse(%q) error %v is not ErrUnsupportedURL", raw, err)
			}
			return
		}
		again, err := Parse(got.Canonical)
		if err != nil {
			t.Fatalf("Parse(%q) canonical %q does not parse: %v", raw, got.Canonical, err)
		}
		if again.Kind != got.Kind || again.Canonical != got.Canonical {
			t.Fatalf("canonical of %q is not stable: %+v then %+v", raw, got, again)
		}
	})
}
