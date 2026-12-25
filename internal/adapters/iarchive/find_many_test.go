package iarchive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// manyInfos are count different YouTube videos.
func manyInfos(count int) []domain.Info {
	infos := make([]domain.Info, count)
	for i := range infos {
		id := fmt.Sprintf("video%06d", i)
		infos[i] = domain.Info{ID: id, Extractor: "youtube", WebpageURL: "https://www.youtube.com/watch?v=" + id}
	}
	return infos
}

// searchIndex answers a search as archive.org does: with the documents that
// contain one of the phrases.
func searchIndex(t *testing.T, docs []map[string]any) func(http.ResponseWriter, *http.Request) bool {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) bool {
		query, found := r.URL.Query().Get("q"), []map[string]any{}
		for _, doc := range docs {
			source, _ := doc["originalurl"].(string)
			id := source[strings.LastIndex(source, "=")+1:]
			if strings.Contains(query, `"`+doc["identifier"].(string)+`"`) || id != "" && strings.Contains(query, `"`+id+`"`) {
				found = append(found, doc)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"numFound": len(found), "start": 0, "docs": found}})
		return true
	}
}

func TestFindManyLooksForAWholeChannelInFewSearches(t *testing.T) {
	const videos = 4349
	infos := manyInfos(videos)
	var docs []map[string]any
	for i := 0; i < videos; i += 3 {
		docs = append(docs, map[string]any{"identifier": "youtube-" + infos[i].ID, "originalurl": infos[i].WebpageURL,
			"format": []string{"JSON", "WebM", "Metadata"}})
	}
	fake := newFakeIA(t)
	fake.searchHook = searchIndex(t, docs)
	var longest int
	inner := fake.searchHook
	fake.searchHook = func(w http.ResponseWriter, r *http.Request) bool {
		longest = max(longest, len(r.URL.RequestURI()))
		return inner(w, r)
	}
	var pauses []time.Duration
	c, _ := newTestClient(t, fake, WithIdentifier(tubeupID), WithSleep(func(_ context.Context, d time.Duration) error {
		pauses = append(pauses, d)
		return nil
	}))
	hits, err := c.FindMany(t.Context(), infos)
	if err != nil || len(hits) != videos {
		t.Fatalf("%d hits, %v", len(hits), err)
	}
	for i, hit := range hits {
		if want := i%3 == 0; (hit.Item != nil) != want || hit.Unsure {
			t.Fatalf("video %d: %+v, archived %t", i, hit, want)
		}
	}
	if got := hits[3].Item; !got.HasMedia || got.Identifier != "youtube-video000003" || !strings.HasSuffix(got.URL, "/details/youtube-video000003") {
		t.Errorf("item = %+v", got)
	}
	searches := len(fake.recordedQueries())
	if searches > 50 || fake.metadataCallCount() != 0 {
		t.Errorf("%d searches and %d item requests for %d videos", searches, fake.metadataCallCount(), videos)
	}
	if longest > 8000 {
		t.Errorf("the longest address has %d bytes; servers refuse more than about 8000", longest)
	}
	if len(pauses) != searches-1 || pauses[0] != manyPause {
		t.Errorf("%d pauses between %d searches", len(pauses), searches)
	}
}

// Long addresses of other sites must not make one search too long for a server.
func TestFindManySplitsLongQueries(t *testing.T) {
	infos := make([]domain.Info, 100)
	for i := range infos {
		infos[i] = domain.Info{ID: fmt.Sprint(i), Extractor: "site", WebpageURL: fmt.Sprintf("https://example.org/%s/%d", strings.Repeat("long/", 30), i)}
	}
	fake := newFakeIA(t)
	longest, searches := 0, 0
	fake.searchHook = func(_ http.ResponseWriter, r *http.Request) bool {
		longest, searches = max(longest, len(r.URL.RequestURI())), searches+1
		return false
	}
	c, _ := newTestClient(t, fake, WithIdentifier(tubeupID), WithSleep(func(context.Context, time.Duration) error { return nil }))
	hits, err := c.FindMany(t.Context(), infos)
	if err != nil || len(hits) != 100 || slices.ContainsFunc(hits, func(hit ports.ArchiveHit) bool { return hit.Unsure }) {
		t.Fatalf("hits = %+v, %v", hits, err)
	}
	if longest > 8000 || searches < 2 {
		t.Errorf("%d searches, the longest address has %d bytes", searches, longest)
	}
}

// The rules of Find apply: a hit that proves nothing is never an archived video.
func TestFindManyNeverTakesAnUncertainHitForAVideo(t *testing.T) {
	media := []string{"WebM"}
	tests := map[string]struct {
		doc    map[string]any
		found  bool
		unsure bool
	}{
		"own identifier": {map[string]any{"identifier": "youtube-jNQXAC9IVRw", "format": media}, true, false},
		"other identifier": {map[string]any{"identifier": "zoo-1", "originalurl": "https://youtu.be/jNQXAC9IVRw",
			"format": "h.264"}, true, false},
		"a recording":     {map[string]any{"identifier": "youtube-jNQXAC9IVRw", "format": []string{"JSON", "Matroska"}}, true, false},
		"its first part":  {map[string]any{"identifier": "youtube-jNQXAC9IVRw", "format": []string{"Matroska", "h.264"}}, false, true},
		"no media":        {map[string]any{"identifier": "youtube-jNQXAC9IVRw", "format": []string{"JSON", "Item Tile"}}, false, true},
		"no format list":  {map[string]any{"identifier": "youtube-jNQXAC9IVRw"}, false, true},
		"strange formats": {map[string]any{"identifier": "youtube-jNQXAC9IVRw", "format": 7}, false, true},
		"ID in a text": {map[string]any{"identifier": "zoo-1", "originalurl": "https://www.youtube.com/results?q=jNQXAC9IVRw",
			"format": media}, false, true},
		"other upper and lower case": {map[string]any{"identifier": "youtube-JNQXAC9IVRW",
			"originalurl": "https://www.youtube.com/watch?v=JNQXAC9IVRW", "format": media}, false, false},
		"other site":    {map[string]any{"identifier": "zoo-1", "originalurl": "https://example.org/jNQXAC9IVRw", "format": media}, false, false},
		"no identifier": {map[string]any{"originalurl": meInfo.WebpageURL, "format": media}, false, false},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			fake := newFakeIA(t)
			fake.searchDocs = []map[string]any{test.doc}
			c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
			hits, err := c.FindMany(t.Context(), []domain.Info{meInfo})
			if err != nil || len(hits) != 1 || (hits[0].Item != nil) != test.found || hits[0].Unsure != test.unsure {
				t.Fatalf("hits = %+v, %v; want found %t, unsure %t", hits, err, test.found, test.unsure)
			}
		})
	}
	// An answer with only a part of the hits proves what is in it, and no absence.
	fake := newFakeIA(t)
	fake.searchBody = `{"response":{"numFound":2000,"start":0,"docs":[{"identifier":"youtube-jNQXAC9IVRw","format":["WebM"]}]}}`
	c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
	hits, err := c.FindMany(t.Context(), append(manyInfos(1), meInfo))
	if err != nil || hits[0].Item != nil || !hits[0].Unsure || hits[1].Item == nil {
		t.Errorf("incomplete answer: %+v, %v", hits, err)
	}
}

func TestFindManyReportsWhatItCouldNotAsk(t *testing.T) {
	infos := append([]domain.Info{meInfo}, manyInfos(150)...)
	for name, second := range map[string]string{
		"search error": `{"error":"[RANGE_OUT_OF_BOUNDS]"}`,
		"no documents": `{"response":{"numFound":1}}`,
		"not JSON":     `<html>`,
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeIA(t)
			searches := 0
			fake.searchHook = func(w http.ResponseWriter, _ *http.Request) bool {
				if searches++; searches == 1 {
					_, _ = fmt.Fprint(w, `{"response":{"numFound":1,"start":0,"docs":[{"identifier":"youtube-jNQXAC9IVRw","format":["WebM"]}]}}`)
				} else {
					_, _ = fmt.Fprint(w, second)
				}
				return true
			}
			c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
			hits, err := c.FindMany(t.Context(), infos)
			if !errors.Is(err, ErrSearch) || len(hits) != len(infos) {
				t.Fatalf("%d hits, %v", len(hits), err)
			}
			if hits[0].Item == nil || hits[1].Unsure || !hits[len(hits)-1].Unsure {
				t.Errorf("first %+v, second %+v, last %+v", hits[0], hits[1], hits[len(hits)-1])
			}
		})
	}
	refused := newFakeIA(t)
	refused.searchHook = func(w http.ResponseWriter, _ *http.Request) bool {
		http.Error(w, "no", http.StatusForbidden)
		return true
	}
	c, _ := newTestClient(t, refused, WithIdentifier(tubeupID))
	if _, err := c.FindMany(t.Context(), infos); err == nil || len(err.Error()) > 300 || !strings.Contains(err.Error(), "403") {
		t.Errorf("a refused search = %v", err)
	}
	c, _ = newTestClient(t, newFakeIA(t))
	if hits, err := c.FindMany(t.Context(), infos[:1]); !errors.Is(err, ErrNoIdentifier) || !hits[0].Unsure {
		t.Errorf("without identifiers: %+v, %v", hits, err)
	}
}

// Other sites have short IDs, so their whole address is looked for.
func TestFindManyQueryOfAnotherSite(t *testing.T) {
	c, _ := newTestClient(t, newFakeIA(t), WithIdentifier(tubeupID))
	query, count := c.manyQuery([]domain.Info{
		{ID: "9", Extractor: "vimeo", WebpageURL: `https://vimeo.com/9?a="b"`}, meInfo,
	})
	want := `identifier:("vimeo-9" OR "youtube-jNQXAC9IVRw") OR originalurl:("https://vimeo.com/9?a=\"b\"" OR "jNQXAC9IVRw")`
	if query != want || count != 2 {
		t.Errorf("query = %s for %d videos\nwant    %s", query, count, want)
	}
	long := domain.Info{ID: "1", Extractor: "site", WebpageURL: "https://example.org/" + strings.Repeat("a", 2*manyQueryBytes)}
	if _, count := c.manyQuery([]domain.Info{long, meInfo}); count != 1 {
		t.Errorf("a long address was joined by %d videos", count-1)
	}
}
