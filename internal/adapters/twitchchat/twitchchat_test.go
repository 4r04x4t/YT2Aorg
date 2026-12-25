package twitchchat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestHandles(t *testing.T) {
	for name, test := range map[string]struct {
		info domain.Info
		want bool
	}{
		"past broadcast":    {domain.Info{Extractor: "twitch:vod", LiveStatus: "was_live"}, true},
		"highlight":         {domain.Info{Extractor: "twitch:vod"}, true},
		"just over":         {domain.Info{Extractor: "twitch:vod", LiveStatus: "post_live"}, true},
		"running broadcast": {domain.Info{Extractor: "twitch:vod", LiveStatus: "is_live"}, false},
		"stream":            {domain.Info{Extractor: "twitch:stream", LiveStatus: "is_live"}, false},
		"clip":              {domain.Info{Extractor: "twitch:clips"}, false},
		"another site":      {domain.Info{Extractor: "youtube", LiveStatus: "was_live"}, false},
	} {
		if got := Handles(test.info); got != test.want {
			t.Errorf("%s: %t", name, got)
		}
	}
}

// A long broadcast: every line arrives exactly as it was sent, in order, one
// request after another, and in little memory.
func TestLongChat(t *testing.T) {
	const messages, allowed = 20_000, 20 << 20
	s := newSite(t, evenly(messages, 5))
	var got string
	var err error
	request := ports.ChatReplayRequest{Info: videoInfo(), Dir: t.TempDir()}
	var path string
	peak := heapPeak(func() { path, err = s.fetcher().ChatReplay(t.Context(), request) })
	if err != nil {
		t.Fatal(err)
	}
	got = readChat(t, request.Dir, path)
	sameChat(t, got, s.lines(0, messages))
	pages := (messages + sitePage - 1) / sitePage
	if len(s.queries) != pages || len(s.waits) != pages-1 || slices.ContainsFunc(s.waits, func(d time.Duration) bool { return d != 150*time.Millisecond }) {
		t.Errorf("%d requests with %d pauses, want %d with 150 ms between two", len(s.queries), len(s.waits), pages)
	}
	if peak > allowed {
		t.Errorf("%d messages need %d MB", messages, peak>>20)
	}
	t.Logf("%d messages, %d requests, %.1f MB file, heap grew by %.1f MB", messages, len(s.queries), float64(len(got))/1e6, float64(peak)/1e6)
	for _, secret := range []string{"REQUEST-NUMBER", clientID, "Authorization"} {
		if strings.Contains(got, secret) {
			t.Errorf("the file holds %q", secret)
		}
	}
	if info, statErr := os.Stat(path); runtime.GOOS != "windows" && (statErr != nil || info.Mode().Perm() != 0o600) {
		t.Errorf("file mode %v, %v", info.Mode(), statErr)
	}
}

// heapPeak returns by how much the live heap grew at most while work ran.
func heapPeak(work func()) uint64 {
	live := func() uint64 {
		var stats runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&stats)
		return stats.HeapAlloc
	}
	before, peak := live(), uint64(0)
	ended, sampled := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(sampled)
		for {
			peak = max(peak, live())
			select {
			case <-ended:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	work()
	close(ended)
	<-sampled
	return peak - min(peak, before)
}

// The requests have the form that the real site answered on 2026-12-23.
func TestRequest(t *testing.T) {
	s := newSite(t, evenly(100, 1))
	if _, err := s.fetch(t, nil); err != nil {
		t.Fatal(err)
	}
	if len(s.queries) != 2 || *s.queries[0].Variables.Second != 0 || *s.queries[1].Variables.Cursor != "c58" {
		t.Fatalf("queries = %+v", s.queries)
	}
	for i, q := range s.queries {
		header := s.headers[i]
		if q.Operation != "VideoCommentsByOffsetOrCursor" || q.Variables.Video != "2960555530" || q.Query != "" ||
			q.Extensions.Persisted.Version != 1 || q.Extensions.Persisted.Hash != "b70a3591ff0f4e0313d126c6a1502d79a1c02baebb288227c582044aa76adf6a" {
			t.Errorf("query %d = %+v", i, q)
		}
		if header.Get("Client-ID") != "ue6666qo983tsx6so1t0vnawi233wa" || header.Get("Content-Type") != "text/plain;charset=UTF-8" ||
			header.Get("Authorization") != "" || header.Get("Cookie") != "" {
			t.Errorf("headers = %v", header)
		}
	}
}

// The answers of the real site, with invented content.
func TestRealAnswers(t *testing.T) {
	read := func(name string) *answer {
		data, err := os.ReadFile(filepath.Join("testdata", name)) // #nosec G304 -- file of this test
		if err != nil {
			t.Fatal(err)
		}
		return &answer{body: string(data)}
	}
	s := newSite(t, nil)
	s.instead = func(n int, _ query) *answer {
		if n == 1 {
			return read("page.json")
		}
		return &answer{body: pageOf(nil, false)}
	}
	got, err := s.fetch(t, nil)
	if err != nil || strings.Count(got, "\n") != 3 || *s.queries[1].Variables.Cursor != "invented-cursor-19" {
		t.Fatalf("%d lines, %v, queries %+v", strings.Count(got, "\n"), err, s.queries)
	}
	messages, err := livechat.Parse([]byte(got))
	if err != nil || len(messages) != 3 || messages[2].Offset != 671*time.Second || messages[2].Text != "invented-text-24" {
		t.Errorf("messages = %+v, %v", messages, err)
	}
	s = newSite(t, nil)
	s.instead = func(int, query) *answer { return read("missing_video.json") }
	if got, err := s.fetch(t, nil); !errors.Is(err, ErrGone) || got != "" {
		t.Errorf("missing video: %q, %v", got, err)
	}
}

// Nobody wrote anything. That is no error.
func TestEmptyChat(t *testing.T) {
	s := newSite(t, nil)
	request := ports.ChatReplayRequest{Info: videoInfo(), Dir: t.TempDir()}
	path, err := s.fetcher().ChatReplay(t.Context(), request)
	if err != nil || path == "" || readChat(t, request.Dir, path) != "" {
		t.Errorf("path %q, %v", path, err)
	}
}

func TestOnlyVideosWithANumber(t *testing.T) {
	s := newSite(t, nil)
	for _, id := range []string{"", "v", "examplestreamer", `v1","x":"`} {
		if got, err := s.fetch(t, func(r *ports.ChatReplayRequest) {
			r.Info.ID = id
			if err := os.MkdirAll(r.Dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}); err == nil || got != "" {
			t.Errorf("%q: %q, %v", id, got, err)
		}
	}
	if len(s.queries) != 0 {
		t.Errorf("%d requests", len(s.queries))
	}
}

// Twitch refuses cursors now and then. The seconds lead on from the same place,
// whatever a page adds before the second it was asked for.
func TestCursorRefused(t *testing.T) {
	const messages = 400
	seconds := evenly(messages, 7)
	for i := messages / 2; i < messages; i++ {
		seconds[i] += 90 // a quiet time
	}
	for _, early := range []int{0, 1, 14, 58} {
		for _, from := range []int{2, 5} {
			t.Run(fmt.Sprintf("early %d from %d", early, from), func(t *testing.T) {
				s := newSite(t, seconds)
				s.early = early
				s.instead = func(n int, q query) *answer {
					if n >= from && q.Variables.Cursor != nil {
						return errorOf("failed integrity check")
					}
					return nil
				}
				got, err := s.fetch(t, nil)
				if err != nil {
					t.Fatal(err)
				}
				sameChat(t, got, s.lines(0, messages))
				if refused := len(slices.DeleteFunc(slices.Clone(s.queries), func(q query) bool { return q.Variables.Cursor == nil })); refused != from-1 {
					t.Errorf("%d requests with a cursor, want %d", refused, from-1)
				}
			})
		}
	}
}

// Without cursors, the messages of one second can only be reached as far as one
// page goes. What comes after that second is still fetched.
func TestFullSecond(t *testing.T) {
	seconds := slices.Concat(evenly(100, 5), slices.Repeat([]int{20}, 150), []int{21, 21, 25, 30})
	for early, lost := range map[int]int{0: 91, 14: 91} {
		s := newSite(t, seconds)
		s.early = early
		s.instead = func(_ int, q query) *answer {
			if q.Variables.Cursor != nil {
				return errorOf("failed integrity check")
			}
			return nil
		}
		got, err := s.fetch(t, nil)
		if !errors.Is(err, ErrGap) {
			t.Errorf("early %d: err = %v", early, err)
		}
		if lines := strings.Count(got, "\n"); lines < len(seconds)-lost || lines >= len(seconds) {
			t.Errorf("early %d: %d of %d lines", early, lines, len(seconds))
		}
		if !strings.HasSuffix(got, s.lines(250, 254)) || !strings.HasPrefix(got, s.lines(0, 100+sitePage-early)) {
			t.Errorf("early %d: what is not in the full second is missing", early)
		}
		if unique := slices.Compact(slices.Sorted(strings.SplitSeq(strings.TrimSuffix(got, "\n"), "\n"))); len(unique) != strings.Count(got, "\n") {
			t.Errorf("early %d: %d lines, %d different ones", early, strings.Count(got, "\n"), len(unique))
		}
	}
}

func seconds(values ...int) []time.Duration {
	var all []time.Duration
	for _, value := range values {
		all = append(all, time.Duration(value)*time.Second)
	}
	return all
}

// between answers the requests from first to last like this.
func between(first, last int, a *answer) func(int, query) *answer {
	return func(n int, _ query) *answer {
		if n >= first && n <= last {
			return a
		}
		return nil
	}
}

func TestTroubleWithTheSite(t *testing.T) {
	const messages, always = 300, 1 << 30
	limited := func(after string) *answer {
		return &answer{status: http.StatusTooManyRequests, header: map[string]string{"Retry-After": after}, body: "slow down"}
	}
	all := messages
	// until are the pauses of someone who asks again until half an hour has passed.
	until := func(first ...int) []time.Duration {
		waits, sum := seconds(first...), time.Duration(0)
		for _, wait := range waits {
			sum += wait
		}
		for ; sum < defaultPatience; sum += longestPause {
			waits = append(waits, longestPause)
		}
		return waits
	}
	outage := until(1, 2, 4, 8, 16, 32)
	tests := map[string]struct {
		instead func(n int, q query) *answer
		lines   int // how many messages arrive
		err     error
		waits   []time.Duration
	}{
		"asked to wait": {between(2, 3, limited("7")), all, nil, seconds(7, 7)},
		"asked to wait, then again later": {func(n int, _ query) *answer {
			if n == 2 || n == 4 || n == 6 || n == 8 {
				return limited("1")
			}
			return nil
		}, all, nil, seconds(1, 1, 1, 1)},
		"asked to wait too often":    {between(2, always, limited("60")), sitePage, ErrBusy, until()},
		"asked to wait at once":      {between(1, always, limited("60")), 0, ErrBusy, until()},
		"asked to wait, no end":      {between(2, always, limited("")), sitePage, ErrBusy, seconds(30, 60, 120, 240, 480, 600, 600)},
		"asked to wait very long":    {between(2, 2, limited("86400")), all, nil, seconds(600)},
		"asked to wait, no time":     {between(2, 2, limited("")), all, nil, seconds(30)},
		"asked to wait, nonsense":    {between(2, 2, limited("-5")), all, nil, seconds(30)},
		"broken for a while":         {between(3, 7, &answer{status: http.StatusServiceUnavailable}), all, nil, seconds(1, 2, 4, 8, 16)},
		"broken for longer":          {between(3, 10, &answer{status: http.StatusServiceUnavailable}), all, nil, seconds(1, 2, 4, 8, 16, 32, 60, 60)},
		"broken":                     {between(3, always, &answer{status: http.StatusBadGateway}), 2 * sitePage, domain.ErrIncompleteDownload, outage},
		"broken from the beginning":  {between(1, always, &answer{status: http.StatusInternalServerError}), 0, domain.ErrIncompleteDownload, outage},
		"half an answer":             {between(2, 2, &answer{body: `[{"data":{"video":{"comments":{"edges":[{"cur`}), all, nil, seconds(1)},
		"no JSON":                    {between(2, always, &answer{body: "<html>"}), sitePage, domain.ErrIncompleteDownload, seconds(1, 2, 4, 8, 16)},
		"empty list":                 {between(2, 2, &answer{body: "[]"}), all, nil, seconds(1)},
		"nothing in it":              {between(2, 2, &answer{body: `[{"data":{}}]`}), all, nil, seconds(1)},
		"no data":                    {between(2, 2, &answer{body: `[{"data":null}]`}), all, nil, seconds(1)},
		"service timeout":            {between(2, 2, errorOf("service timeout")), all, nil, seconds(1)},
		"service error":              {between(2, always, errorOf("service error")), sitePage, domain.ErrIncompleteDownload, outage},
		"video missing for a moment": {between(1, 1, &answer{body: `[{"data":{"video":null}}]`}), all, nil, seconds(1)},
		"video deleted meanwhile":    {between(3, always, &answer{body: `[{"data":{"video":null}}]`}), 2 * sitePage, ErrGone, seconds(1, 2, 4, 8, 16)},
		"refused":                    {between(1, always, errorOf("failed integrity check")), 0, ErrRefused, nil},
		"forbidden":                  {between(1, always, &answer{status: http.StatusForbidden}), 0, ErrRefused, nil},
		"refused in the middle":      {between(3, always, errorOf("not today")), 2 * sitePage, ErrRefused, nil},
		"no chat in the answer":      {between(1, always, &answer{body: `[{"data":{"video":{"id":"1","comments":null}}}]`}), 0, ErrRefused, seconds(1, 2, 4, 8, 16)},
		"too large":                  {between(2, always, &answer{body: pageOf([]string{`{"node":{"id":"x","text":"` + strings.Repeat("x", maxAnswer) + `"}}`}, true)}), sitePage, domain.ErrIncompleteDownload, nil},
		"an error object": {between(1, always, &answer{status: http.StatusBadRequest, body: `{"error":"Bad Request","status":400,"message":"no"}`}),
			0, ErrRefused, nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, evenly(messages, 3))
			s.instead = test.instead
			got, err := s.fetch(t, nil)
			if !errors.Is(err, test.err) || test.err == nil && err != nil {
				t.Errorf("err = %v, want %v", err, test.err)
			}
			sameChat(t, got, s.lines(0, test.lines))
			if waits := s.longWaits(); !slices.Equal(waits, test.waits) {
				t.Errorf("waits = %v, want %v", waits, test.waits)
			}
			if errors.Is(err, domain.ErrBotCheck) {
				t.Error("trouble with the chat pauses the whole site")
			}
		})
	}
}

func TestRetryAfterDate(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	for value, want := range map[string]time.Duration{
		"Wed, 23 Dec 2026 12:00:20 GMT": 20 * time.Second,
		"Wed, 23 Dec 2026 11:00:00 GMT": 0,
		"0":                             0,
		"60":                            time.Minute,
		"99999999999999999999":          0,
		"99999999999":                   maxRetryAfter,
	} {
		if got := retryAfter(value, now); got != want {
			t.Errorf("%q: %s, want %s", value, got, want)
		}
	}
}

// A lost connection is repeated, too, also in the middle of an answer.
func TestLostConnection(t *testing.T) {
	s := newSite(t, evenly(200, 3))
	s.instead = func(n int, _ query) *answer {
		if n == 2 {
			return &answer{header: map[string]string{"Content-Length": "5000"}, body: `[{"data"`}
		}
		if n == 3 {
			panic(http.ErrAbortHandler)
		}
		return nil
	}
	got, err := s.fetch(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	sameChat(t, got, s.lines(0, 200))
	if waits := s.longWaits(); !slices.Equal(waits, seconds(1, 2)) {
		t.Errorf("waits = %v", waits)
	}
	s.Close()
	if got, err := s.fetch(t, nil); !errors.Is(err, domain.ErrIncompleteDownload) || got != "" {
		t.Errorf("nobody answers: %q, %v", got, err)
	}
}

// One message with a field that Twitch cannot fill must not end the chat.
func TestAnswerWithOneBrokenField(t *testing.T) {
	s := newSite(t, evenly(200, 3))
	s.instead = func(_ int, q query) *answer {
		if q.Variables.Cursor == nil || *q.Variables.Cursor != "c58" {
			return nil
		}
		return &answer{body: strings.Replace(s.page(q), `[{"data"`, `[{"errors":[{"message":"service error","path":["video","comments","edges",3,"node","commenter"]}],"data"`, 1)}
	}
	got, err := s.fetch(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	sameChat(t, got, s.lines(0, 200))
}

// Nor must an entry without its message, or a message without its time: neither is
// a step back to the beginning.
func TestEntryWithoutAMessage(t *testing.T) {
	for name, odd := range map[string]string{
		"no message": `{"cursor":"c130","node":null}`,
		"no time":    `{"cursor":"c130","node":{"id":"m130","contentOffsetSeconds":null}}`,
	} {
		for _, refused := range []bool{false, true} {
			s := newSite(t, evenly(400, 1))
			s.early = 3
			s.instead = func(_ int, q query) *answer {
				if refused && q.Variables.Cursor != nil {
					return errorOf("failed integrity check")
				}
				return &answer{body: strings.Replace(s.page(q), edge(130, 130), odd, 1)}
			}
			got, err := s.fetch(t, nil)
			if err != nil {
				t.Errorf("%s, cursors refused %t: %v", name, refused, err)
			}
			sameChat(t, got, strings.Replace(s.lines(0, 400), edge(130, 130), odd, 1))
		}
	}
}

// The short form of a query stops working when Twitch changes its page. The text
// of the query is sent then, for every page that follows.
func TestUnknownShortQuery(t *testing.T) {
	s := newSite(t, evenly(200, 3))
	s.instead = func(_ int, q query) *answer {
		if q.Query == "" {
			return errorOf("PersistedQueryNotFound")
		}
		return nil
	}
	got, err := s.fetch(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	sameChat(t, got, s.lines(0, 200))
	if len(s.queries) != 5 {
		t.Errorf("%d requests, want one more than pages", len(s.queries))
	}
	for _, q := range s.queries[1:] {
		for _, field := range []string{"query VideoCommentsByOffsetOrCursor(", "contentOffsetSeconds", "displayName", "emoteID", "setID", "hasNextPage", "cursor"} {
			if !strings.Contains(q.Query, field) {
				t.Errorf("the query lacks %s", field)
			}
		}
		if strings.Count(q.Query, "{") != strings.Count(q.Query, "}") || q.Extensions.Persisted.Hash != "" {
			t.Errorf("query = %+v", q)
		}
	}
	s = newSite(t, evenly(200, 3))
	s.instead = between(1, 1<<30, errorOf("PersistedQueryNotFound"))
	if got, err := s.fetch(t, nil); !errors.Is(err, ErrRefused) || got != "" || len(s.queries) != 2 {
		t.Errorf("%d bytes, %v, %d requests", len(got), err, len(s.queries))
	}
}

// Whatever a site sends, the fetching ends.
func TestEndlessChats(t *testing.T) {
	const messages = 100
	unique := 0
	fresh := func(second int, cursor string) string {
		unique++
		return strings.Replace(edge(1_000+unique, second), fmt.Sprintf(`"c%d"`, 1_000+unique), `"`+cursor+`"`, 1)
	}
	tests := map[string]struct {
		instead func(s *fakeSite, n int, q query) *answer
		err     error
		least   int // lines
	}{
		"the same cursor": {func(_ *fakeSite, _ int, _ query) *answer {
			return &answer{body: pageOf([]string{fresh(5, "same")}, true)}
		},
			domain.ErrIncompleteDownload, 2},
		"two cursors in turn": {func(_ *fakeSite, n int, _ query) *answer {
			return &answer{body: pageOf([]string{fresh(5, fmt.Sprint("turn", n%2))}, true)}
		}, domain.ErrIncompleteDownload, 3},
		"the same page with new cursors": {func(_ *fakeSite, n int, _ query) *answer {
			return &answer{body: pageOf([]string{strings.Replace(edge(1, 5), `"c1"`, fmt.Sprintf(`"new%d"`, n), 1)}, true)}
		}, domain.ErrIncompleteDownload, 1},
		"empty pages": {func(_ *fakeSite, n int, _ query) *answer {
			if n == 1 {
				return nil
			}
			return &answer{body: pageOf(nil, true)}
		}, domain.ErrIncompleteDownload, sitePage},
		"the same page for every second": {func(_ *fakeSite, _ int, q query) *answer {
			if q.Variables.Cursor != nil {
				return errorOf("failed integrity check")
			}
			return &answer{body: pageOf([]string{edge(1, 5)}, true)}
		}, domain.ErrIncompleteDownload, 1},
		"back to the beginning": {func(_ *fakeSite, n int, _ query) *answer {
			if n == 2 {
				return &answer{body: pageOf([]string{fresh(100, "x"), fresh(41, "y"), fresh(39, "z")}, true)}
			}
			return nil
		}, domain.ErrIncompleteDownload, sitePage + 2},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, evenly(messages, 3))
			s.instead = func(n int, q query) *answer { return test.instead(s, n, q) }
			got, err := s.fetch(t, nil)
			if !errors.Is(err, test.err) || strings.Count(got, "\n") != test.least {
				t.Errorf("%d lines, want %d; %v", strings.Count(got, "\n"), test.least, err)
			}
			if len(s.queries) > maxIdlePages+5 {
				t.Errorf("%d requests", len(s.queries))
			}
		})
	}
}

// A page without messages in the middle is not the end.
func TestEmptyPageInTheMiddle(t *testing.T) {
	s := newSite(t, evenly(300, 3))
	s.early = 14
	s.instead = between(3, 3, &answer{body: pageOf(nil, true)})
	got, err := s.fetch(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	sameChat(t, got, s.lines(0, 300))
}

func TestTimeLimitKeepsThePart(t *testing.T) {
	s := newSite(t, evenly(1_000, 3))
	fetcher := New(Options{Endpoint: s.URL, Wait: func(ctx context.Context, _ time.Duration) error {
		<-ctx.Done()
		return ctx.Err()
	}})
	request := ports.ChatReplayRequest{Info: videoInfo(), Dir: t.TempDir(), Timeout: 300 * time.Millisecond}
	path, err := fetcher.ChatReplay(t.Context(), request)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "300ms") {
		t.Errorf("err = %v", err)
	}
	sameChat(t, readChat(t, request.Dir, path), s.lines(0, sitePage))
}

// Whoever stops the fetching learns the own reason, and the part stays.
// The time for the chat ends while Twitch is out of order. The error has to say so.
func TestTimeLimitDuringAnOutage(t *testing.T) {
	for name, test := range map[string]struct {
		answer *answer
		want   error
	}{
		"out of order": {&answer{status: http.StatusServiceUnavailable}, domain.ErrIncompleteDownload},
		"busy":         {&answer{status: http.StatusTooManyRequests}, ErrBusy},
	} {
		s := newSite(t, evenly(200, 3))
		s.instead = between(2, 1<<30, test.answer)
		request := ports.ChatReplayRequest{Info: videoInfo(), Dir: t.TempDir(), Timeout: 1500 * time.Millisecond}
		path, err := New(Options{Endpoint: s.URL}).ChatReplay(t.Context(), request)
		if !errors.Is(err, test.want) || errors.Is(err, context.DeadlineExceeded) || path == "" {
			t.Errorf("%s: %q, %v", name, path, err)
		}
	}
}

func TestStoppedFromOutside(t *testing.T) {
	s := newSite(t, evenly(1_000, 3))
	ctx, stop := context.WithCancelCause(t.Context())
	tooLarge := errors.New("too large")
	s.instead = func(n int, _ query) *answer {
		if n == 4 {
			stop(tooLarge)
		}
		return nil
	}
	request := ports.ChatReplayRequest{Info: videoInfo(), Dir: t.TempDir(), Timeout: time.Hour}
	path, err := s.fetcher().ChatReplay(ctx, request)
	if !errors.Is(err, tooLarge) {
		t.Errorf("err = %v", err)
	}
	got := readChat(t, request.Dir, path)
	if lines := strings.Count(got, "\n"); lines != 3*sitePage && lines != 4*sitePage {
		t.Errorf("%d lines", lines)
	}
	sameChat(t, got, s.lines(0, strings.Count(got, "\n")))
}

// A second fetch into the same directory goes on where the first one stopped,
// also after a line that was cut off.
func TestResume(t *testing.T) {
	const messages = 5_000
	for _, early := range []int{0, 14} {
		s := newSite(t, evenly(messages, 7))
		s.early = early
		s.instead = between(60, 1<<30, &answer{status: http.StatusForbidden})
		request := ports.ChatReplayRequest{Info: videoInfo(), Dir: t.TempDir()}
		path, err := s.fetcher().ChatReplay(t.Context(), request)
		if !errors.Is(err, ErrRefused) {
			t.Fatal(err)
		}
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0) // #nosec G304 -- file of this test
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.WriteString(edge(9_999, 9_999)[:200]); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		s.instead = nil
		first := len(s.queries)
		path, err = s.fetcher().ChatReplay(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		sameChat(t, readChat(t, request.Dir, path), s.lines(0, messages))
		if again := len(s.queries) - first; again > messages/sitePage-59+3 {
			t.Errorf("%d requests for the rest", again)
		}
	}
}

// Nothing new covers the line that was cut off here, so it has to be removed.
func TestResumeAtTheEnd(t *testing.T) {
	s := newSite(t, evenly(100, 7))
	request := ports.ChatReplayRequest{Info: videoInfo(), Dir: t.TempDir()}
	whole := s.lines(0, 100)
	if err := os.WriteFile(filepath.Join(request.Dir, chatFile), []byte(whole+edge(100, 20)[:200]), 0o600); err != nil {
		t.Fatal(err)
	}
	path, err := s.fetcher().ChatReplay(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	sameChat(t, readChat(t, request.Dir, path), whole)
	if len(s.queries) != 1 || *s.queries[0].Variables.Second != 14 {
		t.Errorf("queries = %+v", s.queries)
	}
}

func TestUnusableDirectory(t *testing.T) {
	s := newSite(t, nil)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if path, err := s.fetcher().ChatReplay(t.Context(), ports.ChatReplayRequest{Info: videoInfo(), Dir: file}); err == nil || path != "" {
		t.Errorf("%q, %v", path, err)
	}
	if len(s.queries) != 0 {
		t.Error("the site was asked although nothing can be saved")
	}
}

func TestDefaultPause(t *testing.T) {
	if err := pause(t.Context(), time.Millisecond); err != nil {
		t.Error(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if err := pause(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if f := New(Options{}); f.endpoint != "https://gql.twitch.tv/gql" || f.wait == nil {
		t.Errorf("fetcher = %+v", f)
	}
}
