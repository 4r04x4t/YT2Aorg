package iarchive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// testItem writes files into a temp dir and returns an item that uses them.
func testItem(t *testing.T, contents map[string]string, order ...string) domain.Item {
	t.Helper()
	dir := t.TempDir()
	item := domain.Item{
		Identifier: "youtube-jNQXAC9IVRw",
		Metadata: domain.Metadata{
			"title":       {"Me at the zoo"},
			"collection":  {"opensource_movies", "community_video"},
			"mediatype":   {"movies"},
			"description": {"Line one<br>Ünïcode ✓"},
			"subject":     {"Youtube;video;"},
			"external_id": {"jNQXAC9IVRw"},
		},
	}
	for i, name := range order {
		p := filepath.Join(dir, fmt.Sprintf("f%d", i))
		if err := os.WriteFile(p, []byte(contents[name]), 0o600); err != nil {
			t.Fatal(err)
		}
		item.Files = append(item.Files, domain.File{Name: name, Path: p, Size: int64(len(contents[name]))})
	}
	return item
}

func TestUploadHeaders(t *testing.T) {
	contents := map[string]string{
		"jNQXAC9IVRw.webm":        strings.Repeat("v", 3000),
		"jNQXAC9IVRw.info.json":   `{"id":"jNQXAC9IVRw"}`,
		"jNQXAC9IVRw.description": "",
		"subs/a b(ü).vtt":         "WEBVTT",
	}
	item := testItem(t, contents, "jNQXAC9IVRw.webm", "jNQXAC9IVRw.info.json", "jNQXAC9IVRw.description", "subs/a b(ü).vtt")
	fake := newFakeIA(t)
	c, rec := newTestClient(t, fake)
	if err := c.Upload(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	puts := fake.recordedPuts()
	if len(puts) != 4 {
		t.Fatalf("got %d PUTs", len(puts))
	}
	if len(rec.all()) != 0 {
		t.Errorf("unexpected retries: %v", rec.all())
	}
	wantPaths := []string{
		"/youtube-jNQXAC9IVRw/jNQXAC9IVRw.webm",
		"/youtube-jNQXAC9IVRw/jNQXAC9IVRw.info.json",
		"/youtube-jNQXAC9IVRw/jNQXAC9IVRw.description",
		"/youtube-jNQXAC9IVRw/subs/a%20b%28%C3%BC%29.vtt",
	}
	total := 0
	for _, v := range contents {
		total += len(v)
	}
	for i, p := range puts {
		name := item.Files[i].Name
		if p.path != wantPaths[i] {
			t.Errorf("PUT %d path = %q, want %q", i, p.path, wantPaths[i])
		}
		if string(p.body) != contents[name] || p.length != int64(len(contents[name])) || p.chunked {
			t.Errorf("PUT %d body/length mismatch: len %d chunked %v", i, p.length, p.chunked)
		}
		if got := p.header.Get("Authorization"); got != "LOW "+testAccess+":"+testSecret {
			t.Errorf("PUT %d authorization header wrong", i)
		}
		first, last := i == 0, i == len(puts)-1
		checkHeader(t, p.header, "X-Amz-Auto-Make-Bucket", first, "1")
		checkHeader(t, p.header, "X-Archive-Size-Hint", first, fmt.Sprint(total))
		checkHeader(t, p.header, "X-Archive-Queue-Derive", !last, "0")
		checkHeader(t, p.header, "X-Archive-Meta-Mediatype", first, "movies")
		checkHeader(t, p.header, "X-Archive-Meta01-Collection", first, "opensource_movies")
		checkHeader(t, p.header, "X-Archive-Meta02-Collection", first, "community_video")
		checkHeader(t, p.header, "X-Archive-Meta-Title", first, "uri(Me%20at%20the%20zoo)")
		checkHeader(t, p.header, "X-Archive-Meta-Description", first, "uri(Line%20one%3Cbr%3E%C3%9Cn%C3%AFcode%20%E2%9C%93)")
		checkHeader(t, p.header, "X-Archive-Meta-External--Id", first, "jNQXAC9IVRw")
		checkHeader(t, p.header, "X-Archive-Meta-Subject", first, "Youtube;video;")
	}
}

func checkHeader(t *testing.T, h http.Header, key string, present bool, want string) {
	t.Helper()
	got, ok := h[http.CanonicalHeaderKey(key)]
	switch {
	case present && (!ok || len(got) != 1 || got[0] != want):
		t.Errorf("%s = %q, want %q", key, got, want)
	case !present && ok:
		t.Errorf("%s = %q, want absent", key, got)
	}
}

func TestUploadSingleFile(t *testing.T) {
	item := testItem(t, map[string]string{"a.mp4": "data"}, "a.mp4")
	fake := newFakeIA(t)
	c, _ := newTestClient(t, fake)
	if err := c.Upload(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	p := fake.recordedPuts()[0]
	checkHeader(t, p.header, "X-Amz-Auto-Make-Bucket", true, "1")
	checkHeader(t, p.header, "X-Archive-Size-Hint", true, "4")
	checkHeader(t, p.header, "X-Archive-Queue-Derive", false, "")
}

func TestAppendUploadsWithoutCreatingOrRewritingMetadata(t *testing.T) {
	item := testItem(t, map[string]string{
		"segment-0001.mp4": "one",
		"segment-0002.mp4": "two",
	}, "segment-0001.mp4", "segment-0002.mp4")
	fake := newFakeIA(t)
	c, rec := newTestClient(t, fake)
	if err := c.Append(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	puts := fake.recordedPuts()
	if len(puts) != 2 || len(rec.all()) != 0 {
		t.Fatalf("puts=%d retries=%v", len(puts), rec.all())
	}
	for i, put := range puts {
		checkHeader(t, put.header, "X-Amz-Auto-Make-Bucket", false, "")
		checkHeader(t, put.header, "X-Archive-Size-Hint", false, "")
		checkHeader(t, put.header, "X-Archive-Meta-Title", false, "")
		checkHeader(t, put.header, "X-Archive-Queue-Derive", i < len(puts)-1, "0")
	}
	empty := domain.Item{Identifier: item.Identifier}
	if err := c.Append(context.Background(), empty); err == nil {
		t.Fatal("empty append accepted")
	}
}

// TestAppendNeverReplacesOtherContent checks that nothing at all is sent when
// one of the files would replace different or unknown content.
func TestAppendNeverReplacesOtherContent(t *testing.T) {
	size := fmt.Sprint(len("one"))
	for _, tt := range []struct {
		name string
		doc  string
		want error
	}{
		{"other size", filesDoc([3]string{"b.mp4", "99", ""}), domain.ErrRemoteFileDiffers},
		{"other checksum", filesDoc([3]string{"b.mp4", size, md5hex("other")}), domain.ErrRemoteFileDiffers},
		{"checksum not known yet", filesDoc([3]string{"b.mp4", size, ""}), ErrNotVerified},
		{"listing unavailable", `{"error":"unavailable"}`, errAny},
	} {
		t.Run(tt.name, func(t *testing.T) {
			item := testItem(t, map[string]string{"a.mp4": "one", "b.mp4": "one"}, "a.mp4", "b.mp4")
			fake := newFakeIA(t)
			fake.setItem(item.Identifier, tt.doc)
			c, _ := newTestClient(t, fake)
			err := c.Append(t.Context(), item)
			if err == nil || (tt.want != errAny && !errors.Is(err, tt.want)) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			if n := len(fake.recordedPuts()); n != 0 {
				t.Errorf("sent %d files", n)
			}
		})
	}
}

// TestAppendSkipsFilesAlreadyThere checks that a repeated append, for example
// after a crash, sends only what is missing and still queues the derive.
func TestAppendSkipsFilesAlreadyThere(t *testing.T) {
	item := testItem(t, map[string]string{"a.mp4": "one", "b.mp4": "two"}, "a.mp4", "b.mp4")
	fake := newFakeIA(t)
	fake.setItem(item.Identifier, filesDoc([3]string{"b.mp4", "3", md5hex("two")}))
	c, _ := newTestClient(t, fake)
	if err := c.Append(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	puts := fake.recordedPuts()
	if len(puts) != 1 || !strings.HasSuffix(puts[0].path, "/a.mp4") {
		t.Fatalf("puts = %+v, want only a.mp4", puts)
	}
	checkHeader(t, puts[0].header, "X-Archive-Queue-Derive", false, "")
}

func TestUploadRetries(t *testing.T) {
	tests := []struct {
		name       string
		fail       func(w http.ResponseWriter)
		failTimes  int
		wantErr    error
		wantPuts   int
		wantSleeps int
		refused    bool
	}{
		{name: "503 SlowDown with Retry-After", fail: func(w http.ResponseWriter) {
			w.Header().Set("Retry-After", "7")
			slowDown(w)
		}, failTimes: 2, wantPuts: 2, wantSleeps: 2},
		{name: "429", fail: status(http.StatusTooManyRequests), failTimes: 1, wantPuts: 2, wantSleeps: 1},
		{name: "500 until give up", fail: status(500), failTimes: 99, wantErr: errAny, wantSleeps: 3},
		{name: "400 is not retried", fail: status(400), failTimes: 99, wantErr: errAny},
		{name: "invalid access key", fail: s3Error(403, "InvalidAccessKeyId", "The access key "+testAccess+" does not exist"), failTimes: 99, wantErr: ErrAuth},
		{name: "bad signature", fail: s3Error(403, "SignatureDoesNotMatch", "check your secret "+testSecret), failTimes: 99, wantErr: ErrAuth},
		{name: "access denied is not an auth error", fail: s3Error(403, "AccessDenied", "not your bucket"), failTimes: 99, wantErr: errAny, refused: true},
		{name: "403 that is not from S3", fail: status(403), failTimes: 99, wantErr: errAny},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := testItem(t, map[string]string{"a.webm": "video", "a.info.json": "{}"}, "a.webm", "a.info.json")
			fake := newFakeIA(t)
			fake.putHook = func(w http.ResponseWriter, r *http.Request, attempt int) bool {
				if strings.HasSuffix(r.URL.Path, ".webm") && attempt <= tt.failTimes {
					tt.fail(w)
					return true
				}
				return false
			}
			c, rec := newTestClient(t, fake)
			err := c.Upload(context.Background(), item)
			if tt.wantErr != nil {
				checkUploadError(t, err, tt.wantErr, tt.refused)
			} else if err != nil {
				t.Fatal(err)
			}
			if got := len(fake.recordedPuts()); got != tt.wantPuts {
				t.Errorf("stored %d files, want %d", got, tt.wantPuts)
			}
			if got := len(rec.all()); got != tt.wantSleeps {
				t.Errorf("slept %d times, want %d", got, tt.wantSleeps)
			}
			for _, p := range fake.recordedPuts() {
				if strings.HasSuffix(p.path, ".webm") && string(p.body) != "video" {
					t.Errorf("retried body = %q", p.body)
				}
			}
		})
	}
}

// checkUploadError verifies the class of a failed upload. refused means that
// the archive denied access although the keys are good.
func checkUploadError(t *testing.T, err, want error, refused bool) {
	t.Helper()
	if err == nil || (want != errAny && !errors.Is(err, want)) {
		t.Fatalf("err = %v, want %v", err, want)
	}
	assertNoSecret(t, err.Error())
	if errors.Is(err, ErrAuth) != (want == ErrAuth) {
		t.Errorf("ErrAuth classification wrong: %v", err)
	}
	if errors.Is(err, domain.ErrArchiveKeys) != (want == ErrAuth) {
		t.Errorf("rejected keys not visible to the core: %v", err)
	}
	if errors.Is(err, domain.ErrArchiveAccess) != (want == ErrAuth || refused) {
		t.Errorf("permanent refusal classification wrong: %v", err)
	}
}

func TestUploadChargesRetriesAndGrowthBeforeSending(t *testing.T) {
	denied := errors.New("budget unavailable")
	for _, tt := range []struct {
		name        string
		accounted   int64
		denyAt      int
		wantCharges string
		wantTries   int
	}{
		{"retry accepted", 5, 0, "[5]", 2},
		{"retry denied", 5, 1, "[5]", 1},
		{"growth and retry", 2, 0, "[3 5]", 2},
		{"growth denied", 2, 1, "[3]", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
			item.Files[0].Size = tt.accounted
			fake := newFakeIA(t)
			fake.putHook = func(w http.ResponseWriter, r *http.Request, attempt int) bool {
				if attempt == 1 {
					// Only what the refused attempt read is charged again. Refusing before
					// the file has arrived would leave that amount to chance.
					_, _ = io.Copy(io.Discard, r.Body)
					slowDown(w)
					return true
				}
				return false
			}
			c, _ := newTestClient(t, fake)
			var charges []int64
			err := c.UploadWithRetryCharge(t.Context(), item, func(_ context.Context, n int64) error {
				charges = append(charges, n)
				if len(charges) == tt.denyAt {
					return denied
				}
				return nil
			})
			if (tt.denyAt != 0 && !errors.Is(err, denied)) || (tt.denyAt == 0 && err != nil) {
				t.Fatalf("upload error = %v", err)
			}
			fake.mu.Lock()
			tries := fake.attempts["/"+item.Identifier+"/a.webm"]
			fake.mu.Unlock()
			if fmt.Sprint(charges) != tt.wantCharges || tries != tt.wantTries {
				t.Fatalf("charges=%v attempts=%d, want %s/%d", charges, tries, tt.wantCharges, tt.wantTries)
			}
		})
	}
}

func s3Error(code int, s3code, msg string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(code)
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message><Resource>x</Resource></Error>`, s3code, msg)
	}
}

func TestUploadValidation(t *testing.T) {
	good := func(t *testing.T) domain.Item { return testItem(t, map[string]string{"a.mp4": "x"}, "a.mp4") }
	tests := []struct {
		name   string
		mutate func(*domain.Item)
		creds  Credentials
	}{
		{name: "no identifier", mutate: func(i *domain.Item) { i.Identifier = "" }},
		{name: "identifier with slash", mutate: func(i *domain.Item) { i.Identifier = "a/b" }},
		{name: "dot identifier", mutate: func(i *domain.Item) { i.Identifier = "." }},
		{name: "dot-dot identifier", mutate: func(i *domain.Item) { i.Identifier = ".." }},
		{name: "no files", mutate: func(i *domain.Item) { i.Files = nil }},
		{name: "empty file name", mutate: func(i *domain.Item) { i.Files[0].Name = "" }},
		{name: "absolute file name", mutate: func(i *domain.Item) { i.Files[0].Name = "/etc/x" }},
		{name: "dot-dot file name", mutate: func(i *domain.Item) { i.Files[0].Name = "a/../../x" }},
		{name: "dot file segment", mutate: func(i *domain.Item) { i.Files[0].Name = "a/./x" }},
		{name: "empty file segment", mutate: func(i *domain.Item) { i.Files[0].Name = "a//x" }},
		{name: "trailing slash", mutate: func(i *domain.Item) { i.Files[0].Name = "a/" }},
		{name: "missing local file", mutate: func(i *domain.Item) { i.Files[0].Path = filepath.Join(t.TempDir(), "gone") }},
		{name: "directory instead of file", mutate: func(i *domain.Item) { i.Files[0].Path = t.TempDir() }},
		{name: "no credentials", creds: Credentials{}},
		{name: "metadata key with space", mutate: func(i *domain.Item) { i.Metadata["bad key"] = []string{"v"} }},
		{name: "metadata key with colon", mutate: func(i *domain.Item) { i.Metadata["a:b"] = []string{"v"} }},
		{name: "empty metadata key", mutate: func(i *domain.Item) { i.Metadata[""] = []string{"v"} }},
		{name: "non-ASCII metadata key", mutate: func(i *domain.Item) { i.Metadata["tïtle"] = []string{"v"} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := good(t)
			if tt.mutate != nil {
				tt.mutate(&item)
			}
			fake := newFakeIA(t)
			c, rec := newTestClient(t, fake)
			if tt.mutate == nil {
				c.UseCredentials(tt.creds)
			}
			if err := c.Upload(context.Background(), item); err == nil {
				t.Fatal("want error")
			}
			if n := len(fake.recordedPuts()); n != 0 {
				t.Errorf("%d files uploaded despite invalid input", n)
			}
			if s := rec.all(); len(s) != 0 {
				t.Errorf("invalid input was retried: sleeps = %v", s)
			}
		})
	}
}

func TestUploadAndAppendRejectDuplicateNames(t *testing.T) {
	for _, mode := range []string{"upload", "append"} {
		t.Run(mode, func(t *testing.T) {
			item := testItem(t, map[string]string{"a.mp4": "x"}, "a.mp4", "a.mp4")
			fake := newFakeIA(t)
			c, _ := newTestClient(t, fake)
			var err error
			if mode == "upload" {
				err = c.Upload(t.Context(), item)
			} else {
				err = c.Append(t.Context(), item)
			}
			if err == nil {
				t.Error("want duplicate file name error")
			}
			if got := len(fake.recordedPuts()); got != 0 {
				t.Errorf("PUTs = %d, want 0", got)
			}
		})
	}
}

func TestAppendRejectsAmbiguousPath(t *testing.T) {
	item := testItem(t, map[string]string{"a/./b.mp4": "x"}, "a/./b.mp4")
	fake := newFakeIA(t)
	c, _ := newTestClient(t, fake)
	if err := c.Append(t.Context(), item); err == nil {
		t.Fatal("want ambiguous path error")
	}
	if got := len(fake.recordedPuts()); got != 0 {
		t.Errorf("PUTs = %d, want 0", got)
	}
}

func TestUploadRejectsRedirectToGET(t *testing.T) {
	item := testItem(t, map[string]string{"a.mp4": "x"}, "a.mp4")
	fake := newFakeIA(t)
	fake.putHook = func(w http.ResponseWriter, _ *http.Request, _ int) bool {
		w.Header().Set("Location", "/metadata/elsewhere")
		w.WriteHeader(http.StatusFound)
		return true
	}
	c, _ := newTestClient(t, fake)
	err := c.Upload(context.Background(), item)
	if err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("err = %v, want redirect error", err)
	}
}

func TestUploadCancelled(t *testing.T) {
	item := testItem(t, map[string]string{"a.mp4": "x"}, "a.mp4")
	c, _ := newTestClient(t, newFakeIA(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Upload(ctx, item); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

func TestQuote(t *testing.T) {
	tests := []struct{ in, safe, want string }{
		{"abc-_.~XYZ019", "", "abc-_.~XYZ019"},
		{"a b/c", "/", "a%20b/c"},
		{"a b/c", "", "a%20b%2Fc"},
		{"ü✓", "", "%C3%BC%E2%9C%93"},
		{"(x)<br>&%", "", "%28x%29%3Cbr%3E%26%25"},
	}
	for _, tt := range tests {
		if got := quote(tt.in, tt.safe); got != tt.want {
			t.Errorf("quote(%q, %q) = %q, want %q", tt.in, tt.safe, got, tt.want)
		}
	}
}

func TestMetaHeaderValue(t *testing.T) {
	tests := []struct{ in, want string }{
		{"plain", "plain"},
		{"opensource_movies", "opensource_movies"},
		{"two words", "uri(two%20words)"},
		{"tab\there", "uri(tab%09here)"},
		{"ctl\x01", "uri(ctl%01)"},
		{"del\x7f", "uri(del%7F)"},
		{"árvíztűrő", "uri(%C3%A1rv%C3%ADzt%C5%B1r%C5%91)"},
		{"https://www.youtube.com/watch?v=x", "https://www.youtube.com/watch?v=x"},
	}
	for _, tt := range tests {
		if got := metaHeaderValue(tt.in); got != tt.want {
			t.Errorf("metaHeaderValue(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestMetadataHeaders(t *testing.T) {
	h := metadataHeaders(domain.Metadata{"a_b": {"x"}, "many": {"1", "2", "3"}})
	want := map[string]string{
		"X-Archive-Meta-A--B":   "x",
		"X-Archive-Meta01-Many": "1",
		"X-Archive-Meta02-Many": "2",
		"X-Archive-Meta03-Many": "3",
	}
	if len(h) != len(want) {
		t.Errorf("headers = %v", h)
	}
	for k, v := range want {
		if h.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, h.Get(k), v)
		}
	}
}

// TestMetadataHeadersDoNotDependOnMapOrder covers keys that differ only in a
// way the archive ignores.
func TestMetadataHeadersDoNotDependOnMapOrder(t *testing.T) {
	want := http.Header{
		"X-Archive-Meta-Title":        {"Mine"},
		"X-Archive-Meta01-Collection": {"b"},
		"X-Archive-Meta02-Collection": {"c"},
		"X-Archive-Meta-External--Id": {"typed"},
	}
	for range 200 {
		got := metadataHeaders(domain.Metadata{
			"title": {"generated"}, "Title": {"Mine"},
			"collection": {"a"}, "Collection": {"b", "c"},
			"external_id": {"generated"}, "external--id": {"typed"},
		})
		if !maps.EqualFunc(got, want, slices.Equal) {
			t.Fatalf("headers = %v, want %v", got, want)
		}
	}
}
