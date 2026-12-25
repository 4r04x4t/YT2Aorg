package iarchive

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func itemFrom(originalURL string) string {
	return fmt.Sprintf(`{"metadata":{"originalurl":%q},"files":[{"name":"video.mp4","format":"MPEG4"}]}`, originalURL)
}

// TestFindComparesSourceOfSharedIdentifier covers identifiers that several
// videos can have: an item of a different video is a conflict, not a hit.
func TestFindComparesSourceOfSharedIdentifier(t *testing.T) {
	generic := domain.Info{ID: "video", Extractor: "generic", WebpageURL: "https://b.example/other/video.mp4"}
	watch := domain.Info{ID: "watch", Extractor: "generic", WebpageURL: "https://b.example/watch.php?v=2"}
	html5 := domain.Info{ID: "index-1", Extractor: "html5", WebpageURL: "https://b.example/index.html"}
	signed := domain.Info{ID: "video", Extractor: "generic", WebpageURL: "https://b.example/video.mp4",
		OriginalURL: "https://b.example/video.mp4?token=x"}
	longID := strings.Repeat("a", 95)
	long := domain.Info{ID: longID + "-second", Extractor: "vimeo", WebpageURL: "https://vimeo.com/" + longID + "-second"}
	foreign := domain.Info{ID: "動画二", Extractor: "site", WebpageURL: "https://site.example/v/動画二"}
	for _, tt := range []struct {
		name  string
		info  domain.Info
		doc   string
		taken bool
	}{
		{"same link", generic, itemFrom(generic.WebpageURL), false},
		{"http instead of https and www", generic, itemFrom("http://www.b.example/other/video.mp4"), false},
		{"other site", generic, itemFrom("https://a.example/media/video.mp4"), true},
		{"other folder", generic, itemFrom("https://b.example/media/video.mp4"), true},
		{"other port", generic, itemFrom("https://b.example:8443/other/video.mp4"), true},
		{"other query", watch, itemFrom("https://b.example/watch.php?v=1"), true},
		{"other page", html5, itemFrom("https://a.example/index.html"), true},
		{"address without its token", signed, itemFrom("https://b.example/video.mp4"), false},
		{"address with its token", signed, itemFrom("https://b.example/video.mp4?token=x"), false},
		{"signed address of another video", signed, itemFrom("https://b.example/clips/video.mp4?token=x"), true},
		{"one of several sources", generic,
			`{"metadata":{"originalurl":["https://a.example/video.mp4","https://b.example/other/video.mp4"]},"files":[]}`, false},
		{"no source", generic, `{"metadata":{},"files":[]}`, false},
		{"blank source", generic, itemFrom("  "), false},
		{"unreadable source", generic, itemFrom("tape 7, side B"), false},
		{"word instead of a source", generic, itemFrom("unknown"), false},
		{"source without a scheme", generic, itemFrom("b.example/other/video.mp4"), false},
		{"other source without a scheme", generic, itemFrom("a.example/video.mp4"), true},
		{"video without a web address", domain.Info{ID: "video", Extractor: "generic", WebpageURL: "rtmp://b.example/video"},
			itemFrom("https://a.example/video.mp4"), false},
		{"source of a wrong type", generic, `{"metadata":{"originalurl":7},"files":[]}`, false},
		{"cut identifier, same video", long, itemFrom("https://player.vimeo.com/video/" + longID + "-second"), false},
		{"cut identifier, other video", long, itemFrom("https://vimeo.com/" + longID + "-first"), true},
		{"non-ASCII ID, same video", foreign, itemFrom("https://site.example/watch/%E5%8B%95%E7%94%BB%E4%BA%8C"), false},
		{"non-ASCII ID, other video", foreign, itemFrom("https://site.example/v/動画一"), true},
		// A real ID is unique; older items carry many forms of its URL.
		{"unique identifier", meInfo, itemFrom("https://example.com/mirror"), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			identifier := func(info domain.Info) string { return tubeupID(info)[:min(100, len(tubeupID(info)))] }
			fake := newFakeIA(t)
			fake.setItem(identifier(tt.info), tt.doc)
			c, _ := newTestClient(t, fake, WithIdentifier(identifier))
			item, found, err := c.Find(t.Context(), tt.info)
			if !tt.taken {
				if err != nil || !found || item.Identifier != identifier(tt.info) {
					t.Fatalf("item = %+v, found = %t, err = %v; want found", item, found, err)
				}
				return
			}
			if found || !errors.Is(err, domain.ErrIdentifierTaken) {
				t.Fatalf("found = %t, err = %v; want ErrIdentifierTaken", found, err)
			}
			if !strings.Contains(err.Error(), identifier(tt.info)) || !strings.Contains(err.Error(), tt.info.WebpageURL) {
				t.Errorf("error %q does not name the item and the video", err)
			}
		})
	}
}

// TestFindSearchesAfterIdentifierConflict checks that a video archived under
// another name is still found when its own identifier is taken.
func TestFindSearchesAfterIdentifierConflict(t *testing.T) {
	info := domain.Info{ID: "video", Extractor: "generic", WebpageURL: "https://b.example/other/video.mp4"}
	fake := newFakeIA(t)
	fake.setItem("generic-video", itemFrom("https://a.example/video.mp4"))
	fake.setItem("my-upload", itemFrom(info.WebpageURL))
	fake.searchDocs = []map[string]any{{"identifier": "my-upload", "originalurl": info.WebpageURL}}
	c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
	item, found, err := c.Find(t.Context(), info)
	if err != nil || !found || item.Identifier != "my-upload" || !item.HasMedia {
		t.Fatalf("item = %+v, found = %t, err = %v; want my-upload", item, found, err)
	}
}

// TestFindDoesNotSearchForFileNames checks that a link is archivable although
// its "ID" is a common word that matches unrelated items.
func TestFindDoesNotSearchForFileNames(t *testing.T) {
	info := domain.Info{ID: "video", Extractor: "generic", WebpageURL: "https://b.example/other/video.mp4"}
	fake := newFakeIA(t)
	fake.searchDocs = []map[string]any{{"identifier": "cats", "originalurl": "https://b.example/video/cats.mp4"}}
	c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
	if _, found, err := c.Find(t.Context(), info); found || err != nil {
		t.Fatalf("found = %t, err = %v; want absent", found, err)
	}
	if q := fake.recordedQueries(); len(q) != 1 || q[0] != `originalurl:("https://b.example/other/video.mp4")` {
		t.Errorf("queries = %q, want only the link", q)
	}
}

// TestSearchNeverMatchesUnreadableAddresses covers two addresses that cannot
// be compared: they are not the same video.
func TestSearchNeverMatchesUnreadableAddresses(t *testing.T) {
	info := domain.Info{ID: "video", Extractor: "generic", WebpageURL: "rtmp://b.example/video"}
	if match, uncertain := matchesVideo("unknown", info); match || uncertain {
		t.Errorf("match = %t, uncertain = %t", match, uncertain)
	}
}

func TestIdentifierTakenShortensForeignSource(t *testing.T) {
	info := domain.Info{WebpageURL: "https://b.example/v"}
	err := identifierTaken("generic-v", "https://a.example/"+strings.Repeat("é", 500), info)
	if n := len(err.Error()); n > maxShownSource+200 || !strings.Contains(err.Error(), "…") {
		t.Errorf("message of %d bytes: %v", n, err)
	}
}
