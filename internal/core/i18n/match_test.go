package i18n

import "testing"

func TestMatch(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"empty", "", "en"},
		{"telegram english", "en", "en"},
		{"telegram hungarian", "hu", "hu"},
		{"region subtag", "hu-HU", "hu"},
		{"underscore", "hu_HU", "hu"},
		{"uppercase", "HU", "hu"},
		{"surrounding spaces", "  hu  ", "hu"},
		{"unknown language", "de", "en"},
		{"unknown with region", "pt-BR", "en"},
		{"garbage", ";;,,=q", "en"},
		{"accept-language order", "hu-HU,hu;q=0.9,en-US;q=0.8,en;q=0.7", "hu"},
		{"accept-language q wins over order", "en;q=0.5, hu;q=0.8", "hu"},
		{"accept-language skips unsupported", "de-DE,de;q=0.9,hu;q=0.5", "hu"},
		{"accept-language q=0 excludes", "hu;q=0, en;q=0.1", "en"},
		{"only excluded", "hu;q=0", "en"},
		{"wildcard", "*", "en"},
		{"wildcard after unsupported", "fr, *;q=0.5", "en"},
		{"equal q keeps first", "hu;q=0.7, en;q=0.7", "hu"},
		{"invalid q ignored entry", "hu;q=abc, en", "en"},
		{"q above one ignored entry", "hu;q=2, en;q=0.4", "en"},
		{"other parameters", "hu;level=1;q=0.9, en;q=0.8", "hu"},
		{"uppercase Q", "en;Q=0.1, hu;Q=0.9", "hu"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Match(tt.in); got != tt.want {
				t.Fatalf("Match(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
