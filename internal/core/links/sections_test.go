package links

import (
	"reflect"
	"testing"
)

func TestDefaultSections(t *testing.T) {
	want := []Section{SectionVideos, SectionShorts, SectionStreams}
	got := DefaultSections()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DefaultSections() = %v, want %v", got, want)
	}
	got[0] = SectionPosts
	if again := DefaultSections(); !reflect.DeepEqual(again, want) {
		t.Fatalf("DefaultSections() shares its backing array: %v", again)
	}
}

func TestAllSections(t *testing.T) {
	got := AllSections()
	if len(got) != 8 {
		t.Fatalf("AllSections() has %d sections, want 8", len(got))
	}
	for _, s := range got {
		if !s.Valid() {
			t.Errorf("section %q is not valid", s)
		}
	}
}

func TestParseSection(t *testing.T) {
	tests := []struct {
		in     string
		want   Section
		wantOK bool
	}{
		{"videos", SectionVideos, true},
		{"Shorts", SectionShorts, true},
		{" streams ", SectionStreams, true},
		{"live", SectionStreams, true},
		{"playlists", SectionPlaylists, true},
		{"podcasts", SectionPodcasts, true},
		{"releases", SectionReleases, true},
		{"courses", SectionCourses, true},
		{"posts", SectionPosts, true},
		{"community", SectionPosts, true},
		{"featured", "", false},
		{"", "", false},
		{"about", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, ok := ParseSection(tt.in)
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("ParseSection(%q) = %q, %v; want %q, %v", tt.in, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestSectionValid(t *testing.T) {
	if Section("community").Valid() {
		t.Error(`Section("community").Valid() = true; aliases are not canonical sections`)
	}
	if !SectionCourses.Valid() {
		t.Error("SectionCourses.Valid() = false")
	}
}
