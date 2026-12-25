package comments

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

var all = domain.CommentOptions{Mode: domain.CommentsAll}

func clean(t *testing.T, input string, limits domain.CommentOptions) (lines string, sum Summary, err error) {
	t.Helper()
	var out strings.Builder
	sum, err = Clean(&out, strings.NewReader(input), limits)
	if got := strings.Count(out.String(), "\n"); got != sum.Count || int64(out.Len()) != sum.Bytes {
		t.Fatalf("summary %+v does not describe %d lines, %d bytes", sum, got, out.Len())
	}
	return out.String(), sum, err
}

func list(count int) string {
	parts := make([]string, count)
	for i := range parts {
		parts[i] = fmt.Sprintf(`{"id":"c%d","text":"t%d","parent":"root"}`, i, i)
	}
	return `{"comments": [` + strings.Join(parts, ", ") + fmt.Sprintf(`], "comment_count": %d}`, count)
}

func TestCleanKeepsCommentsLikeYtDlp(t *testing.T) {
	lines, sum, err := clean(t, `{"comments":[{"id":"a","text":"it <is> & \"203.0.113.9\"\n😀","like_count":null,`+
		`"timestamp":1700000000,"__x":1}],"comment_count":1}`+"\n", all)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"a","text":"it <is> & \"203.0.113.9\"\n😀","timestamp":1700000000}` + "\n"
	if lines != want {
		t.Fatalf("lines = %s\nwant %s", lines, want)
	}
	if !sum.Offered || !sum.Finished || sum.Cut != domain.CutNone || sum.Count != 1 {
		t.Fatalf("summary = %+v", sum)
	}
}

// The caller must know which video the comments belong to, also when a limit
// ends the reading.
func TestCleanTellsWhoseCommentsTheyAre(t *testing.T) {
	input := `{"id":"video","extractor":"youtube",` + strings.TrimPrefix(list(3), "{")
	for _, limit := range []int{0, 1} {
		if _, sum, err := clean(t, input, domain.CommentOptions{Mode: domain.CommentsAll, Limit: limit}); err != nil ||
			sum.ID != "video" || sum.Extractor != "youtube" {
			t.Errorf("limit %d: %+v, %v", limit, sum, err)
		}
	}
	if _, sum, err := clean(t, `{"id":7,"extractor":null,"comments":[]}`, all); err != nil || sum.ID != "" || sum.Extractor != "" {
		t.Errorf("unexpected types: %+v, %v", sum, err)
	}
}

func TestCleanMeasuresTheLongestThread(t *testing.T) {
	thread := func(id string, replies int) string {
		text := `{"id":"` + id + `","parent":"root"}`
		for i := range replies {
			text += fmt.Sprintf(`,{"id":"%s.%d","parent":"%s"}`, id, i, id)
		}
		return text
	}
	_, sum, err := clean(t, `{"comments":[{"id":"x","parent":"x"},`+thread("a", 2)+","+thread("b", 4)+
		`,{"id":"b.9.1","parent":"b.9"},`+thread("c", 0)+","+thread("d", 1)+"]}", all)
	if err != nil || sum.LongestThread != 5 {
		t.Fatalf("summary = %+v, %v", sum, err)
	}
}

func TestCleanStopsAtTheLimits(t *testing.T) {
	_, sum, err := clean(t, list(10), domain.CommentOptions{Mode: domain.CommentsAll, Limit: 4})
	if err != nil || sum.Count != 4 || sum.Cut != domain.CutLimit {
		t.Fatalf("summary = %+v, %v", sum, err)
	}
	_, sum, err = clean(t, list(4), domain.CommentOptions{Mode: domain.CommentsAll, Limit: 4})
	if err != nil || sum.Count != 4 || sum.Cut != domain.CutNone || !sum.Finished {
		t.Fatalf("a list that just fits: %+v, %v", sum, err)
	}
	size := int64(len(`{"id":"c0","parent":"root","text":"t0"}` + "\n"))
	_, sum, err = clean(t, list(10), domain.CommentOptions{Mode: domain.CommentsAll, MaxBytes: 3*size + 1})
	if err != nil || sum.Count != 3 || sum.Cut != domain.CutSize || sum.Bytes != 3*size {
		t.Fatalf("summary = %+v, %v", sum, err)
	}
}

func TestCleanWithoutCommentSection(t *testing.T) {
	for _, input := range []string{`{}`, `{"comments": null}`, `{"comments":null,"comment_count":null}`, `{"other":[1,{"a":2}]}`} {
		if _, sum, err := clean(t, input, all); err != nil || sum.Offered || sum.Finished {
			t.Errorf("%s: %+v, %v", input, sum, err)
		}
	}
	if _, sum, err := clean(t, `{"comments": [], "comment_count": 0}`, all); err != nil || !sum.Offered || !sum.Finished {
		t.Errorf("empty section: %+v, %v", sum, err)
	}
	// An interrupted run writes no comment_count.
	if _, sum, err := clean(t, `{"comments": [{"id":"a"}]}`, all); err != nil || sum.Count != 1 || sum.Finished {
		t.Errorf("interrupted: %+v, %v", sum, err)
	}
}

func TestCleanSurvivesMalformedInput(t *testing.T) {
	good := `{"comments": [{"id":"a","text":"x"}, `
	tests := map[string]struct {
		input string
		kept  int
		fails bool
	}{
		"empty":              {"", 0, true},
		"not JSON":           {"<html>", 0, true},
		"a list":             {"[]", 0, true},
		"a number":           {"7", 0, true},
		"comments an object": {`{"comments": {"id":"a"}}`, 0, true},
		"cut off":            {good + `{"id":"b","te`, 1, true},
		"cut off after one":  {strings.TrimSuffix(good, ", "), 1, true},
		"other elements":     {good + `7, null, "x", [1], {"id":"b"}]}`, 2, false},
		"endless string":     {good + `{"text":"` + strings.Repeat("a", 3*maxCommentBytes), 1, true},
		"endless key":        {`{"` + strings.Repeat("a", 3*maxCommentBytes), 0, true},
		"endless space":      {good + strings.Repeat(" ", 3*maxCommentBytes), 1, true},
		"deep nesting":       {good + strings.Repeat("[", 20_000), 1, true},
		"lone surrogate":     {good + `{"text":"a\ud83db"}], "comment_count": 2}`, 2, false},
		"invalid UTF-8":      {good + "{\"text\":\"a\xff\"}]}", 2, false},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			lines, sum, err := clean(t, test.input, all)
			if sum.Count != test.kept || (err != nil) != test.fails {
				t.Fatalf("kept %d, error %v", sum.Count, err)
			}
			if err != nil && !errors.Is(err, domain.ErrInvalidInfo) {
				t.Fatalf("error %v is not ErrInvalidInfo", err)
			}
			for line := range strings.Lines(lines) {
				if !json.Valid([]byte(line)) {
					t.Fatalf("invalid line %q", line)
				}
			}
		})
	}
}

func TestCleanReportsReadAndWriteErrors(t *testing.T) {
	broken := errors.New("disk error")
	if _, err := Clean(io.Discard, iotest.ErrReader(broken), all); err == nil {
		t.Error("a read error was ignored")
	}
	if _, err := Clean(failingWriter{broken}, strings.NewReader(list(2)), all); !errors.Is(err, broken) {
		t.Errorf("write error = %v", err)
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func merge(t *testing.T, info, lines string, report domain.CommentsReport) map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := Merge(&out, []byte(info), strings.NewReader(lines), report); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("merged document is invalid: %v\n%s", err, out.String())
	}
	return doc
}

func TestMergeWritesYtDlpsFields(t *testing.T) {
	info := `{"comment_count":1200,"id":"a","view_count":12345678901234567890,"comments":["old"]}`
	lines := `{"id":"x"}` + "\n" + `{"id":"y"}` + "\n"
	doc := merge(t, info, lines, domain.CommentsReport{Count: 2, Total: 2})
	if doc["comment_count"] != 2.0 || len(doc["comments"].([]any)) != 2 || doc["id"] != "a" {
		t.Fatalf("document = %v", doc)
	}
	doc = merge(t, info, lines, domain.CommentsReport{Count: 2, Total: 1200, Cut: domain.CutLimit})
	if doc["comment_count"] != 1200.0 || len(doc["comments"].([]any)) != 2 {
		t.Fatalf("a cut list must keep the announced number: %v", doc)
	}
	doc = merge(t, info, lines, domain.CommentsReport{Count: 2, Total: 1, Cut: domain.CutStopped})
	if _, there := doc["comment_count"]; there {
		t.Fatalf("a wrong number stays: %v", doc)
	}
	if doc := merge(t, `{}`, "", domain.CommentsReport{}); len(doc["comments"].([]any)) != 0 || doc["comment_count"] != 0.0 {
		t.Fatalf("empty list = %v", doc)
	}
	var out bytes.Buffer
	if err := Merge(&out, []byte(info), strings.NewReader(lines), domain.CommentsReport{Count: 2}); err != nil ||
		!strings.Contains(out.String(), `"view_count":12345678901234567890`) {
		t.Fatalf("other fields changed: %s, %v", out.String(), err)
	}
	// Lines longer than the buffer of the reader.
	long := `{"text":"` + strings.Repeat("é", 10_000) + `"}` + "\n"
	if doc := merge(t, info, long+long, domain.CommentsReport{Count: 2}); len(doc["comments"].([]any)) != 2 {
		t.Fatal("long lines are broken")
	}
}

func TestMergeReportsErrors(t *testing.T) {
	broken := errors.New("disk error")
	for _, info := range []string{"", "[]", "null", "{"} {
		if err := Merge(io.Discard, []byte(info), strings.NewReader(""), domain.CommentsReport{}); !errors.Is(err, domain.ErrInvalidInfo) {
			t.Errorf("%q: %v", info, err)
		}
	}
	if err := Merge(io.Discard, []byte(`{}`), iotest.ErrReader(broken), domain.CommentsReport{}); !errors.Is(err, broken) {
		t.Errorf("read error = %v", err)
	}
	if err := Merge(failingWriter{broken}, []byte(`{}`), strings.NewReader(""), domain.CommentsReport{}); !errors.Is(err, broken) {
		t.Errorf("write error = %v", err)
	}
	if err := Merge(failingWriter{broken}, []byte(`{}`), strings.NewReader(strings.Repeat("x", 100_000)), domain.CommentsReport{}); !errors.Is(err, broken) {
		t.Errorf("write error in the list = %v", err)
	}
}

func render(t *testing.T, page Page, lines string) string {
	t.Helper()
	var out strings.Builder
	if err := page.Write(&out, strings.NewReader(lines)); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestPageShowsThreads(t *testing.T) {
	lines, _, err := clean(t, `{"comments":[
		{"id":"a","parent":"root","author":"@one","text":"first\nline","_time_text":"2 years ago","like_count":1200,"is_pinned":true,"author_is_uploader":true},
		{"id":"a.1","parent":"a","author":"@two","text":"reply","timestamp":1700000000},
		{"id":"a.2","parent":"a.1","author":"@three","text":"deeper"},
		{"id":"b","parent":"root","author":"@four","text":"second","timestamp":"soon","like_count":"many"},
		{"id":"c","parent":"root","author":"@five","text":"third","like_count":1}]}`, all)
	if err != nil {
		t.Fatal(err)
	}
	html := render(t, Page{Title: "Tom & Jerry", Source: "https://example.org/watch", Mode: domain.CommentsAll,
		Report:    domain.CommentsReport{Count: 4, Total: 90, Cut: domain.CutStopped},
		FetchedAt: time.Date(2026, 12, 23, 12, 0, 0, 0, time.FixedZone("CET", 3600))}, lines)
	for _, want := range []string{
		"<title>Tom &amp; Jerry — comments</title>", "4 of about 90 comments; fetching them ended early.",
		"Fetched 2026-12-23 11:00 UTC", "first\nline", "2 years ago", "1200 likes", "1 like<", "[pinned]", "[uploader]",
		`<li class="r1"><bdi><strong>@two</strong></bdi> <small><bdi>2023-11-14</bdi></small>`,
		`<li class="r2"><bdi><strong>@three`, `<li><bdi><strong>@four</strong></bdi><p class="text" dir="auto">second</p>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

// Nothing a viewer writes may become markup, script, style or a request.
func TestPageEscapesEverything(t *testing.T) {
	attacks := []string{
		`<script>alert(1)</script>`, `"><img src=x onerror=alert(1)>`, `</p></li></ol><iframe src=//evil.example>`,
		`{{.Title}}`, `</style><style>@import url(//evil.example)</style>`, `javascript:alert(1)`,
		`<!--`, `&lt;script&gt;`, "\u202egnirts\u202c", "شكرا 👨‍👩‍👧‍👦 e\u0301", "\x00\x1b[31m", `<svg/onload=alert(1)>`,
	}
	var lines strings.Builder
	for _, attack := range attacks {
		for _, field := range []string{"text", "author", "_time_text", "id", "parent"} {
			line, err := json.Marshal(map[string]any{field: attack})
			if err != nil {
				t.Fatal(err)
			}
			lines.Write(append(line, '\n'))
		}
	}
	html := render(t, Page{Title: strings.Join(attacks, ""), Source: attacks[1]}, lines.String())
	lower := strings.ToLower(html)
	for _, forbidden := range []string{"<script", "<img", "<iframe", "<svg", "<link", "<a ", "<!--", "src=\"", "href=", "\x00"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("page contains %q", forbidden)
		}
	}
	if strings.Count(lower, "<style") != 1 || styleSheet(html) != styleSheet(render(t, Page{}, "")) {
		t.Error("the style sheet can be changed")
	}
	if !strings.Contains(html, `content="default-src 'none'; style-src 'unsafe-inline'"`) {
		t.Error("the page has no content security policy")
	}
	for _, kept := range []string{"\u202egnirts\u202c", "شكرا 👨‍👩‍👧‍👦 e\u0301", "&lt;script&gt;alert(1)&lt;/script&gt;"} {
		if !strings.Contains(html, kept) {
			t.Errorf("page lost %q", kept)
		}
	}
}

func styleSheet(html string) string {
	_, rest, _ := strings.Cut(html, "<style>")
	sheet, _, _ := strings.Cut(rest, "</style>")
	return sheet
}

func TestPageReportsErrors(t *testing.T) {
	if err := (Page{}).Write(io.Discard, strings.NewReader("{\n")); !errors.Is(err, domain.ErrInvalidInfo) {
		t.Errorf("invalid line: %v", err)
	}
	broken := errors.New("disk error")
	if err := (Page{}).Write(failingWriter{broken}, strings.NewReader("")); !errors.Is(err, broken) {
		t.Errorf("write error: %v", err)
	}
}

func TestSentence(t *testing.T) {
	tests := []struct {
		report domain.CommentsReport
		mode   domain.CommentMode
		want   string
	}{
		{domain.CommentsReport{Count: 1}, domain.CommentsAll, "1 comment."},
		{domain.CommentsReport{Count: 107, Total: 109}, domain.CommentsAll, "107 comments."},
		{domain.CommentsReport{Count: 500, Total: 12345, Cut: domain.CutLimit}, domain.CommentsTop,
			"500 of about 12345 comments; the archive was set to keep no more than that; a selection by relevance, with a few replies each."},
		{domain.CommentsReport{Count: 5, Cut: domain.CutSize}, domain.CommentsAll, "5 comments; the archive was set to keep no larger list."},
		{domain.CommentsReport{Count: 80, Total: 100, Cut: domain.CutSelection}, domain.CommentsTop,
			"80 of about 100 comments; a selection by relevance, with a few replies each."},
		{domain.CommentsReport{Count: 80, Total: 100, Cut: domain.CutRoom}, domain.CommentsAll,
			"80 of about 100 comments; there was no room for more."},
		{domain.CommentsReport{Count: 3, Total: 4000, Cut: domain.CutFewer}, domain.CommentsTop,
			"3 of about 4000 comments; the page sent no more than that."},
	}
	for _, test := range tests {
		if got := Sentence(test.report, test.mode); got != test.want {
			t.Errorf("Sentence(%+v) = %q, want %q", test.report, got, test.want)
		}
	}
}

// endless returns a document of about size bytes without holding it in memory.
func endless(size int64) io.Reader {
	comment := `{"id":"x","parent":"root","author":"@someone","text":"` + strings.Repeat("árvíztűrő 😀 ", 40) + `"}`
	count := size/int64(len(comment)+1) + 1
	parts := []io.Reader{strings.NewReader(`{"comments":[` + comment)}
	next := strings.NewReader("," + comment)
	return io.MultiReader(append(parts, &repeater{part: next, left: count}, strings.NewReader(`]}`))...)
}

type repeater struct {
	part *strings.Reader
	left int64
}

func (r *repeater) Read(p []byte) (int, error) {
	if r.part.Len() == 0 {
		if r.left--; r.left <= 0 {
			return 0, io.EOF
		}
		_, _ = r.part.Seek(0, io.SeekStart)
	}
	return r.part.Read(p)
}

// peakReader measures the live heap while it is read.
type peakReader struct {
	r    io.Reader
	n    int
	peak uint64
}

func (r *peakReader) Read(p []byte) (int, error) {
	if r.n++; r.n%2000 == 0 {
		var stats runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&stats)
		r.peak = max(r.peak, stats.HeapAlloc)
	}
	return r.r.Read(p)
}

func TestLargeDocumentsNeedLittleMemory(t *testing.T) {
	const size = 50 << 20
	const allowed = 16 << 20
	limits := domain.CommentOptions{Mode: domain.CommentsAll, Limit: 10 * domain.MaxComments, MaxBytes: 2 * size}
	var start runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&start)

	written := &countingWriter{}
	in := &peakReader{r: endless(size)}
	sum, err := Clean(written, in, limits)
	if err != nil || written.n < size || sum.Bytes != written.n {
		t.Fatalf("cleaned %d bytes, %+v, %v", written.n, sum, err)
	}
	if in.peak > start.HeapAlloc+allowed {
		t.Errorf("Clean needs %d bytes", in.peak-start.HeapAlloc)
	}

	line := `{"id":"x","text":"` + strings.Repeat("a", 990) + `"}` + "\n"
	for name, write := range map[string]func(io.Writer, io.Reader) error{
		"Merge": func(w io.Writer, r io.Reader) error {
			return Merge(w, []byte(`{"id":"a"}`), r, domain.CommentsReport{Count: 1})
		},
		"Page": func(w io.Writer, r io.Reader) error { return Page{Title: "x"}.Write(w, r) },
	} {
		in := &peakReader{r: &repeater{part: strings.NewReader(line), left: size / int64(len(line))}}
		written := &countingWriter{}
		if err := write(written, in); err != nil || written.n < size*9/10 {
			t.Fatalf("%s wrote %d bytes: %v", name, written.n, err)
		}
		if in.peak > start.HeapAlloc+allowed {
			t.Errorf("%s needs %d bytes", name, in.peak-start.HeapAlloc)
		}
	}
}

type countingWriter struct{ n int64 }

func (w *countingWriter) Write(p []byte) (int, error) {
	w.n += int64(len(p))
	return len(p), nil
}

func FuzzClean(f *testing.F) {
	for _, seed := range []string{list(3), `{"comments": null}`, `{"comments":[{"text":"\ud83d","timestamp":1e99}]}`, `{"comments":[[{}]]}`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		var lines bytes.Buffer
		sum, _ := Clean(&lines, strings.NewReader(input), domain.CommentOptions{Mode: domain.CommentsAll, Limit: 50, MaxBytes: 10_000})
		if sum.Count > 50 || sum.Bytes > 10_000 {
			t.Fatalf("limits exceeded: %+v", sum)
		}
		var merged bytes.Buffer
		if err := Merge(&merged, []byte(`{"id":"a"}`), bytes.NewReader(lines.Bytes()), domain.CommentsReport{Count: sum.Count}); err != nil || !json.Valid(merged.Bytes()) {
			t.Fatalf("merge of %q: %v", input, err)
		}
		if err := (Page{Title: input}).Write(io.Discard, bytes.NewReader(lines.Bytes())); err != nil {
			t.Fatalf("page of %q: %v", input, err)
		}
	})
}
