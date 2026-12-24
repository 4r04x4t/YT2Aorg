package links

import (
	"net/url"
	"strings"
)

// SectionURLs returns one canonical URL per channel section for a channel
// Target, in the order given, skipping unknown and repeated sections. With no
// sections it uses DefaultSections. Targets that are not channels yield nil.
func SectionURLs(t Target, sections []Section) []string {
	base := channelBase(t)
	if base == "" {
		return nil
	}
	if len(sections) == 0 {
		sections = DefaultSections()
	}
	var urls []string
	seen := make(map[Section]bool, len(sections))
	for _, s := range sections {
		if !s.Valid() || seen[s] {
			continue
		}
		seen[s] = true
		urls = append(urls, base+"/"+string(s))
	}
	return urls
}

// channelBase returns the canonical URL of the whole channel, preferring the
// permanent channel ID, then the handle, then the legacy URL Parse produced.
func channelBase(t Target) string {
	switch {
	case t.Kind != KindChannel:
		return ""
	case t.ChannelID != "":
		return youtubeBase + "/channel/" + t.ChannelID
	case t.Handle != "":
		return youtubeBase + "/@" + url.PathEscape(t.Handle)
	case t.Section != "":
		return strings.TrimSuffix(t.Canonical, "/"+string(t.Section))
	}
	return t.Canonical
}
