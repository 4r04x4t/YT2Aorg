package links

import (
	"errors"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func other(canonical string) Target {
	return Target{Kind: KindOther, Canonical: canonical}
}

func TestParseOther(t *testing.T) {
	runParseCases(t, []parseCase{
		{"twitch", "https://www.twitch.tv/videos/123456", other("https://www.twitch.tv/videos/123456")},
		{"no scheme", "vimeo.com/76979871", other("https://vimeo.com/76979871")},
		{"uppercase host", "HTTPS://VIMEO.COM/76979871", other("https://vimeo.com/76979871")},
		{"keeps query and fragment", "https://example.com/a?b=c#d", other("https://example.com/a?b=c#d")},
		{"keeps port", "http://example.com:8080/v", other("http://example.com:8080/v")},
		{"host with port without scheme", "example.com:8080/v", other("https://example.com:8080/v")},
		{"lookalike host", "https://youtube.com.example.org/watch?v=" + vid, other("https://youtube.com.example.org/watch?v=" + vid)},
		{"lookalike prefix", "https://notyoutube.com/watch?v=" + vid, other("https://notyoutube.com/watch?v=" + vid)},
		{"other youtube subdomain", "https://gaming.youtube.com/watch?v=" + vid, other("https://gaming.youtube.com/watch?v=" + vid)},
		{"trimmed", "  https://soundcloud.com/a/b \t", other("https://soundcloud.com/a/b")},
	})
}

func TestParseRejectsUnsafeLinks(t *testing.T) {
	tests := []string{
		"javascript:alert(1)",
		"JavaScript:alert(1)",
		"  javascript:alert(document.cookie)",
		"java\tscript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"file:///etc/passwd",
		"ftp://www.youtube.com/watch?v=" + vid,
		"mailto:someone@example.com",
		"vbscript:msgbox(1)",
		"localhost:8080/x",
		"https://user:pass@example.com/x",
		"https://www.youtube.com@evil.example/watch?v=" + vid,
		"https://",
		"https:///watch?v=" + vid,
		"http://[::1",
		"https://www.youtube.com/watch?v=" + vid + "\x00",
		"https://www.youtube.com/watch?v=" + vid + "\x7f",
		"https://exa mple.com/",
	}
	for _, in := range tests {
		t.Run(in, func(t *testing.T) {
			got, err := Parse(in)
			if !errors.Is(err, domain.ErrUnsupportedURL) {
				t.Fatalf("Parse(%q) = %+v, %v; want ErrUnsupportedURL", in, got, err)
			}
		})
	}
}

func TestParseErrorDoesNotEchoLink(t *testing.T) {
	const secret = "s3cr3t-token"
	_, err := Parse("ftp://example.com/?token=" + secret)
	if err == nil {
		t.Fatal("Parse succeeded, want an error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error %q leaks the link", err)
	}
}

func TestHasScheme(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"https://x", true},
		{"javascript:x", true},
		{"a+b-c.d://x", true},
		{"youtube.com:443/x", false},
		{"youtube.com/x", false},
		{":x", false},
		{"1http://x", false},
		{"ht_tp://x", false},
		{"@x:y", false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := hasScheme(tt.in); got != tt.want {
				t.Fatalf("hasScheme(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

// Share IDs name the account or device that copied the link. They must reach
// neither the site nor the name of an item, and two copies of one link are the
// same link.
func TestParseDropsShareIDs(t *testing.T) {
	for raw, want := range map[string]string{
		"https://site.example/v/1?fbclid=IwAR0abc":              "https://site.example/v/1",
		"https://site.example/v?id=7&fbclid=IwAR0abc&t=1%2C5":   "https://site.example/v?id=7&t=1%2C5",
		"https://www.instagram.com/reel/Abc/?igsh=MXh5&igshid=": "https://www.instagram.com/reel/Abc/",
		"https://m.soundcloud.com/a/b?si=0f1e&utm_source=x":     "https://m.soundcloud.com/a/b?utm_source=x",
		// The name is only known to be a share ID on some sites.
		"https://site.example/v?si=7":                "https://site.example/v?si=7",
		"https://site.example/v?fbclids=7&FBCLID=1":  "https://site.example/v?fbclids=7",
		"https://site.example/v?a=%zz&&b=%20#fbclid": "https://site.example/v?a=%zz&&b=%20#fbclid",
	} {
		got, err := Parse(raw)
		if err != nil || got.Canonical != want {
			t.Errorf("Parse(%q) = %q, %v; want %q", raw, got.Canonical, err, want)
		}
	}
}

// TestWithoutPersonalParts checks that only what names a person is removed, and
// that every other link stays as it is.
func TestWithoutPersonalParts(t *testing.T) {
	for link, want := range map[string]string{ // #nosec G101 -- invented links
		"https://user:pw@site.example/a?v=1":   "https://site.example/a?v=1",
		"https://site.example/a?fbclid=x&v=1":  "https://site.example/a?v=1",
		"https://site.example/a?igshid=x":      "https://site.example/a",
		"https://site.example/a?si=x":          "https://site.example/a?si=x",
		"https://soundcloud.com/a?si=x":        "https://soundcloud.com/a",
		"https://site.example/a b|c?token=x#t": "https://site.example/a b|c?token=x#t",
		"%zz://not a link":                     "%zz://not a link",
	} {
		if got := WithoutPersonalParts(link); got != want {
			t.Errorf("WithoutPersonalParts(%q) = %q, want %q", link, got, want)
		}
	}
}
