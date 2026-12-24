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
