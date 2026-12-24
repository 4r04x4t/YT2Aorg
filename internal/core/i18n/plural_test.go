package i18n

import "testing"

func TestN(t *testing.T) {
	b := mustLoad(t, map[string]string{
		"en.json": `{
			"video.one": "{count} video",
			"video.other": "{count} videos",
			"left.other": "{count} left in {dir}",
			"only.en.one": "one thing",
			"only.en.other": "{count} things"
		}`,
		"hu.json": `{
			"video.one": "{count} videó",
			"video.other": "{count} videó",
			"left.one": "{count} maradt itt: {dir}",
			"left.other": "{count} maradt itt: {dir}"
		}`,
	})
	dir := map[string]string{"dir": "/tmp"}
	tests := []struct {
		name, lang, key string
		n               int
		args            map[string]string
		want            string
	}{
		{"english one", "en", "video", 1, nil, "1 video"},
		{"english zero is other", "en", "video", 0, nil, "0 videos"},
		{"english many", "en", "video", 12, nil, "12 videos"},
		{"english negative one", "en", "video", -1, nil, "-1 video"},
		{"hungarian one", "hu", "video", 1, nil, "1 videó"},
		{"hungarian many", "hu", "video", 3, nil, "3 videó"},
		{"missing .one uses .other", "en", "left", 1, dir, "1 left in /tmp"},
		{"hungarian has its own .one", "hu", "left", 1, dir, "1 maradt itt: /tmp"},
		{"missing in hungarian falls back to english", "hu", "only.en", 1, nil, "one thing"},
		{"fallback keeps plural category", "hu", "only.en", 5, nil, "5 things"},
		{"explicit count argument wins", "en", "video", 2, map[string]string{"count": "two"}, "two videos"},
		{"missing everywhere returns key", "en", "nothing", 2, nil, "nothing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := b.N(tt.lang, tt.key, tt.n, tt.args); got != tt.want {
				t.Fatalf("N(%q, %q, %d) = %q, want %q", tt.lang, tt.key, tt.n, got, tt.want)
			}
		})
	}
}

func TestNDoesNotModifyArgs(t *testing.T) {
	b := mustLoad(t, map[string]string{"en.json": `{"k.other":"{count} {x}"}`})
	args := map[string]string{"x": "y"}
	if got := b.N("en", "k", 4, args); got != "4 y" {
		t.Fatalf("N() = %q, want %q", got, "4 y")
	}
	if _, ok := args["count"]; ok || len(args) != 1 {
		t.Fatalf("N() modified the caller's args: %v", args)
	}
}

func TestPluralCategory(t *testing.T) {
	tests := []struct {
		lang string
		n    int
		want string
	}{
		{"en", 1, "one"},
		{"en", 0, "other"},
		{"en", 2, "other"},
		{"hu", 1, "one"},
		{"hu", 21, "other"},
		{"xx", 1, "one"},
		{"xx", 7, "other"},
	}
	for _, tt := range tests {
		if got := pluralCategory(tt.lang, tt.n); got != tt.want {
			t.Errorf("pluralCategory(%q, %d) = %q, want %q", tt.lang, tt.n, got, tt.want)
		}
	}
}
