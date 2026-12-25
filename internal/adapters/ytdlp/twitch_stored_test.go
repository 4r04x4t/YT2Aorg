package ytdlp

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestStoredPlaylist(t *testing.T) {
	for name, tc := range map[string]struct {
		text   string
		length time.Duration
		ended  bool
		fails  bool
	}{
		"finished":     {"#EXTM3U\n#EXT-X-PLAYLIST-TYPE:EVENT\n#EXTINF:10.000,\n0.ts\n#EXTINF:2.500,\n1-muted.ts\n#EXT-X-ENDLIST\n", 12500 * time.Millisecond, true, false},
		"growing":      {"#EXTM3U\r\n#EXTINF:10.000,\r\n0.ts\r\n", 10 * time.Second, false, false},
		"other pieces": {"#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:10,\n0.mp4\n#EXT-X-ENDLIST", 10 * time.Second, true, false},
		"nothing yet":  {"#EXTM3U\n", 0, false, false},
		"a page":       {"<html>", 0, false, true},
		"no number":    {"#EXTM3U\n#EXTINF:long,\n0.ts\n", 0, false, true},
	} {
		list, err := storedPlaylist(tc.text)
		if (err != nil) != tc.fails || list.Length != tc.length || list.Ended != tc.ended {
			t.Errorf("%s: %+v, %v", name, list, err)
		}
	}
}

func TestLengthOfAFile(t *testing.T) {
	const head = "Input #0, mov,mp4,m4a,3gp,3g2,mj2, from 'v1.mp4':\n  Metadata:\n    title           : Duration: 09:09:09.00, a title\n"
	for text, want := range map[string]time.Duration{
		head + "  Duration: 01:47:22.05, start: 0.000000, bitrate: 6187 kb/s\n  Stream #0:0": time.Hour + 47*time.Minute + 22*time.Second + 50*time.Millisecond,
		head + "  Duration: 123:00:00.00, start: 0":                                          123 * time.Hour,
		head + "  Duration: N/A, bitrate: N/A":                                               0,
		"v1.mp4: Invalid data found when processing input":                                   0,
	} {
		if got := lengthIn(text); got != want {
			t.Errorf("%s, want %s in\n%s", got, want, text)
		}
	}
	if _, err := New(Options{FFmpegBinary: "/does/not/exist"}).MediaLength(t.Context(), "v1.mp4"); !errors.Is(err, errFFmpegStart) {
		t.Errorf("without ffmpeg: %v", err)
	}
}

func TestPlaylistOfABroadcast(t *testing.T) {
	answers := []int{http.StatusBadGateway, http.StatusOK}
	asked := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(answers[min(asked, len(answers)-1)])
		asked++
		_, _ = io.WriteString(w, "#EXTM3U\n#EXTINF:10.000,\n0.ts\n#EXT-X-ENDLIST\n")
	}))
	t.Cleanup(server.Close)
	runner := New(Options{})
	of := func(raw string) domain.Info { return domain.Info{ID: "v1", Raw: fmt.Appendf(nil, raw, server.URL)} }
	for name, info := range map[string]domain.Info{
		"one format":  of(`{"protocol":"m3u8_native","url":"%s/index-dvr.m3u8"}`),
		"two formats": of(`{"protocol":"m3u8_native+m3u8_native","requested_formats":[{"protocol":"m3u8_native","url":"%s/index-dvr.m3u8"}]}`),
	} {
		if list, err := runner.Playlist(t.Context(), info, domain.FetchOptions{}); err != nil || !list.Ended || list.Length != 10*time.Second {
			t.Errorf("%s: %+v, %v", name, list, err)
		}
	}
	if asked != 3 {
		t.Errorf("%d requests, want one repeated", asked)
	}
	answers = []int{http.StatusForbidden}
	if _, err := runner.Playlist(t.Context(), of(`{"protocol":"m3u8_native","url":"%s/index-dvr.m3u8"}`), domain.FetchOptions{}); err == nil ||
		strings.Contains(err.Error(), server.URL) || asked != 4 {
		t.Errorf("refused: %v after %d requests", err, asked)
	}
	for name, raw := range map[string]string{
		"a file": `{"protocol":"https","url":"%s/clip.mp4"}`, "nothing": `{"id":"%s"}`, "no JSON": `%s`,
	} {
		if _, err := runner.Playlist(t.Context(), of(raw), domain.FetchOptions{}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if asked != 4 {
		t.Errorf("%d requests: something that is no playlist was asked for", asked)
	}
}

// broadcastServer has the playlist of a past broadcast. Each request gives the next
// length in seconds; a negative one is a broadcast that is over. The last repeats.
func broadcastServer(t *testing.T, lengths ...int) (address string) {
	t.Helper()
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		length, end := lengths[0], ""
		if len(lengths) > 1 {
			lengths = lengths[1:]
		}
		if length < 0 {
			length, end = -length, "#EXT-X-ENDLIST\n"
		}
		_, _ = fmt.Fprintf(w, "#EXTM3U\n%s%s", strings.Repeat("#EXTINF:2.000,\npiece.ts\n", length/2), end)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/index-dvr.m3u8"
}

// newBroadcastSetup records the running past broadcast of a stream. yt-dlp's
// answers are status; the playlist says how much there is.
func newBroadcastSetup(t *testing.T, status []string, lengths []int, runs ...fakeRun) *liveSetup {
	t.Helper()
	setup := newDirectSetup(t, runs...)
	format := liveFormat{ID: twitchFormat, Protocol: "m3u8_native", Video: "avc1", Audio: "mp4a", Address: broadcastServer(t, lengths...)}
	setup.site.Probes = nil
	for _, status := range status {
		format.Start = status == "is_live"
		setup.site.Probes = append(setup.site.Probes, fakeProbe{
			Status: status, ID: "v2966000003", Duration: 16, Formats: []liveFormat{format},
		})
	}
	setup.request.ID, setup.request.URL = "v2966000003", "https://www.twitch.tv/videos/2966000003"
	setup.request.Info.ID, setup.request.Info.Extractor = "v2966000003", "twitch:vod"
	return setup
}

// The preview picture of a past broadcast can come long after its end. Until then
// yt-dlp calls it live, and each round would fetch all of it again.
func TestRecordedBroadcastEndsWithItsPlaylist(t *testing.T) {
	t.Parallel()
	setup := newBroadcastSetup(t, []string{"is_live"}, []int{6, -16}, fakeRun{Fragments: 8})
	result := setup.mustRecord()
	if !result.Ended || !result.CoverageKnown || !result.LiveFromStart {
		t.Errorf("result %+v", result)
	}
	setup.checkTaken(16)
	if downloads := len(setup.downloads()); downloads != 1 {
		t.Errorf("the broadcast was fetched %d times, want once", downloads)
	}
}

// Nothing is fetched while the playlist shows nothing new: a round would begin
// with the first piece again.
func TestRecordedBroadcastIsNotFetchedInVain(t *testing.T) {
	t.Parallel()
	setup := newBroadcastSetup(t, []string{"is_live"}, []int{8, 8, 8, 8, -16}, fakeRun{Fragments: 4}, fakeRun{Fragments: 8})
	result := setup.mustRecord()
	if !result.Ended || !result.LiveFromStart {
		t.Errorf("result %+v", result)
	}
	setup.checkTaken(16)
	if downloads := len(setup.downloads()); downloads != 2 {
		t.Errorf("the broadcast was fetched %d times, want twice", downloads)
	}
}

// With a picture before the end, yt-dlp takes what is there for the whole video.
func TestRecordedBroadcastWithAnEarlyPictureIsNotCutOff(t *testing.T) {
	t.Parallel()
	setup := newBroadcastSetup(t, []string{"was_live"}, []int{8, 10, 12, -16}, fakeRun{Fragments: 4}, fakeRun{Fragments: 8})
	result := setup.mustRecord()
	if !result.Ended || !result.LiveFromStart {
		t.Errorf("result %+v", result)
	}
	setup.checkTaken(16)
	if downloads := len(setup.downloads()); downloads != 2 {
		t.Errorf("the broadcast was fetched %d times, want what was there and all of it after the end", downloads)
	}
}

// A round can end before the broadcast does, although yt-dlp reports no error.
func TestRecordedBroadcastGoesOnAfterAShortRound(t *testing.T) {
	t.Parallel()
	setup := newBroadcastSetup(t, []string{"is_live"}, []int{20, -40}, fakeRun{Fragments: 10}, fakeRun{Fragments: 20})
	if result := setup.mustRecord(); !result.Ended {
		t.Errorf("result %+v", result)
	}
	setup.checkTaken(40)
}

// Twitch refuses one question while nobody else keeps the stream. The recording
// goes on.
func TestRecordTwitchStreamAfterARefusedQuestion(t *testing.T) {
	t.Parallel()
	const refusal = "[twitch:stream] x: Unable to download JSON metadata: HTTP Error 429: Too Many Requests"
	live, refused := directProbe(twitchStream), fakeProbe{Error: refusal}
	for name, probes := range map[string][]fakeProbe{
		"at the beginning": {refused, live, offlineProbe()},
		"in the middle":    {live, refused, refused, live, offlineProbe()},
	} {
		t.Run(name, func(t *testing.T) {
			setup := newDirectSetup(t, fakeRun{Fragments: 8}, fakeRun{Fragments: 4})
			setup.limits.refused, setup.limits.retryMax, setup.limits.giveUp = 300*time.Millisecond, time.Second, time.Minute
			setup.site.Probes = probes
			began := time.Now()
			result := setup.mustRecord()
			if !result.Ended || len(setup.taken) == 0 || setup.probes() < len(probes) {
				t.Errorf("result %+v, %d segments, %d questions", result, len(setup.taken), setup.probes())
			}
			if time.Since(began) < setup.limits.refused {
				t.Error("Twitch was asked again at once")
			}
		})
	}
	// Twitch goes on refusing: the caller has to know why nothing is recorded.
	setup := newDirectSetup(t, fakeRun{Fragments: 8})
	setup.limits.refused, setup.limits.giveUp = 20*time.Millisecond, 300*time.Millisecond
	setup.site.Probes = []fakeProbe{refused}
	if _, err := setup.record(t.Context()); !errors.Is(err, domain.ErrBotCheck) || setup.probes() < 3 {
		t.Errorf("%v after %d questions", err, setup.probes())
	}
}

// Whether the end of a stream is in the recording must be in its report.
func TestReportSaysWhatBecameOfTheEnd(t *testing.T) {
	t.Parallel()
	began := time.Now().Add(-10 * time.Minute).UTC()
	recorded := liveState{Delivered: 1, Next: 2, Started: true, Known: true, FromNow: true, Origin: began, CapturedAt: began, End: 120, Reached: 120, Open: 120}
	for name, tc := range map[string]struct {
		sawEnd, over bool
		want         string
	}{
		"ended while the server was off":       {want: "missing"},
		"the same, and Twitch says it is over": {over: true, want: "missing"},
		"it was recorded before":               {sawEnd: true, over: true, want: "recorded"},
	} {
		t.Run(name, func(t *testing.T) {
			setup := newDirectSetup(t, fakeRun{Fragments: 4})
			state := recorded
			state.SawEnd = tc.sawEnd
			setup.writeState(state)
			setup.site.Probes = []fakeProbe{offlineProbe()}
			setup.request.ResumeSequence, setup.request.Over = 2, tc.over
			if result := setup.mustRecord(); !result.Ended {
				t.Errorf("result %+v", result)
			}
			report := setup.report()
			if report.End != tc.want || !report.LastCapturedAt.Equal(began.Add(2*time.Minute).Truncate(time.Second)) {
				t.Errorf("end %q, last %s", report.End, report.LastCapturedAt)
			}
		})
	}
}

func TestEndOfARecording(t *testing.T) {
	now := time.Now().UTC()
	state := liveState{Started: true, Origin: now.Add(-time.Hour), End: 3000}
	for name, tc := range map[string]struct {
		change  func(*liveState)
		offline time.Time
		want    string
	}{
		"playlist with an end":              {func(s *liveState) { s.SawEnd = true }, now, "recorded"},
		"offline a moment later":            {func(*liveState) {}, now.Add(-9 * time.Minute), "unknown"},
		"nothing was recorded for a while":  {func(*liveState) {}, now, "missing"},
		"it still runs":                     {func(*liveState) {}, time.Time{}, "unknown"},
		"nobody was there when it was over": {func(s *liveState) { s.MissedEnd = true }, time.Time{}, "missing"},
	} {
		changed := state
		tc.change(&changed)
		if got := (&liveRecorder{offline: tc.offline}).endOf(changed); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	if !slices.Contains(newBroadcastProbeArgs(), "url") {
		t.Error("the recorder does not ask for the address of the playlist")
	}
}

func newBroadcastProbeArgs() []string {
	rec := &liveRecorder{}
	rec.request.Info.Extractor = "twitch:vod"
	return strings.FieldsFunc(strings.Join(rec.probeArgs(true, false), " "), func(r rune) bool { return strings.ContainsRune(" ,{}", r) })
}
