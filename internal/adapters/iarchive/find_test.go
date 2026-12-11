package iarchive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func tubeupID(info domain.Info) string { return info.Extractor + "-" + info.ID }

const (
	videoItem = `{"created":1,"metadata":{"identifier":"youtube-jNQXAC9IVRw"},"files":[
		{"name":"jNQXAC9IVRw.info.json","size":"20824","format":"JSON","source":"original"},
		{"name":"jNQXAC9IVRw.webm","size":"618670","format":"WebM","source":"original"}]}`
	sideFilesOnly = `{"metadata":{},"files":[
		{"name":"x.info.json","size":"1","format":"JSON"},
		{"name":"x.jpg","size":"1","format":"JPEG"},
		{"name":"x_meta.xml","format":"Metadata"}]}`
	formatOnly = `{"files":[{"name":"stream","size":7,"format":"h.264"}]}`
)

var meInfo = domain.Info{
	ID:         "jNQXAC9IVRw",
	Extractor:  "youtube",
	WebpageURL: "https://www.youtube.com/watch?v=jNQXAC9IVRw",
}

func TestSearchRejectsIncompleteOrMalformedResults(t *testing.T) {
	docs := make([]map[string]any, searchRows)
	for i := range docs {
		docs[i] = map[string]any{"identifier": fmt.Sprintf("other-%d", i), "originalurl": "https://example.test/unrelated"}
	}
	truncated, err := json.Marshal(map[string]any{"response": map[string]any{"numFound": searchRows + 1, "start": 0, "docs": docs}})
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"truncated results":   string(truncated),
		"missing count":       `{"response":{"start":0,"docs":[]}}`,
		"missing start":       `{"response":{"numFound":0,"docs":[]}}`,
		"wrong start":         `{"response":{"numFound":0,"start":1,"docs":[]}}`,
		"missing docs":        `{"response":{"numFound":0,"start":0}}`,
		"null docs":           `{"response":{"numFound":0,"start":0,"docs":null}}`,
		"negative count":      `{"response":{"numFound":-1,"start":0,"docs":[]}}`,
		"short page":          `{"response":{"numFound":51,"start":0,"docs":[{"identifier":"x"}]}}`,
		"contradictory count": `{"response":{"numFound":0,"start":0,"docs":[{"identifier":"other"}]}}`,
		"duplicate id":        `{"response":{"numFound":2,"start":0,"docs":[{"identifier":"x"},{"identifier":"x"}]}}`,
		"matching id missing": `{"response":{"numFound":1,"start":0,"docs":[{"originalurl":"https://www.youtube.com/watch?v=jNQXAC9IVRw"}]}}`,
		"invalid url field":   `{"response":{"numFound":1,"start":0,"docs":[{"identifier":"x","originalurl":42}]}}`,
		"invalid url list":    `{"response":{"numFound":1,"start":0,"docs":[{"identifier":"x","originalurl":["https://example.test",null]}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeIA(t)
			fake.searchBody = body
			c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
			_, found, err := c.Find(t.Context(), meInfo)
			if found || !errors.Is(err, ErrSearch) {
				t.Fatalf("found=%t err=%v, want search error", found, err)
			}
		})
	}
}

func TestSearchAcceptsMatchInTruncatedResults(t *testing.T) {
	fake := newFakeIA(t)
	for i := range searchRows + 1 {
		fake.searchDocs = append(fake.searchDocs, map[string]any{
			"identifier": fmt.Sprintf("other-%03d", i), "originalurl": "https://example.test/unrelated",
		})
	}
	fake.searchDocs[0] = map[string]any{"identifier": "existing", "originalurl": meInfo.WebpageURL}
	c, _ := newTestClient(t, fake)
	id, err := c.search(t.Context(), meInfo)
	if err != nil || id != "existing" || len(fake.recordedQueries()) != 1 {
		t.Fatalf("identifier=%q err=%v, want existing match", id, err)
	}
}

func TestSearchChecksLaterPagesBeforeDeclaringAbsence(t *testing.T) {
	for _, withMatch := range []bool{false, true} {
		t.Run(fmt.Sprintf("match=%t", withMatch), func(t *testing.T) {
			fake := newFakeIA(t)
			for i := range searchRows + 1 {
				fake.searchDocs = append(fake.searchDocs, map[string]any{
					"identifier": fmt.Sprintf("other-%03d", i), "originalurl": "https://example.test/unrelated",
				})
			}
			if withMatch {
				fake.searchDocs[searchRows]["originalurl"] = meInfo.WebpageURL
			}
			c, _ := newTestClient(t, fake)
			id, err := c.search(t.Context(), meInfo)
			want := ""
			if withMatch {
				want = fmt.Sprintf("other-%03d", searchRows)
			}
			if err != nil || id != want || len(fake.recordedQueries()) != 2 {
				t.Fatalf("identifier=%q requests=%d err=%v, want %q after two pages",
					id, len(fake.recordedQueries()), err, want)
			}
		})
	}
}

func TestSearchStopsAtBoundWhenNoMatchIsFound(t *testing.T) {
	fake := newFakeIA(t)
	for i := range 1001 {
		fake.searchDocs = append(fake.searchDocs, map[string]any{
			"identifier": fmt.Sprintf("other-%04d", i), "originalurl": "https://example.test/unrelated",
		})
	}
	c, _ := newTestClient(t, fake)
	_, err := c.search(t.Context(), meInfo)
	if !errors.Is(err, ErrSearch) || len(fake.recordedQueries()) != 20 {
		t.Fatalf("requests=%d err=%v, want bounded search error", len(fake.recordedQueries()), err)
	}
}

func TestSearchRejectsChangingResultCount(t *testing.T) {
	fake := newFakeIA(t)
	for i := range searchRows + 1 {
		fake.searchDocs = append(fake.searchDocs, map[string]any{
			"identifier": fmt.Sprintf("other-%03d", i), "originalurl": "https://example.test/unrelated",
		})
	}
	fake.searchHook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("page") != "2" {
			return false
		}
		fmt.Fprint(w, `{"response":{"numFound":52,"start":50,"docs":[{"identifier":"x"},{"identifier":"y"}]}}`)
		return true
	}
	c, _ := newTestClient(t, fake)
	if _, err := c.search(t.Context(), meInfo); !errors.Is(err, ErrSearch) {
		t.Fatalf("changed count error = %v", err)
	}
}

func TestFind(t *testing.T) {
	tests := []struct {
		name      string
		info      domain.Info
		items     map[string]string
		docs      []map[string]any
		wantFound bool
		wantID    string
		wantMedia bool
		wantQuery bool
	}{
		{
			name:      "tubeup identifier exists",
			info:      meInfo,
			items:     map[string]string{"youtube-jNQXAC9IVRw": videoItem},
			wantFound: true, wantID: "youtube-jNQXAC9IVRw", wantMedia: true,
		},
		{
			name:      "identifier exists without media",
			info:      meInfo,
			items:     map[string]string{"youtube-jNQXAC9IVRw": sideFilesOnly},
			wantFound: true, wantID: "youtube-jNQXAC9IVRw",
		},
		{
			name:      "absent everywhere",
			info:      meInfo,
			wantQuery: true,
		},
		{
			name:      "found by exact originalurl under another identifier",
			info:      meInfo,
			items:     map[string]string{"jawed-jNQXAC9IVRw": formatOnly},
			docs:      []map[string]any{{"identifier": "jawed-jNQXAC9IVRw", "originalurl": "https://www.youtube.com/watch?v=jNQXAC9IVRw"}},
			wantFound: true, wantID: "jawed-jNQXAC9IVRw", wantMedia: true, wantQuery: true,
		},
		{
			name:      "found by video id in another youtube url form",
			info:      meInfo,
			items:     map[string]string{"me-at-the-zoo": sideFilesOnly},
			docs:      []map[string]any{{"identifier": "me-at-the-zoo", "originalurl": []string{"https://youtu.be/jNQXAC9IVRw?si=x"}}},
			wantFound: true, wantID: "me-at-the-zoo", wantQuery: true,
		},
		{
			name: "id match on another site is ignored",
			info: meInfo,
			docs: []map[string]any{
				{"identifier": "other", "originalurl": "https://example.com/jNQXAC9IVRw"},
			},
			wantQuery: true,
		},
		{
			name:      "found by video id in a scheme-less originalurl",
			info:      meInfo,
			items:     map[string]string{"x": sideFilesOnly},
			docs:      []map[string]any{{"identifier": "x", "originalurl": "youtube.com/watch?v=jNQXAC9IVRw"}},
			wantFound: true, wantID: "x", wantQuery: true,
		},
		{
			name:      "scheme-less originalurl on another site is ignored",
			info:      meInfo,
			docs:      []map[string]any{{"identifier": "x", "originalurl": "example.com/jNQXAC9IVRw"}},
			wantQuery: true,
		},
		{
			name:  "short id on other site needs same host",
			info:  domain.Info{ID: "123", Extractor: "vimeo", WebpageURL: "https://vimeo.com/123"},
			items: map[string]string{"vimeo-copy": sideFilesOnly},
			docs: []map[string]any{
				{"identifier": "unrelated", "originalurl": "https://example.org/page/123"},
				{"identifier": "vimeo-copy", "originalurl": "https://www.vimeo.com/123"},
			},
			wantFound: true, wantID: "vimeo-copy", wantQuery: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeIA(t)
			for id, doc := range tt.items {
				fake.setItem(id, doc)
			}
			fake.searchDocs = tt.docs
			c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
			item, found, err := c.Find(context.Background(), tt.info)
			if err != nil {
				t.Fatal(err)
			}
			if found != tt.wantFound || item.Identifier != tt.wantID || item.HasMedia != tt.wantMedia {
				t.Errorf("got %+v found=%v, want id %q found=%v media=%v", item, found, tt.wantID, tt.wantFound, tt.wantMedia)
			}
			if found && item.URL != c.archiveURL+"/details/"+tt.wantID {
				t.Errorf("URL = %q", item.URL)
			}
			queries := fake.recordedQueries()
			if (len(queries) > 0) != tt.wantQuery {
				t.Errorf("queries = %v, want search %v", queries, tt.wantQuery)
			}
			if tt.wantQuery {
				want := fmt.Sprintf(`originalurl:("%s") OR originalurl:("%s")`, tt.info.WebpageURL, tt.info.ID)
				if queries[0] != want {
					t.Errorf("query = %q, want %q", queries[0], want)
				}
			}
		})
	}
}

func TestFindEscapesQuery(t *testing.T) {
	fake := newFakeIA(t)
	c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
	info := domain.Info{ID: `a"b\c`, Extractor: "x", WebpageURL: `https://e.test/?q="x"`}
	if _, _, err := c.Find(context.Background(), info); err != nil {
		t.Fatal(err)
	}
	want := `originalurl:("https://e.test/?q=\"x\"") OR originalurl:("a\"b\\c")`
	if got := fake.recordedQueries()[0]; got != want {
		t.Errorf("query = %q, want %q", got, want)
	}
}

func TestFindEmptyIdentifierSkipsMetadata(t *testing.T) {
	fake := newFakeIA(t)
	c, _ := newTestClient(t, fake, WithIdentifier(func(domain.Info) string { return "" }))
	if _, found, err := c.Find(context.Background(), domain.Info{WebpageURL: "https://e.test/v"}); err != nil || found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if n := fake.metadataCallCount(); n != 0 {
		t.Errorf("metadata called %d times", n)
	}
	if q := fake.recordedQueries(); len(q) != 1 || q[0] != `originalurl:("https://e.test/v")` {
		t.Errorf("queries = %q", q)
	}
}

func TestFindByIDWithoutPageURL(t *testing.T) {
	fake := newFakeIA(t)
	fake.searchDocs = []map[string]any{{"identifier": "hit", "originalurl": "https://www.youtube.com/watch?v=jNQXAC9IVRw"}}
	fake.setItem("hit", sideFilesOnly)
	c, _ := newTestClient(t, fake, WithIdentifier(func(domain.Info) string { return "" }))
	item, found, err := c.Find(context.Background(), domain.Info{ID: "jNQXAC9IVRw", Extractor: "youtube"})
	if err != nil || !found || item.Identifier != "hit" {
		t.Fatalf("item=%+v found=%v err=%v, want hit", item, found, err)
	}
	if q := fake.recordedQueries(); len(q) != 1 || q[0] != `originalurl:("jNQXAC9IVRw")` {
		t.Errorf("queries = %q", q)
	}
}

func TestFindRejectsStaleSearchHit(t *testing.T) {
	fake := newFakeIA(t)
	fake.searchDocs = []map[string]any{{"identifier": "stale", "originalurl": meInfo.WebpageURL}}
	c, _ := newTestClient(t, fake, WithIdentifier(func(domain.Info) string { return "" }))
	if _, found, err := c.Find(t.Context(), meInfo); found || !errors.Is(err, ErrSearch) {
		t.Fatalf("found=%v err=%v, want stale search error", found, err)
	}
}

func TestFindRejectsSearchHitsWithoutOriginalURL(t *testing.T) {
	for name, doc := range map[string]map[string]any{
		"missing": {"identifier": "hit"},
		"null":    {"identifier": "hit", "originalurl": nil},
		"empty":   {"identifier": "hit", "originalurl": ""},
		"spaces":  {"identifier": "hit", "originalurl": "   "},
		"array":   {"identifier": "hit", "originalurl": []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeIA(t)
			fake.searchDocs = []map[string]any{doc}
			c, _ := newTestClient(t, fake, WithIdentifier(func(domain.Info) string { return "" }))
			if _, found, err := c.Find(t.Context(), meInfo); found || !errors.Is(err, ErrSearch) {
				t.Fatalf("found=%v err=%v, want ambiguous search error", found, err)
			}
		})
	}
}

func TestFindAmbiguousOriginalURL(t *testing.T) {
	tests := []struct {
		name string
		info domain.Info
		url  string
	}{
		{"id prefix", domain.Info{ID: "123", WebpageURL: "https://vimeo.com/123"}, "https://vimeo.com/1234"},
		{"id in unrelated parameter", meInfo, "https://youtube.com/watch?v=other&list=jNQXAC9IVRw"},
		{"unknown URL form", domain.Info{ID: "123", WebpageURL: "https://vimeo.com/123"}, "https://vimeo.com/videos/123"},
		{"unknown site without page URL", domain.Info{ID: "123"}, "https://example.com/123"},
		{"youtube without site context", domain.Info{ID: "jNQXAC9IVRw"}, "https://youtube.com/watch?v=jNQXAC9IVRw"},
		{"duplicate youtube video parameter", meInfo, "https://youtube.com/watch?v=jNQXAC9IVRw&v=other"},
		{"nonstandard port", meInfo, "https://youtube.com:8443/watch?v=jNQXAC9IVRw"},
		{"userinfo", meInfo, "https://user@youtube.com/watch?v=jNQXAC9IVRw"},
		{"youtube aliases with unknown path", domain.Info{ID: "123", WebpageURL: "https://youtube.com/channel/123"}, "https://youtu.be/channel/123"},
		{"youtube short host unrelated path", meInfo, "https://youtu.be/embed/jNQXAC9IVRw"},
		{"different fragment", domain.Info{ID: "123", WebpageURL: "https://example.com/video#123"}, "https://example.com/video#1234"},
		{"different subdomain", domain.Info{ID: "123", WebpageURL: "https://example.com/123"}, "https://music.example.com/123"},
		{"different scheme", domain.Info{ID: "123", WebpageURL: "https://example.com/123"}, "http://example.com/123"},
		{"missing scheme", domain.Info{ID: "123", WebpageURL: "https://example.com/123"}, "example.com/123"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeIA(t)
			fake.searchDocs = []map[string]any{{"identifier": "unrelated", "originalurl": tt.url}}
			c, _ := newTestClient(t, fake, WithIdentifier(func(domain.Info) string { return "" }))
			if _, found, err := c.Find(t.Context(), tt.info); found || !errors.Is(err, ErrSearch) {
				t.Fatalf("found=%v err=%v, want ambiguous search error", found, err)
			}
		})
	}
}

func TestFindYouTubeURLVariants(t *testing.T) {
	for _, u := range []string{
		"https://youtu.be/jNQXAC9IVRw?si=x",
		"youtube.com/watch?v=jNQXAC9IVRw&t=10",
		"https://www.youtube-nocookie.com/embed/jNQXAC9IVRw",
		"https://m.youtube.com/shorts/jNQXAC9IVRw",
		"https://youtube.com/live/jNQXAC9IVRw",
	} {
		t.Run(u, func(t *testing.T) {
			fake := newFakeIA(t)
			fake.searchDocs = []map[string]any{{"identifier": "hit", "originalurl": u}}
			fake.setItem("hit", sideFilesOnly)
			c, _ := newTestClient(t, fake, WithIdentifier(func(domain.Info) string { return "" }))
			item, found, err := c.Find(t.Context(), meInfo)
			if err != nil || !found || item.Identifier != "hit" {
				t.Fatalf("item=%+v found=%v err=%v, want hit", item, found, err)
			}
		})
	}
}

func TestFindExactMatchAfterAmbiguousPage(t *testing.T) {
	fake := newFakeIA(t)
	for i := 0; i < searchRows; i++ {
		fake.searchDocs = append(fake.searchDocs, map[string]any{
			"identifier": fmt.Sprintf("other-%03d", i), "originalurl": "https://youtube.com/watch?v=other&list=jNQXAC9IVRw",
		})
	}
	fake.searchDocs = append(fake.searchDocs, map[string]any{
		"identifier": "exact", "originalurl": "https://youtu.be/jNQXAC9IVRw",
	})
	fake.setItem("exact", sideFilesOnly)
	c, _ := newTestClient(t, fake, WithIdentifier(func(domain.Info) string { return "" }))
	item, found, err := c.Find(t.Context(), meInfo)
	if err != nil || !found || item.Identifier != "exact" {
		t.Fatalf("item=%+v found=%v err=%v, want exact match", item, found, err)
	}
}

func TestFindNothingToSearch(t *testing.T) {
	fake := newFakeIA(t)
	c, _ := newTestClient(t, fake, WithIdentifier(func(domain.Info) string { return "" }))
	if _, found, err := c.Find(context.Background(), domain.Info{}); err != nil || found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if len(fake.recordedQueries()) != 0 {
		t.Error("no search expected")
	}
}

func TestFindErrors(t *testing.T) {
	t.Run("no identifier function", func(t *testing.T) {
		c, _ := newTestClient(t, newFakeIA(t))
		if _, _, err := c.Find(context.Background(), meInfo); !errors.Is(err, ErrNoIdentifier) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("metadata API error", func(t *testing.T) {
		fake := newFakeIA(t)
		fake.metadataHook = func(w http.ResponseWriter, _ string, _ int) bool {
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
		if _, _, err := c.Find(context.Background(), meInfo); err == nil || !strings.Contains(err.Error(), "403") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("metadata not json", func(t *testing.T) {
		fake := newFakeIA(t)
		fake.setItem("youtube-jNQXAC9IVRw", "<html>")
		c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
		if _, _, err := c.Find(context.Background(), meInfo); err == nil {
			t.Error("want error")
		}
	})
	t.Run("metadata bad file list", func(t *testing.T) {
		fake := newFakeIA(t)
		fake.setItem("youtube-jNQXAC9IVRw", `{"files":[{"name":"a","size":"big"}]}`)
		c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
		if _, _, err := c.Find(context.Background(), meInfo); err == nil {
			t.Error("want error")
		}
	})
	t.Run("search error", func(t *testing.T) {
		fake := newFakeIA(t)
		fake.searchCode = http.StatusBadRequest
		c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
		if _, _, err := c.Find(context.Background(), meInfo); err == nil {
			t.Error("want error")
		}
	})
	t.Run("search not json", func(t *testing.T) {
		fake := newFakeIA(t)
		fake.searchCode = http.StatusOK
		c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
		if _, _, err := c.Find(context.Background(), meInfo); err == nil {
			t.Error("want error")
		}
	})
	for name, body := range map[string]string{
		"search backend error":    `{"error":"[BACKEND_ERROR] Invalid or no response from Elasticsearch"}`,
		"search query error":      `{"error":"a token is at an unexpected position"}`,
		"search without response": `{"responseHeader":{"status":0}}`,
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeIA(t)
			fake.searchBody = body
			c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
			_, found, err := c.Find(context.Background(), meInfo)
			if err == nil || found {
				t.Fatalf("found=%v err=%v, want error", found, err)
			}
			if !errors.Is(err, ErrSearch) {
				t.Errorf("err = %v, want ErrSearch", err)
			}
		})
	}
	t.Run("metadata of search hit fails", func(t *testing.T) {
		fake := newFakeIA(t)
		fake.searchDocs = []map[string]any{{"identifier": "hit", "originalurl": meInfo.WebpageURL}}
		fake.metadataHook = func(w http.ResponseWriter, id string, _ int) bool {
			if id != "hit" {
				return false
			}
			w.WriteHeader(http.StatusNotFound)
			return true
		}
		c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
		if _, _, err := c.Find(context.Background(), meInfo); err == nil {
			t.Error("want error")
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		c, _ := newTestClient(t, newFakeIA(t), WithIdentifier(tubeupID))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, _, err := c.Find(ctx, meInfo); !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestFindRejectsInvalidMetadataDocuments(t *testing.T) {
	for name, body := range map[string]string{
		"null":          `null`,
		"error":         `{"error":"unavailable"}`,
		"unknown":       `{"unexpected":true}`,
		"null files":    `{"files":null}`,
		"bad metadata":  `{"metadata":"invalid"}`,
		"null metadata": `{"metadata":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeIA(t)
			fake.setItem("youtube-jNQXAC9IVRw", body)
			c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
			if _, found, err := c.Find(t.Context(), meInfo); found || err == nil {
				t.Fatalf("found=%v err=%v, want invalid metadata error", found, err)
			}
		})
	}
}

func TestFindWhitespaceEmptyMetadataMeansAbsent(t *testing.T) {
	fake := newFakeIA(t)
	fake.setItem("youtube-jNQXAC9IVRw", `{ }`)
	c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
	if _, found, err := c.Find(t.Context(), meInfo); found || err != nil {
		t.Fatalf("found=%v err=%v, want absence", found, err)
	}
}

func TestFindJSONSizeLimit(t *testing.T) {
	if c, _ := New(Credentials{}); c.maxJSON != defaultMaxJSON {
		t.Errorf("maxJSON = %d", c.maxJSON)
	}
	t.Run("oversized document", func(t *testing.T) {
		fake := newFakeIA(t)
		fake.setItem("youtube-jNQXAC9IVRw", `{"files":[],"pad":"`+strings.Repeat("x", 4096)+`"}`)
		c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
		c.maxJSON = 1024
		if _, _, err := c.Find(context.Background(), meInfo); err == nil || !strings.Contains(err.Error(), "larger than") {
			t.Errorf("err = %v, want size limit error", err)
		}
	})
	t.Run("document at the limit", func(t *testing.T) {
		fake := newFakeIA(t)
		doc := `{"files":[]}`
		fake.setItem("youtube-jNQXAC9IVRw", doc)
		c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
		c.maxJSON = int64(len(doc))
		if _, found, err := c.Find(context.Background(), meInfo); err != nil || !found {
			t.Errorf("found=%v err=%v", found, err)
		}
	})
}

func TestHasMedia(t *testing.T) {
	tests := []struct {
		file iaFile
		want bool
	}{
		{iaFile{Name: "a.MKV"}, true},
		{iaFile{Name: "a.m4a"}, true},
		{iaFile{Name: "a.opus"}, true},
		{iaFile{Name: "a.mp4", Format: "h.264"}, true},
		{iaFile{Name: "noext", Format: "VBR MP3"}, true},
		{iaFile{Name: "noext", Format: "Matroska"}, true},
		{iaFile{Name: "a.info.json", Format: "JSON"}, false},
		{iaFile{Name: "a.jpg", Format: "JPEG Thumb"}, false},
		{iaFile{Name: "a.thumbs/x.jpg", Format: "Thumbnail"}, false},
		{iaFile{Name: "a.en.vtt", Format: "Web Video Text Tracks"}, false},
	}
	for _, tt := range tests {
		if got := (itemMetadata{Files: []iaFile{tt.file}}).hasMedia(); got != tt.want {
			t.Errorf("hasMedia(%+v) = %v, want %v", tt.file, got, tt.want)
		}
	}
}

func TestSameSite(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"https://www.youtube.com/watch?v=x", "https://youtu.be/x", true},
		{"https://m.youtube.com/watch?v=x", "https://music.youtube.com/watch?v=x", true},
		{"https://www.youtube-nocookie.com/embed/x", "https://youtube.com/watch?v=x", true},
		{"https://vimeo.com/1", "http://WWW.Vimeo.com/1", true},
		{"https://vimeo.com/1", "https://example.com/1", false},
		{"https://vimeo.com/1", "::bad", false},
		{"youtube.com/watch?v=x", "https://www.youtube.com/watch?v=x", true},
		{"www.youtube.com/watch?v=x", "youtu.be/x", true},
		{"//vimeo.com/1", "https://vimeo.com/1", true},
		{"example.com/x", "https://www.youtube.com/watch?v=x", false},
		{"no-host", "no-host", false},
	}
	for _, tt := range tests {
		if got := sameSite(tt.a, tt.b); got != tt.want {
			t.Errorf("sameSite(%q, %q) = %v", tt.a, tt.b, got)
		}
	}
}
