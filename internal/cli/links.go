package cli

import (
	"fmt"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

// expandLinks turns every input into the canonical links yt-dlp receives: a
// video link (even with list=) stays one video, a channel link without a
// section expands to the chosen sections, other sites pass through.
func expandLinks(inputs []string, sections []links.Section) ([]string, error) {
	var out []string
	for _, in := range inputs {
		t, err := links.Parse(in)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", in, err)
		}
		if t.Kind == links.KindChannel && t.Section == "" {
			out = append(out, links.SectionURLs(t, sections)...)
			continue
		}
		out = append(out, t.Canonical)
	}
	return out, nil
}

// parseSections reads a comma-separated list such as "videos,shorts".
func parseSections(list string) ([]links.Section, error) {
	if strings.TrimSpace(list) == "" {
		return links.DefaultSections(), nil
	}
	var out []links.Section
	for _, name := range strings.Split(list, ",") {
		if strings.TrimSpace(name) == "all" {
			return links.AllSections(), nil
		}
		s, ok := links.ParseSection(strings.TrimSpace(name))
		if !ok {
			return nil, fmt.Errorf("--sections: unknown section %q (use %s or all)", name, sectionNames())
		}
		out = append(out, s)
	}
	return out, nil
}

// sectionNames lists the section names for help and errors.
func sectionNames() string {
	var names []string
	for _, s := range links.AllSections() {
		names = append(names, string(s))
	}
	return strings.Join(names, ", ")
}
