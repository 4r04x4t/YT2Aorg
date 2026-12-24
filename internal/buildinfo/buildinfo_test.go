package buildinfo

import "testing"

func TestCurrentReturnsDevelopmentDefaults(t *testing.T) {
	got := Current()
	want := Info{Version: "dev", Commit: "none", Date: "unknown"}
	if got != want {
		t.Fatalf("Current() = %+v, want %+v", got, want)
	}
}

func TestInfoString(t *testing.T) {
	info := Info{Version: "1.2.3", Commit: "abc1234", Date: "2026-12-10"}
	want := "yt2aorg 1.2.3 (commit abc1234, built 2026-12-10)"
	if got := info.String(); got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}
