package links

import "strings"

// Section is one tab of a YouTube channel. Each section is a separate,
// selectable source of videos (PLAN.md D30).
type Section string

// The channel sections YT2Aorg can archive. Their values are the URL path
// segments YouTube uses for the tabs.
const (
	SectionVideos    Section = "videos"
	SectionShorts    Section = "shorts"
	SectionStreams   Section = "streams"
	SectionPlaylists Section = "playlists"
	SectionPodcasts  Section = "podcasts"
	SectionReleases  Section = "releases"
	SectionCourses   Section = "courses"
	SectionPosts     Section = "posts"
)

// DefaultSections returns the sections archived when the user picks none:
// Videos, Shorts and Live (streams). Each call returns a new slice.
func DefaultSections() []Section {
	return []Section{SectionVideos, SectionShorts, SectionStreams}
}

// AllSections returns every channel section in display order. Each call
// returns a new slice.
func AllSections() []Section {
	return []Section{
		SectionVideos, SectionShorts, SectionStreams, SectionPlaylists,
		SectionPodcasts, SectionReleases, SectionCourses, SectionPosts,
	}
}

// Valid reports whether s is one of the canonical channel sections.
func (s Section) Valid() bool {
	for _, known := range AllSections() {
		if s == known {
			return true
		}
	}
	return false
}

// ParseSection maps a user-supplied or URL section name to its canonical
// Section, case-insensitively. It accepts the aliases "community" (the old
// name of the posts tab) and "live" (the streams tab as shown to users).
func ParseSection(name string) (Section, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	switch name {
	case "community":
		return SectionPosts, true
	case "live":
		return SectionStreams, true
	}
	if s := Section(name); s.Valid() {
		return s, true
	}
	return "", false
}
