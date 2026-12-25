package ytdlp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// feedServer is the media server of a stream. Every request for the playlist
// gives the next text; the last one repeats.
type feedServer struct {
	*httptest.Server
	mu       sync.Mutex
	texts    []string
	segments map[string]feedAnswer
	asked    []string
	agents   []string
}

type feedAnswer struct {
	data   []byte
	status []int // of the next answers; 200 when empty
}

func newFeedServer(t *testing.T, texts ...string) *feedServer {
	t.Helper()
	s := &feedServer{texts: texts, segments: map[string]feedAnswer{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		name := strings.TrimPrefix(r.URL.Path, "/")
		s.asked, s.agents = append(s.asked, name), append(s.agents, r.UserAgent())
		if name == "list.m3u8" {
			text := s.texts[0]
			if len(s.texts) > 1 {
				s.texts = s.texts[1:]
			}
			if status, isStatus := strings.CutPrefix(text, "status "); isStatus {
				code := 0
				_, _ = fmt.Sscan(status, &code)
				w.WriteHeader(code)
				return
			}
			_, _ = io.WriteString(w, text)
			return
		}
		answer, found := s.segments[name]
		if !found {
			http.NotFound(w, r)
			return
		}
		if len(answer.status) > 0 {
			code := answer.status[0]
			answer.status = answer.status[1:]
			s.segments[name] = answer
			if code != http.StatusOK {
				w.WriteHeader(code)
				return
			}
		}
		_, _ = w.Write(answer.data)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *feedServer) count(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(slices.DeleteFunc(slices.Clone(s.asked), func(asked string) bool { return asked != name }))
}

// list writes a playlist. "3" is a segment, "3a" one with advertising.
func (s *feedServer) list(ended bool, names ...string) string {
	var text strings.Builder
	first := 0
	if len(names) > 0 {
		_, _ = fmt.Sscan(strings.TrimSuffix(names[0], "a"), &first)
	}
	fmt.Fprintf(&text, "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:%d\n", first)
	for _, name := range names {
		title := "live"
		if strings.HasSuffix(name, "a") {
			title = "Amazon"
		}
		fmt.Fprintf(&text, "#EXTINF:2.0,%s\n%s.ts\n", title, name)
	}
	if ended {
		text.WriteString("#EXT-X-ENDLIST\n")
	}
	return text.String()
}

// serve adds segments that begin at 1000 seconds + 2 for each number. shift moves
// the clock.
func (s *feedServer) serve(shift float64, numbers ...int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, number := range numbers {
		at := 1000 + 2*float64(number) + shift
		s.segments[fmt.Sprintf("%d.ts", number)] = feedAnswer{data: transportStream(at, at)}
	}
}

func upTo(count int) []int {
	numbers := make([]int, count)
	for i := range numbers {
		numbers[i] = i
	}
	return numbers
}

// feedBench runs only the source of a round.
type feedBench struct {
	t   *testing.T
	rec *liveRecorder
	out bytes.Buffer
}

func newFeedBench(t *testing.T) *feedBench {
	t.Helper()
	ledger, _, warning := openLiveLedger(t.TempDir(), twitchStream)
	if warning != nil {
		t.Fatal(warning)
	}
	limits := quickLimits()
	limits.stale = 300 * time.Millisecond
	return &feedBench{t: t, rec: &liveRecorder{
		ledger: ledger, limits: limits, log: slog.New(slog.DiscardHandler),
		request: ports.LiveRecordRequest{ID: twitchStream, Info: domain.Info{Extractor: "twitch:stream"}},
	}}
}

// round reads the playlist once, like the source of one ffmpeg. It returns the
// times of the segments that ffmpeg got.
func (b *feedBench) round(address string) (got []float64, feed *liveFeed, skipped bool) {
	b.t.Helper()
	plan := livePlan{live: true, formats: []liveFormat{{
		ID: twitchFormat, Protocol: "m3u8_native", Address: address, Headers: map[string]string{"User-Agent": "Test/1"},
	}}}
	feed = b.rec.openFeed(b.t.Context(), plan)
	if feed == nil {
		return nil, nil, false
	}
	source := &liveSource{rec: b.rec, gate: &liveGate{ledger: b.rec.ledger, limit: -1}, feed: feed}
	b.out.Reset()
	if err := source.fromPlaylist(b.t.Context(), &b.out); err != nil {
		b.t.Fatal(err)
	}
	size := len(transportStream(1, 1))
	for data := b.out.Bytes(); len(data) >= size; data = data[size:] {
		at, _ := firstTime(data[:size])
		got = append(got, math.Round(at*10)/10)
	}
	return got, feed, source.notes.skipped.Load()
}

// firstTimes are the times of the first segments of serve.
func firstTimes(count int) []float64 {
	list := make([]float64, count)
	for i := range list {
		list[i] = 1000 + 2*float64(i)
	}
	return list
}

func TestFeedHandsOverEverySegmentOnce(t *testing.T) {
	s := newFeedServer(t)
	s.serve(0, upTo(8)...)
	s.texts = []string{
		s.list(false, "0", "1", "2"), s.list(false, "0", "1", "2"), s.list(false, "2", "3", "4", "5"), "status 503", s.list(true, "4", "5", "6", "7"),
	}
	b := newFeedBench(t)
	got, feed, skipped := b.round(s.URL + "/list.m3u8")
	if !slices.Equal(got, firstTimes(8)) || skipped || feed.again || len(feed.takeGaps()) > 0 {
		t.Errorf("got %v, skipped %v", got, skipped)
	}
	for _, name := range []string{"0.ts", "2.ts", "5.ts"} {
		if s.count(name) != 1 {
			t.Errorf("%s was fetched %d times", name, s.count(name))
		}
	}
	if start, ok := feed.startsAt(); !ok || start.media != 0 {
		t.Errorf("start %+v", start)
	}
	if slices.ContainsFunc(s.agents, func(agent string) bool { return agent != "Test/1" }) {
		t.Errorf("user agents %q", s.agents)
	}
}

func TestFeedLeavesOutAdvertising(t *testing.T) {
	for name, tc := range map[string]struct {
		names []string
		shift float64 // of what comes after the advertising
		want  []float64
		gaps  []recordingGap
		start string
	}{
		"in the middle": {[]string{"0", "1", "2a", "3a", "4", "5"}, 0, []float64{1000, 1002, 1008, 1010},
			[]recordingGap{{At: 4, Length: 4, Reason: "advertising"}}, "missing"},
		"at the beginning":     {[]string{"0a", "1a", "2", "3"}, 0, []float64{1004, 1006}, nil, "advertising"},
		"at the end":           {[]string{"0", "1", "2a"}, 0, []float64{1000, 1002}, nil, "missing"},
		"the stream waited":    {[]string{"0", "1", "2a", "3a", "4", "5"}, -4, []float64{1000, 1002, 1004, 1006}, nil, "missing"},
		"nothing but this one": {[]string{"0a", "1a"}, 0, nil, nil, ""},
	} {
		s := newFeedServer(t, "")
		s.serve(0, 0, 1, 2, 3)
		s.serve(tc.shift, 4, 5)
		s.texts = []string{s.list(true, tc.names...)}
		got, feed, skipped := newFeedBench(t).round(s.URL + "/list.m3u8")
		if gaps := feed.takeGaps(); !slices.Equal(got, tc.want) || skipped || feed.again || !slices.Equal(gaps, tc.gaps) {
			t.Errorf("%s: %v, gaps %+v, lost %v", name, got, gaps, skipped)
		}
		if start, _ := feed.startsAt(); start.reason != tc.start {
			t.Errorf("%s: start %+v", name, start)
		}
		for _, name := range tc.names {
			if strings.HasSuffix(name, "a") && s.count(name+".ts") > 0 {
				t.Errorf("advertising was fetched")
			}
		}
	}
}

// The stream may begin a new clock after advertising. Then it is known what was
// left out.
func TestFeedKnowsANewClockAfterAdvertising(t *testing.T) {
	s := newFeedServer(t)
	s.serve(0, 0, 1)
	s.serve(-900, 4, 5)
	s.texts = []string{s.list(true, "0", "1", "2a", "3a", "4", "5")}
	b := newFeedBench(t)
	first, feed, _ := b.round(s.URL + "/list.m3u8")
	if !slices.Equal(first, []float64{1000, 1002}) || !feed.again || b.rec.ledger.snapshot().AdsUnknown {
		t.Errorf("got %v, again %v", first, feed.again)
	}
	second, feed, _ := b.round(s.URL + "/list.m3u8")
	if start, _ := feed.startsAt(); !slices.Equal(second, []float64{108, 110}) || start.reason != "advertising" {
		t.Errorf("got %v from %+v", second, start)
	}
}

func TestMediaBegan(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		date time.Time
		want time.Time
	}{
		"told by the playlist": {now.Add(-20 * time.Second), now.Add(-20 * time.Second)},
		"not told":             {time.Time{}, now},
		"a clock that is off":  {now.Add(-time.Hour), now},
	} {
		rec := &liveRecorder{feed: &liveFeed{}}
		rec.feed.setStart(feedStart{date: tc.date})
		if got, dated := rec.mediaBegan(); got.Sub(tc.want).Abs() > 5*time.Second || dated == tc.want.Equal(now) {
			t.Errorf("%s: %s (%v), want %s", name, got, dated, tc.want)
		}
	}
	if got, dated := (&liveRecorder{}).mediaBegan(); got.Sub(now).Abs() > 5*time.Second || dated {
		t.Errorf("without a playlist: %s", got)
	}
}

func TestFeedNotesLostSegments(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(*feedServer)
		want    []float64
		gaps    []recordingGap
		lost    bool
	}{
		"deleted": {func(s *feedServer) { delete(s.segments, "2.ts") }, []float64{1000, 1002, 1006, 1008},
			[]recordingGap{{At: 4, Length: 2, Reason: "missing"}}, true},
		"refused once": {func(s *feedServer) {
			s.segments["2.ts"] = feedAnswer{data: s.segments["2.ts"].data, status: []int{404}}
		}, firstTimes(5), nil, false},
		"server trouble": {func(s *feedServer) {
			s.segments["2.ts"] = feedAnswer{data: s.segments["2.ts"].data, status: []int{500, 502, 503}}
		}, firstTimes(5), nil, false},
		"we were too slow": {func(s *feedServer) {
			s.texts = []string{s.list(false, "0", "1"), s.list(true, "4")}
		}, []float64{1000, 1002, 1008}, []recordingGap{{At: 4, Length: 4, Reason: "missing"}}, true},
		"lost beside advertising": {func(s *feedServer) {
			s.texts = []string{s.list(true, "0", "1", "2a", "3", "4")}
			delete(s.segments, "3.ts")
		}, []float64{1000, 1002, 1008}, []recordingGap{{At: 4, Length: 4, Reason: "missing"}}, true},
	} {
		s := newFeedServer(t)
		s.serve(0, upTo(5)...)
		s.texts = []string{s.list(true, "0", "1", "2", "3", "4")}
		tc.prepare(s)
		got, feed, lost := newFeedBench(t).round(s.URL + "/list.m3u8")
		if gaps := feed.takeGaps(); !slices.Equal(got, tc.want) || lost != tc.lost || !slices.Equal(gaps, tc.gaps) {
			t.Errorf("%s: %v, gaps %+v, lost %v", name, got, gaps, lost)
		}
	}
}

// The encoder of the streamer starts again, and with it the clock.
func TestFeedBeginsAnewWithANewClock(t *testing.T) {
	s := newFeedServer(t)
	s.serve(0, 0, 1)
	s.serve(-900, 2, 3)
	s.texts = []string{s.list(true, "0", "1", "2", "3")}
	b := newFeedBench(t)
	address := s.URL + "/list.m3u8"
	got, feed, _ := b.round(address)
	if !slices.Equal(got, []float64{1000, 1002}) || !feed.again || !b.rec.ledger.snapshot().AdsUnknown {
		t.Fatalf("got %v, again %v, state %+v", got, feed.again, b.rec.ledger.snapshot())
	}
	began := time.Now().Add(-10 * time.Second).UTC()
	if err := b.rec.ledger.update(func(s *liveState) {
		s.Started, s.FromNow, s.End, s.Origin = true, true, 4, began
	}); err != nil {
		t.Fatal(err)
	}
	got, second, _ := b.round(address)
	if second != feed || !slices.Equal(got, []float64{104, 106}) || second.again {
		t.Errorf("the same playlist did not go on: %v", got)
	}
	// The new clock tells nothing about the gap, so the wall clock does.
	if start, ok := second.startsAt(); !ok || math.Abs(start.media-10) > 1 {
		t.Errorf("start %+v, want about 10", start)
	}
	if s.count("list.m3u8") != 1 {
		t.Errorf("read %d times; a new address may begin with advertising", s.count("list.m3u8"))
	}
}

// After an interruption a new playlist shows segments that are recorded already.
func TestFeedGoesOnWhereItStopped(t *testing.T) {
	first, second := newFeedServer(t), newFeedServer(t)
	for _, s := range []*feedServer{first, second} {
		s.serve(0, upTo(12)...)
	}
	first.texts = []string{first.list(false, "0", "1", "2", "3"), "status 404"}
	b := newFeedBench(t)
	if got, _, _ := b.round(first.URL + "/list.m3u8"); !slices.Equal(got, firstTimes(4)) {
		t.Fatalf("got %v", got)
	}
	if err := b.rec.ledger.update(func(s *liveState) { s.Started, s.FromNow, s.End, s.Origin = true, true, 8, time.Now() }); err != nil {
		t.Fatal(err)
	}
	second.texts = []string{second.list(true, "2", "3", "4", "5")}
	got, feed, lost := b.round(second.URL + "/list.m3u8")
	if start, _ := feed.startsAt(); !slices.Equal(got, []float64{1008, 1010}) || lost || start.media != 8 {
		t.Errorf("got %v from %+v, lost %v; want no repetition and no gap", got, start, lost)
	}
	if err := b.rec.ledger.update(func(s *liveState) { s.End = 12 }); err != nil {
		t.Fatal(err)
	}
	third := newFeedServer(t)
	third.serve(0, upTo(12)...)
	third.texts = []string{third.list(true, "9", "10")}
	got, feed, _ = b.round(third.URL + "/list.m3u8")
	if start, _ := feed.startsAt(); !slices.Equal(got, []float64{1018, 1020}) || start.media != 18 {
		t.Errorf("got %v from %+v; the clock of the stream tells that 6 seconds are missing", got, start)
	}
}

// The site may give the same address again. It is read anew then.
func TestFeedReadsTheSameAddressAgain(t *testing.T) {
	s := newFeedServer(t)
	s.serve(0, upTo(6)...)
	s.texts = []string{s.list(true, "0", "1"), s.list(true, "2", "3")}
	b := newFeedBench(t)
	address := s.URL + "/list.m3u8"
	first, _, _ := b.round(address)
	second, _, _ := b.round(address)
	if !slices.Equal(first, []float64{1000, 1002}) || !slices.Equal(second, []float64{1004, 1006}) {
		t.Errorf("got %v, then %v", first, second)
	}
}

// dated puts the time of the first segment into a playlist.
func dated(list string, first time.Time) string {
	head, rest, _ := strings.Cut(list, "#EXTINF")
	return head + "#EXT-X-PROGRAM-DATE-TIME:" + first.UTC().Format("2006-01-02T15:04:05.000Z") + "\n#EXTINF" + rest
}

// After a restart of the program nobody knows the clock of the stream any more. The
// dates in the playlist tell what the recording has already.
func TestFeedGoesOnByTheDatesAfterARestart(t *testing.T) {
	began := time.Now().Add(-20 * time.Second)
	at := func(number int) time.Time { return began.Add(time.Duration(2*number) * time.Second) }
	all := func(first, end int) []string {
		var names []string
		for number := first; number < end; number++ {
			names = append(names, fmt.Sprint(number))
		}
		return names
	}
	for name, tc := range map[string]struct {
		first int     // in the playlist, which goes up to segment 9
		end   float64 // of what is recorded
		dated bool    // the recording began with a date
		got   []float64
		media float64
	}{
		"nothing is lost":            {first: 0, end: 8, dated: true, got: []float64{1008, 1010, 1012, 1014, 1016, 1018}, media: 8},
		"half of a segment":          {first: 0, end: 7, dated: true, got: []float64{1006, 1008, 1010, 1012, 1014, 1016, 1018}, media: 7},
		"some are gone":              {first: 6, end: 8, dated: true, got: []float64{1012, 1014, 1016, 1018}, media: 12},
		"everything is there":        {first: 0, end: 20, dated: true, got: nil},
		"the recording has no dates": {first: 0, end: 8, got: []float64{1014, 1016, 1018}, media: 20},
	} {
		t.Run(name, func(t *testing.T) {
			s := newFeedServer(t)
			s.serve(0, upTo(10)...)
			s.texts = []string{dated(s.list(true, all(tc.first, 10)...), at(tc.first))}
			b := newFeedBench(t)
			if err := b.rec.ledger.update(func(s *liveState) {
				s.Started, s.FromNow, s.Dated, s.End, s.Origin = true, true, tc.dated, tc.end, began
			}); err != nil {
				t.Fatal(err)
			}
			got, feed, _ := b.round(s.URL + "/list.m3u8")
			start, _ := feed.startsAt()
			if !slices.Equal(got, tc.got) || math.Abs(start.media-tc.media) > 1 {
				t.Errorf("got %v from second %.1f, want %v from %.1f", got, start.media, tc.got, tc.media)
			}
		})
	}
}

func TestFeedBeginsNearTheEndAfterARestart(t *testing.T) {
	s := newFeedServer(t)
	s.serve(0, upTo(12)...)
	s.texts = []string{s.list(true, "0", "1", "2", "3", "4", "5", "6", "7")}
	b := newFeedBench(t)
	if err := b.rec.ledger.update(func(s *liveState) { s.Started, s.FromNow, s.End, s.Origin = true, true, 60, time.Now() }); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := b.round(s.URL + "/list.m3u8"); !slices.Equal(got, []float64{1010, 1012, 1014}) {
		t.Errorf("got %v", got)
	}
}

func TestFeedEnds(t *testing.T) {
	for name, texts := range map[string][]string{
		"deleted": {"0", "status 404"}, "refused": {"0", "status 403"}, "nothing new": {"0"}, "no answer": {"0", "status 500"},
	} {
		s := newFeedServer(t)
		s.serve(0, 0)
		for i, text := range texts {
			if text == "0" {
				texts[i] = s.list(false, "0")
			}
		}
		s.texts = texts
		began := time.Now()
		if got, _, _ := newFeedBench(t).round(s.URL + "/list.m3u8"); !slices.Equal(got, []float64{1000}) || time.Since(began) > 20*time.Second {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestFeedLeavesOtherFormsToYtDlp(t *testing.T) {
	s := newFeedServer(t)
	s.texts = []string{"#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:2,\n0.mp4\n"}
	b := newFeedBench(t)
	if _, feed, _ := b.round(s.URL + "/list.m3u8"); feed != nil || !b.rec.noFeed {
		t.Error("a playlist of MP4 was read")
	}
	// The form may also change later, or the segments may be something else.
	for name, second := range map[string]string{"the list": "<html>", "a segment": ""} {
		s := newFeedServer(t)
		s.serve(0, 0)
		s.segments["1.ts"] = feedAnswer{data: []byte("<html>")}
		s.texts = []string{s.list(false, "0"), second}
		if second == "" {
			s.texts[1] = s.list(false, "0", "1")
		}
		b := newFeedBench(t)
		if got, _, _ := b.round(s.URL + "/list.m3u8"); !slices.Equal(got, []float64{1000}) || !b.rec.noFeed {
			t.Errorf("%s: got %v, no feed %v", name, got, b.rec.noFeed)
		}
	}
	for name, change := range map[string]func(*liveRecorder, *livePlan){
		"another site":         func(r *liveRecorder, _ *livePlan) { r.request.Info.Extractor = "youtube" },
		"a past broadcast":     func(r *liveRecorder, _ *livePlan) { r.request.Info.Extractor = "twitch:vod" },
		"two formats":          func(_ *liveRecorder, p *livePlan) { p.formats = append(p.formats, p.formats[0]) },
		"no address":           func(_ *liveRecorder, p *livePlan) { p.formats[0].Address = "" },
		"an odd address":       func(_ *liveRecorder, p *livePlan) { p.formats[0].Address = "file:///etc/passwd" },
		"an unsupported proxy": func(r *liveRecorder, _ *livePlan) { r.request.Fetch.Proxy = "socks4://127.0.0.1:1" },
	} {
		b := newFeedBench(t)
		plan := livePlan{live: true, formats: []liveFormat{{Address: "http://127.0.0.1:9/x.m3u8"}}}
		change(b.rec, &plan)
		if b.rec.openFeed(t.Context(), plan) != nil {
			t.Errorf("%s: the recorder read the playlist itself", name)
		}
	}
}

// The address holds an access token, and the proxy may have a password.
func TestFeedUsesTheProxyAndKeepsSecrets(t *testing.T) {
	var asked []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Host+" "+r.Header.Get("Cookie"))
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	format := liveFormat{Address: "http://media.invalid/token-s3cret/list.m3u8"}
	feed, err := newLiveFeed(format, domain.FetchOptions{Proxy: strings.Replace(proxy.URL, "http://", "http://user:pa55@", 1), CookiesFile: "cookies.txt"}, quickLimits())
	if err != nil {
		t.Fatal(err)
	}
	err = feed.load(t.Context())
	if err == nil || strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "pa55") {
		t.Errorf("error %v", err)
	}
	if !slices.Equal(asked, []string{"media.invalid "}) {
		t.Errorf("the proxy was asked for %q", asked)
	}
	proxy.Close()
	if err := feed.load(t.Context()); err == nil || strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "pa55") {
		t.Errorf("without a proxy: %v", err)
	}
}

func TestFeedStopsAtOnce(t *testing.T) {
	s := newFeedServer(t)
	s.serve(0, 0)
	s.texts = []string{s.list(false, "0")}
	b := newFeedBench(t)
	b.rec.limits.stale = time.Hour
	feed := b.rec.openFeed(t.Context(), livePlan{live: true, formats: []liveFormat{{Address: s.URL + "/list.m3u8"}}})
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	source := &liveSource{rec: b.rec, gate: &liveGate{ledger: b.rec.ledger, limit: -1}, feed: feed}
	if err := source.fromPlaylist(ctx, &b.out); !errors.Is(err, context.Canceled) {
		t.Errorf("error %v", err)
	}
}
