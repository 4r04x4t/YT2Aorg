package metadata

import (
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestIdentifier(t *testing.T) {
	tests := []struct {
		name string
		info domain.Info
		want string
	}{
		{
			name: "youtube uses display_id",
			info: domain.Info{Extractor: "youtube", ID: "jNQXAC9IVRw", DisplayID: "jNQXAC9IVRw"},
			want: "youtube-jNQXAC9IVRw",
		},
		{
			name: "display_id wins over id",
			info: domain.Info{Extractor: "soundcloud", ID: "123", DisplayID: "artist-track"},
			want: "soundcloud-artist-track",
		},
		{
			name: "id when display_id is empty",
			info: domain.Info{Extractor: "twitch:clips", ID: "42850523"},
			want: "twitch-clips-42850523",
		},
		{
			name: "colon in extractor becomes dash",
			info: domain.Info{Extractor: "twitch:vod", ID: "v1234567890"},
			want: "twitch-vod-v1234567890",
		},
		{
			name: "punctuation and spaces become dashes, underscore kept",
			info: domain.Info{Extractor: "generic", ID: "a.b c/d_e+f"},
			want: "generic-a-b-c-d_e-f",
		},
		{
			name: "extractor case is kept like tubeup",
			info: domain.Info{Extractor: "BBC", ID: "p01"},
			want: "BBC-p01",
		},
		{
			name: "deviation: non-ASCII display_id falls back to ASCII id",
			info: domain.Info{Extractor: "niconico", ID: "sm9", DisplayID: "日本語-ビデオ"},
			want: "niconico-sm9",
		},
		{
			name: "deviation: non-ASCII id has non-ASCII letters replaced by dashes",
			info: domain.Info{Extractor: "vk", ID: "Привет_1", DisplayID: "Привет_1"},
			want: "vk-------_1",
		},
		{
			name: "deviation: invalid UTF-8 byte becomes a dash",
			info: domain.Info{Extractor: "x", ID: "a\xffb"},
			want: "x-a-b",
		},
		{
			name: "deviation: longer than 100 characters is truncated",
			info: domain.Info{Extractor: "generic", ID: strings.Repeat("a", 120)},
			want: "generic-" + strings.Repeat("a", 92),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Identifier(tt.info); got != tt.want {
				t.Errorf("Identifier() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSanitizeMatchesPythonWordClass(t *testing.T) {
	// Python's re \w is Unicode-aware: letters and digits of any script and
	// the underscore are kept; marks, symbols and punctuation are replaced.
	tests := map[string]string{
		"abc-XYZ_09":  "abc-XYZ_09",
		"á日٣":         "á日٣",
		"a\u0301":     "a-",
		"a€b":         "a-b",
		"tab\tnl\n":   "tab-nl-",
		"Ⅻ½":          "Ⅻ½",
		"emoji🎵end":   "emoji-end",
		"dots.and:co": "dots-and-co",
	}
	for in, want := range tests {
		if got := sanitize(in); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFileName(t *testing.T) {
	tests := map[string]string{
		"/home/user/dl/jNQXAC9IVRw.webm":       "jNQXAC9IVRw.webm",
		`C:\Users\me\dl\jNQXAC9IVRw.en.vtt`:    "jNQXAC9IVRw.en.vtt",
		"jNQXAC9IVRw.info.json":                "jNQXAC9IVRw.info.json",
		"relative/dir/jNQXAC9IVRw.description": "jNQXAC9IVRw.description",
	}
	for in, want := range tests {
		if got := FileName(in); got != want {
			t.Errorf("FileName(%q) = %q, want %q", in, got, want)
		}
	}
}
