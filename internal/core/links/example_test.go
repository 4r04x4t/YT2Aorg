package links_test

import (
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

func ExampleParse() {
	t, err := links.Parse("youtu.be/jNQXAC9IVRw?si=abc&t=1m5s")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(t.Kind, t.VideoID, t.StartSeconds, t.Canonical)
	// Output: video jNQXAC9IVRw 65 https://www.youtube.com/watch?v=jNQXAC9IVRw
}

func ExampleSectionURLs() {
	t, err := links.Parse("@jawed/community")
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, u := range links.SectionURLs(t, links.DefaultSections()) {
		fmt.Println(u)
	}
	// Output:
	// https://www.youtube.com/@jawed/videos
	// https://www.youtube.com/@jawed/shorts
	// https://www.youtube.com/@jawed/streams
}
