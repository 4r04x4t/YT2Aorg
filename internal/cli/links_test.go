package cli

import (
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

func TestExpandLinks(t *testing.T) {
	got, err := expandLinks([]string{
		"https://www.youtube.com/watch?v=jNQXAC9IVRw&list=PLabc&index=3",
		"@example",
		"https://www.youtube.com/@example/streams",
		"https://vimeo.com/76979871",
	}, []links.Section{links.SectionVideos, links.SectionShorts})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"https://www.youtube.com/watch?v=jNQXAC9IVRw",
		"https://www.youtube.com/@example/videos",
		"https://www.youtube.com/@example/shorts",
		"https://www.youtube.com/@example/streams",
		"https://vimeo.com/76979871",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if _, err := expandLinks([]string{"javascript:alert(1)"}, nil); err == nil {
		t.Error("want error for a non-http link")
	}
}

func TestParseSections(t *testing.T) {
	if s, err := parseSections(""); err != nil || len(s) != len(links.DefaultSections()) {
		t.Errorf("default = %v %v", s, err)
	}
	if s, err := parseSections("all"); err != nil || len(s) != len(links.AllSections()) {
		t.Errorf("all = %v %v", s, err)
	}
	if s, err := parseSections("videos, playlists"); err != nil || len(s) != 2 {
		t.Errorf("list = %v %v", s, err)
	}
	if _, err := parseSections("videos,nope"); err == nil || !strings.Contains(err.Error(), "shorts") {
		t.Errorf("err = %v", err)
	}
}
