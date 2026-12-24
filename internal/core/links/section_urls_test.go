package links

import (
	"reflect"
	"testing"
)

func TestSectionURLs(t *testing.T) {
	const (
		h  = "https://www.youtube.com/@jawed"
		id = "https://www.youtube.com/channel/" + channelID
		c  = "https://www.youtube.com/c/JawedKarim"
	)
	tests := []struct {
		name     string
		link     string
		sections []Section
		want     []string
	}{
		{"handle defaults", h, nil, []string{h + "/videos", h + "/shorts", h + "/streams"}},
		{"empty sections use defaults", h, []Section{}, []string{h + "/videos", h + "/shorts", h + "/streams"}},
		{"channel id chosen", id, []Section{SectionPlaylists, SectionPosts}, []string{id + "/playlists", id + "/posts"}},
		{"link with section", h + "/shorts", []Section{SectionVideos, SectionPodcasts}, []string{h + "/videos", h + "/podcasts"}},
		{"legacy name", c + "/videos", []Section{SectionReleases, SectionCourses}, []string{c + "/releases", c + "/courses"}},
		{"duplicates and unknown dropped", h, []Section{SectionVideos, "about", SectionVideos, SectionStreams}, []string{h + "/videos", h + "/streams"}},
		{"only unknown", h, []Section{"about"}, nil},
		{"video", watchURL, nil, nil},
		{"playlist", listURL, nil, nil},
		{"channel live page", h + "/live", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, err := Parse(tt.link)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tt.link, err)
			}
			got := SectionURLs(target, tt.sections)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("SectionURLs = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSectionURLsHandBuiltTarget(t *testing.T) {
	got := SectionURLs(Target{Kind: KindChannel, ChannelID: channelID}, []Section{SectionShorts})
	want := []string{"https://www.youtube.com/channel/" + channelID + "/shorts"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SectionURLs = %q, want %q", got, want)
	}
	got = SectionURLs(Target{Kind: KindChannel, Handle: "árvíztűrő"}, []Section{SectionShorts})
	want = []string{"https://www.youtube.com/@%C3%A1rv%C3%ADzt%C5%B1r%C5%91/shorts"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SectionURLs = %q, want %q", got, want)
	}
	if got := SectionURLs(Target{Kind: KindChannel}, nil); got != nil {
		t.Fatalf("SectionURLs of an empty channel = %q, want nil", got)
	}
}
