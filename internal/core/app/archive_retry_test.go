package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/metadata"
)

// miniArchive is a small archive.org for the real client.
type miniArchive struct {
	mu    sync.Mutex
	items map[string]*miniItem
	// refuse is how many of the next PUTs are turned down with SlowDown, and
	// lose how many are stored without an answer.
	refuse, lose int
	// hidden items are not listed yet.
	hidden bool
}

type miniItem struct {
	source string
	files  map[string]map[string]string
}

func (m *miniArchive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case r.Method == http.MethodPut:
		m.put(w, r)
	case strings.HasPrefix(r.URL.Path, "/metadata/"):
		id := strings.TrimPrefix(r.URL.Path, "/metadata/")
		item := m.items[id]
		if item == nil || m.hidden {
			_, _ = io.WriteString(w, "{}")
			return
		}
		files := []map[string]string{}
		for _, f := range item.files {
			files = append(files, f)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"metadata": map[string]string{"identifier": id, "originalurl": item.source}, "files": files,
		})
	case r.URL.Path == "/advancedsearch.php":
		_, _ = io.WriteString(w, `{"response":{"numFound":0,"start":0,"docs":[]}}`)
	default:
		_, _ = io.WriteString(w, `{"authorized":true}`)
	}
}

func (m *miniArchive) put(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if m.refuse > 0 {
		m.refuse--
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "<Error><Code>SlowDown</Code></Error>")
		return
	}
	id, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if m.items == nil {
		m.items = map[string]*miniItem{}
	}
	if m.items[id] == nil {
		m.items[id] = &miniItem{source: r.Header.Get("X-Archive-Meta-Originalurl"), files: map[string]map[string]string{}}
	}
	m.items[id].files[name] = map[string]string{
		"name": name, "size": fmt.Sprint(len(body)), "md5": r.Header.Get("Content-MD5"),
	}
	if m.lose > 0 {
		m.lose--
		panic(http.ErrAbortHandler)
	}
}

// names returns the files of all items.
func (m *miniArchive) names() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var names []string
	for _, item := range m.items {
		for name := range item.files {
			names = append(names, name)
		}
	}
	return names
}

func (m *miniArchive) set(change func(*miniArchive)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	change(m)
}

// client returns the real client for m. It never sleeps, and gives up
// verifying when the item is not listed at the first look. It has no patience
// with a busy archive, so that eight refusals in a row fail an upload.
func (m *miniArchive) client(t *testing.T) *iarchive.Client {
	t.Helper()
	server := httptest.NewTLSServer(m)
	t.Cleanup(server.Close)
	client, err := iarchive.New(iarchive.Credentials{AccessKey: "test-access", SecretKey: "test-secret"},
		iarchive.WithArchiveURL(server.URL), iarchive.WithS3URL(server.URL), iarchive.WithHTTPClient(server.Client()),
		iarchive.WithIdentifier(metadata.Identifier), iarchive.WithVerifyPolling(time.Hour, 2*time.Hour),
		iarchive.WithRetry(iarchive.RetryPolicy{MaxAttempts: 8, BaseDelay: 2 * time.Second, MaxDelay: 2 * time.Minute}),
		iarchive.WithSleep(func(_ context.Context, d time.Duration) error {
			if d == time.Hour {
				return context.DeadlineExceeded
			}
			return nil
		}))
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// tubeupItems is the production item format.
type tubeupItems struct{}

func (tubeupItems) Identifier(info domain.Info) string { return metadata.Identifier(info) }

func (tubeupItems) Metadata(info domain.Info, collection string, custom map[string][]string) domain.Metadata {
	return metadata.Build(info, metadata.BuildOptions{Collection: collection, Custom: custom, Today: time.Unix(0, 0)})
}

func (tubeupItems) Scrub(raw []byte) ([]byte, error) { return raw, nil }

// addPage makes link lead to a video whose page address is page.
func (e *env) addPage(link, page, extractor, id string) {
	e.addVideo(link, extractor, id)
	info := e.resolver.infos[link]
	info.WebpageURL, info.OriginalURL = page, link
	info.Raw, _ = json.Marshal(map[string]string{
		"id": id, "extractor": extractor, "webpage_url": page, "original_url": link, "title": id,
	})
	e.resolver.infos[link], e.downloader.infos[link] = info, info
}

// tubeupArchiver archives to m in the production format.
func (e *env) tubeupArchiver(t *testing.T, m *miniArchive) *Archiver {
	t.Helper()
	a := e.archiver(t)
	a.Items, a.Store = tubeupItems{}, m.client(t)
	return a
}

// archiveLink runs a for one link, as a queued job does.
func archiveLink(t *testing.T, a *Archiver, link string, opts Options) Result {
	t.Helper()
	rep, err := a.ArchiveMany(t.Context(), []string{link}, opts)
	if err != nil || len(rep.Results) != 1 {
		t.Fatalf("report = %+v, err = %v; want one result", rep, err)
	}
	return rep.Results[0]
}

// wantResult checks the outcome; a nil err accepts any reason.
func wantResult(t *testing.T, step string, res Result, status Status, err error) {
	t.Helper()
	if res.Status != status || err != nil && !errors.Is(res.Err, err) {
		t.Fatalf("%s: %s, %v; want %s, %v", step, res.Status, res.Err, status, err)
	}
}

// TestRetryOfLinkWithChangingAddress covers a link that redirects to another
// signed address at every request; yt-dlp lists only the target. Its retry
// must not be mistaken for a different video.
func TestRetryOfLinkWithChangingAddress(t *testing.T) {
	const link = "https://site.example/get?id=5"
	attempts := 0
	attempt := func(t *testing.T, e *env, a *Archiver) Result {
		t.Helper()
		attempts++
		target := fmt.Sprintf("https://cdn.example/clip.mp4?e=%d&h=abc%d", attempts, attempts)
		e.addPage(target, target, "generic", "clip")
		e.resolver.entries[link] = e.resolver.entries[target]
		return archiveLink(t, a, link, Options{})
	}
	t.Run("upload refused", func(t *testing.T) {
		e, m := newEnv(), &miniArchive{refuse: 8}
		a := e.tubeupArchiver(t, m)
		wantResult(t, "refused", attempt(t, e, a), StatusFailed, nil)
		wantResult(t, "retry", attempt(t, e, a), StatusDone, nil)
		// The upload is complete. Whether the link still leads to the same
		// video is unknown now, and the report must say so.
		wantResult(t, "again", attempt(t, e, a), StatusBlocked, domain.ErrIdentifierTaken)
	})
	t.Run("answer lost, then not listed", func(t *testing.T) {
		// One is enough: a file whose answer is lost is not repeated in the same run.
		e, m := newEnv(), &miniArchive{lose: 1, hidden: true}
		a := e.tubeupArchiver(t, m)
		wantResult(t, "lost", attempt(t, e, a), StatusFailed, nil)
		wantResult(t, "not listed", attempt(t, e, a), StatusFailed, iarchive.ErrNotVerified)
		m.set(func(m *miniArchive) { m.hidden = false })
		wantResult(t, "listed", attempt(t, e, a), StatusSkipped, domain.ErrAlreadyArchived)
	})
}

// TestFailedUploadDecidesWhoMayUseTheItem covers a second video that wants the
// item name of a failed upload.
func TestFailedUploadDecidesWhoMayUseTheItem(t *testing.T) {
	setup := func(t *testing.T, m *miniArchive) *Archiver {
		e := newEnv()
		for _, link := range clipLinks {
			e.addPage(link, link, "generic", "clip")
		}
		return e.tubeupArchiver(t, m)
	}
	t.Run("nothing was stored", func(t *testing.T) {
		m := &miniArchive{refuse: 8}
		a := setup(t, m)
		res := archiveLink(t, a, clipLinks[0], Options{})
		wantResult(t, "first", res, StatusFailed, nil)
		wantResult(t, "second", archiveLink(t, a, clipLinks[1], Options{}), StatusDone, nil)
		wantResult(t, "first again", archiveLink(t, a, clipLinks[0], Options{}), StatusBlocked, domain.ErrIdentifierTaken)
	})
	t.Run("something may be stored", func(t *testing.T) {
		m := &miniArchive{lose: 8, hidden: true}
		a := setup(t, m)
		wantResult(t, "first", archiveLink(t, a, clipLinks[0], Options{}), StatusFailed, nil)
		before := len(m.names())
		// A refused retry of the first video proves nothing about its first try.
		m.set(func(m *miniArchive) { m.refuse = 8 })
		wantResult(t, "first refused", archiveLink(t, a, clipLinks[0], Options{}), StatusFailed, nil)
		res := archiveLink(t, a, clipLinks[1], Options{})
		if res.Status != StatusFailed || !strings.Contains(res.Err.Error(), "try again later") {
			t.Fatalf("second = %s, %v; want a failure that is retried", res.Status, res.Err)
		}
		if after := len(m.names()); after != before {
			t.Fatalf("the second video added %d files to the item of the first", after-before)
		}
		m.set(func(m *miniArchive) { m.hidden = false })
		wantResult(t, "listed", archiveLink(t, a, clipLinks[1], Options{}), StatusBlocked, domain.ErrIdentifierTaken)
	})
}

// TestOnePageWithTwoFilesOfOneName checks that the page address does not make
// its videos look like one.
func TestOnePageWithTwoFilesOfOneName(t *testing.T) {
	const page = "https://site.example/page"
	e, m := newEnv(), &miniArchive{hidden: true}
	for _, link := range clipLinks {
		e.addPage(link, link, "generic", "clip")
		e.resolver.entries[page] = append(e.resolver.entries[page], e.resolver.entries[link]...)
	}
	a := e.tubeupArchiver(t, m)
	for name, run := range map[string]func() (Report, error){
		"one link":      func() (Report, error) { return a.Archive(t.Context(), page, Options{Collection: "c"}) },
		"several links": func() (Report, error) { return a.ArchiveMany(t.Context(), []string{page}, Options{Collection: "c"}) },
	} {
		rep, err := run()
		if err != nil || len(rep.Results) != 2 {
			t.Fatalf("%s: report = %+v, err = %v; want two results", name, rep, err)
		}
		wantResult(t, name+", first", rep.Results[0], StatusFailed, iarchive.ErrNotVerified)
		wantResult(t, name+", second", rep.Results[1], StatusFailed, ErrItemPending)
	}
}

// TestCustomSourceIsRecognised covers --meta originalurl=…, which replaces the
// address that tells direct links apart.
func TestCustomSourceIsRecognised(t *testing.T) {
	m := &miniArchive{}
	e := newEnv()
	for _, link := range clipLinks {
		e.addPage(link, link, "generic", "clip")
	}
	opts := Options{Collection: "c", Meta: map[string][]string{"OriginalURL": {"https://site.example/the-page"}}}
	rep, err := e.tubeupArchiver(t, m).ArchiveMany(t.Context(), clipLinks, opts)
	if err != nil {
		t.Fatal(err)
	}
	// Both items would carry the same source, but only one was uploaded.
	wantResult(t, "first", rep.Results[0], StatusDone, nil)
	wantResult(t, "second", rep.Results[1], StatusBlocked, domain.ErrIdentifierTaken)
	// Another run of the program knows only what the archive lists.
	again := archiveLink(t, e.tubeupArchiver(t, m), clipLinks[0], opts)
	wantResult(t, "same command again", again, StatusSkipped, domain.ErrAlreadyArchived)
	plain := archiveLink(t, e.tubeupArchiver(t, m), clipLinks[0], Options{})
	wantResult(t, "without the custom source", plain, StatusBlocked, domain.ErrIdentifierTaken)
}

// TestCutIdentifiersShareNoItem covers two IDs that differ only after the
// longest identifier the archive accepts.
func TestCutIdentifiersShareNoItem(t *testing.T) {
	m := &miniArchive{hidden: true}
	e := newEnv()
	var links []string
	for _, end := range []string{"-first", "-second"} {
		id := strings.Repeat("a", 95) + end
		links = append(links, "https://vimeo.com/"+id)
		e.addPage("https://vimeo.com/"+id, "https://vimeo.com/"+id, "vimeo", id)
	}
	rep, err := e.tubeupArchiver(t, m).ArchiveMany(t.Context(), links, Options{Collection: "c"})
	if err != nil {
		t.Fatal(err)
	}
	wantResult(t, "first", rep.Results[0], StatusFailed, iarchive.ErrNotVerified)
	if second := rep.Results[1]; second.Status != StatusFailed || errors.Is(second.Err, iarchive.ErrNotVerified) {
		t.Errorf("second = %s, %v; want it to wait for the first", second.Status, second.Err)
	}
	for _, name := range m.names() {
		if strings.Contains(name, "-second") {
			t.Errorf("%s was uploaded into the item of the first video", name)
		}
	}
}
