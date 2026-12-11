package iarchive

import (
	"crypto/md5" // #nosec G501 -- IA-S3 uses MD5 checksums
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeIA is an in-memory archive.org: the Metadata API, advanced search and
// IA-S3 PUT. Handlers registered in fail* hooks can inject errors.
type fakeIA struct {
	t  *testing.T
	mu sync.Mutex

	// items maps identifiers to their Metadata API document.
	items map[string]string
	// searchDocs is returned for every search; queries are recorded.
	searchDocs []map[string]any
	queries    []string
	searchCode int
	// searchBody, when set, is served with HTTP 200 instead of searchDocs.
	searchBody string
	searchHook func(http.ResponseWriter, *http.Request) bool

	// puts records every successful IA-S3 PUT in order.
	puts []put
	// putHook may answer a PUT instead of storing it (attempt is 1-based
	// per path). Returning false stores the file.
	putHook  func(w http.ResponseWriter, r *http.Request, attempt int) bool
	attempts map[string]int

	// metadataHook may answer a Metadata API call (call is 1-based).
	metadataHook  func(w http.ResponseWriter, id string, call int) bool
	metadataCalls int
}

type put struct {
	path    string
	header  http.Header
	body    []byte
	length  int64
	chunked bool
}

func newFakeIA(t *testing.T) *fakeIA {
	return &fakeIA{t: t, items: map[string]string{}, attempts: map[string]int{}}
}

func (f *fakeIA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/metadata/"):
		f.serveMetadata(w, strings.TrimPrefix(r.URL.Path, "/metadata/"))
	case r.Method == http.MethodGet && r.URL.Path == "/advancedsearch.php":
		f.serveSearch(w, r)
	case r.Method == http.MethodPut:
		f.servePut(w, r)
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusBadRequest)
	}
}

func (f *fakeIA) serveMetadata(w http.ResponseWriter, id string) {
	f.mu.Lock()
	f.metadataCalls++
	call := f.metadataCalls
	hook := f.metadataHook
	doc, ok := f.items[id]
	f.mu.Unlock()
	if hook != nil && hook(w, id, call) {
		return
	}
	if !ok {
		doc = "{}"
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, doc)
}

func (f *fakeIA) serveSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f.mu.Lock()
	f.queries = append(f.queries, q.Get("q"))
	code, docs, body, hook := f.searchCode, f.searchDocs, f.searchBody, f.searchHook
	f.mu.Unlock()
	if q.Get("output") != "json" || len(q["fl[]"]) == 0 || q.Get("sort[]") != "identifier asc" {
		http.Error(w, "bad search parameters", http.StatusBadRequest)
		return
	}
	if hook != nil && hook(w, r) {
		return
	}
	if code != 0 {
		w.WriteHeader(code)
		fmt.Fprint(w, "not json")
		return
	}
	if body != "" {
		fmt.Fprint(w, body)
		return
	}
	if docs == nil {
		docs = []map[string]any{}
	}
	page := 1
	if q.Get("page") != "" {
		var err error
		page, err = strconv.Atoi(q.Get("page"))
		if err != nil || page < 1 {
			http.Error(w, "bad search page", http.StatusBadRequest)
			return
		}
	}
	start := min((page-1)*searchRows, len(docs))
	end := min(start+searchRows, len(docs))
	_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{
		"numFound": len(docs), "start": start, "docs": docs[start:end],
	}})
}

func (f *fakeIA) servePut(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.attempts[r.URL.EscapedPath()]++
	attempt := f.attempts[r.URL.EscapedPath()]
	hook := f.putHook
	f.mu.Unlock()
	if hook != nil && hook(w, r, attempt) {
		_, _ = io.Copy(io.Discard, r.Body)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	sum := md5.Sum(body) // #nosec G401 -- checksum, not security
	if got := r.Header.Get("Content-MD5"); got != hex.EncodeToString(sum[:]) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `<Error><Code>BadDigest</Code><Message>md5 mismatch</Message></Error>`)
		return
	}
	f.mu.Lock()
	f.puts = append(f.puts, put{
		path:    r.URL.EscapedPath(),
		header:  r.Header.Clone(),
		body:    body,
		length:  r.ContentLength,
		chunked: len(r.TransferEncoding) > 0,
	})
	f.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func (f *fakeIA) setItem(id, doc string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[id] = doc
}

func (f *fakeIA) recordedPuts() []put {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]put(nil), f.puts...)
}

func (f *fakeIA) metadataCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.metadataCalls
}

func (f *fakeIA) recordedQueries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.queries...)
}
