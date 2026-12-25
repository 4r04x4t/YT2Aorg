package ytdlp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	twitchStream = "316000000001"
	twitchNext   = "316000000002"
	twitchFormat = "1080p60"
	notLive      = "The channel is not currently live"
)

func directProbe(id string) fakeProbe {
	return fakeProbe{ID: id, Status: "is_live", NeedsNow: true, Formats: []liveFormat{
		{ID: twitchFormat, Protocol: "m3u8_native", Video: "avc1.4D402A", Audio: "mp4a.40.2"},
	}}
}

func offlineProbe() fakeProbe { return fakeProbe{Error: notLive} }

// newDirectSetup is a Twitch stream that began long before the recording. Each
// run is what one yt-dlp process gets of it.
func newDirectSetup(t *testing.T, runs ...fakeRun) *liveSetup {
	t.Helper()
	setup := newLiveSetup(t, nil, nil)
	setup.site.Formats = map[string]fakeFormat{
		exactFormat(twitchFormat): {Kinds: []string{"video", "audio"}, Fragment: 2, Runs: runs},
	}
	setup.site.Shows = []string{twitchStream}
	setup.site.Probes = []fakeProbe{directProbe(twitchStream), offlineProbe()}
	setup.limits.startPoll = 10 * time.Millisecond
	setup.request.ID = twitchStream
	setup.request.URL = "https://www.twitch.tv/example_streamer?stream=" + twitchStream
	setup.request.Info = domain.Info{
		ID: twitchStream, Extractor: "twitch:stream", ReleaseTimestamp: liveBegan.Unix(), LiveStatus: "is_live",
	}
	return setup
}

func (s *liveSetup) report() recordingReport {
	s.t.Helper()
	data, err := os.ReadFile(filepath.Join(s.request.Dir, twitchStream+".recording.json"))
	if err != nil {
		s.t.Fatal(err)
	}
	var report recordingReport
	if err := json.Unmarshal(data, &report); err != nil {
		s.t.Fatal(err)
	}
	return report
}

// checkDirectCalls verifies what yt-dlp was asked to do for a direct stream.
func (s *liveSetup) checkDirectCalls() {
	s.t.Helper()
	if from := s.callsWith("yt-dlp", "--live-from-start"); len(from) > 0 {
		s.t.Errorf("asked for the beginning, which would record another video: %q", from[0].Args)
	}
	for _, call := range s.downloads() {
		if at := slices.Index(call.Args, "--match-filters"); at < 0 || call.Args[at+1] != "id="+twitchStream || at > slices.Index(call.Args, "--") {
			s.t.Errorf("download %q", call.Args)
		}
	}
	for _, call := range s.callsWith("yt-dlp", "--print") {
		// With the filter, yt-dlp would print nothing about another stream.
		if slices.Contains(call.Args, "--match-filters") || !slices.Contains(call.Args, twitchSelector) {
			s.t.Errorf("question %q", call.Args)
		}
	}
	if chats := s.callsWith("yt-dlp", "--write-subs"); len(chats) > 0 {
		s.t.Error("asked yt-dlp for a chat that it does not have")
	}
}

func TestRecordDirectTwitchStream(t *testing.T) {
	t.Parallel()
	setup := newDirectSetup(t, fakeRun{Fragments: 8})
	setup.request.Chat = domain.ChatMessages
	before := time.Now()
	result := setup.mustRecord()
	if !result.Ended || !result.CoverageKnown || result.LiveFromStart || result.FirstCapturedAt.Before(before.Add(-time.Second)) {
		t.Errorf("result %+v", result)
	}
	if len(setup.taken) != 2 {
		t.Errorf("%d segments, want 2", len(setup.taken))
	}
	setup.checkDirectCalls()
	want := recordingReport{
		StreamStartedAt: liveBegan, FirstCapturedAt: result.FirstCapturedAt.Truncate(time.Second), Advertising: "unknown", Gaps: []recordingGap{},
		End: "unknown", LastCapturedAt: result.FirstCapturedAt.Add(16 * time.Second).Truncate(time.Second),
	}
	if got := setup.report(); !reflect.DeepEqual(got, want) {
		t.Errorf("report %+v, want %+v", got, want)
	}
	if len(result.Files) != 1 || result.Files[0].Name != twitchStream+".recording.json" || result.Files[0].Size == 0 {
		t.Errorf("files %+v", result.Files)
	}
}

// ffmpeg's list says where a file begins, but not that something was left out just
// before it.
func TestSegmentAfterAGapBeginsWhereItsMediaBegins(t *testing.T) {
	for name, tc := range map[string]struct {
		feed *liveFeed
		want float64
	}{"without a gap": {nil, 110}, "after advertising": {&liveFeed{}, 114}} {
		round := liveRound{feed: tc.feed, offset: 100, open: 110, entries: []liveListEntry{{sequence: 2, start: 14, end: 20}}}
		if part := round.nextPart(false); part.Start != tc.want || part.End != 120 {
			t.Errorf("%s: from %v to %v, want from %v to 120", name, part.Start, part.End, tc.want)
		}
	}
	for _, keep := range []bool{false, true} {
		if slices.Contains(liveFFmpegArgs(liveCut{keepGaps: keep}), "-dts_delta_threshold") != keep {
			t.Errorf("gaps are kept: %v", !keep)
		}
	}
}

// A channel that loses its connection for a moment goes on with the same number.
func TestRecordTwitchStreamThatIsOfflineForAMoment(t *testing.T) {
	t.Parallel()
	setup := newDirectSetup(t, fakeRun{Fragments: 8}, fakeRun{Fragments: 4})
	setup.limits.offline, setup.limits.startPoll = 10*time.Second, 1200*time.Millisecond
	live, off := directProbe(twitchStream), offlineProbe()
	setup.site.Probes = []fakeProbe{live, off, live, {ID: twitchNext, Status: "is_live", Formats: live.Formats}}
	result := setup.mustRecord()
	if !result.Ended || result.CoverageKnown || len(setup.taken) != 3 {
		t.Errorf("result %+v, %d segments", result, len(setup.taken))
	}
	if setup.probes() != 4 {
		t.Errorf("asked %d times, want 4: another number is an answer that needs no second one", setup.probes())
	}
}

func TestRecordBelievesTheEndOfATwitchStreamOnlyLater(t *testing.T) {
	t.Parallel()
	setup := newDirectSetup(t, fakeRun{Fragments: 8})
	setup.limits.offline, setup.limits.startPoll = 600*time.Millisecond, 250*time.Millisecond
	result := setup.mustRecord()
	if !result.Ended || !result.CoverageKnown {
		t.Errorf("result %+v", result)
	}
	// The first question, one after the recording, and the ones that confirm it.
	if got := setup.probes(); got < 4 || got > 5 {
		t.Errorf("asked %d times", got)
	}
	if state := setup.state(); !state.Ended {
		t.Errorf("state %+v", state)
	}
}

// The next stream begins between two rounds. Nothing of it may get into the item.
func TestRecordStopsWhenTheNextTwitchStreamBegins(t *testing.T) {
	t.Parallel()
	live := directProbe(twitchStream)
	next := directProbe(twitchNext)
	for name, probes := range map[string][]fakeProbe{
		"after the question":  {live, live, next},
		"before the question": {live, next},
	} {
		t.Run(name, func(t *testing.T) {
			setup := newDirectSetup(t, fakeRun{Fragments: 8})
			setup.site.Probes, setup.site.Shows = probes, []string{twitchStream, twitchNext}
			result := setup.mustRecord()
			if !result.Ended || len(setup.taken) != 2 {
				t.Errorf("result %+v, %d segments; want only those of the first stream", result, len(setup.taken))
			}
			if got := setup.probes(); got != len(probes) {
				t.Errorf("asked %d times, want %d", got, len(probes))
			}
			// A later call for the same job must not touch the channel again.
			if result := setup.mustRecord(); !result.Ended || setup.probes() != len(probes) {
				t.Errorf("second call: %+v, asked %d times", result, setup.probes())
			}
		})
	}
}

func TestRecordTwitchStreamThatIsOver(t *testing.T) {
	t.Parallel()
	for name, probes := range map[string][]fakeProbe{
		"offline":              {offlineProbe()},
		"another stream":       {directProbe(twitchNext)},
		"another, a bit later": {directProbe(twitchStream), directProbe(twitchNext)},
	} {
		t.Run(name, func(t *testing.T) {
			setup := newDirectSetup(t, fakeRun{Fragments: 8})
			setup.site.Probes, setup.site.Shows = probes, []string{twitchNext}
			_, err := setup.record(t.Context())
			if !errors.Is(err, domain.ErrNotLive) || errors.Is(err, domain.ErrAccessUnverified) || len(setup.taken) > 0 {
				t.Errorf("error %v, %d segments", err, len(setup.taken))
			}
			if got := setup.probes(); name != "offline" && got != len(probes) {
				t.Errorf("asked %d times, want %d: the number will not come back", got, len(probes))
			}
			if _, err := os.Stat(filepath.Join(setup.request.Dir, twitchStream+".recording.json")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a report about nothing: %v", err)
			}
		})
	}
}

// The server restarts in the middle: the recording goes on and the report says
// what is missing.
func TestRecordContinuesATwitchStreamAfterARestart(t *testing.T) {
	t.Parallel()
	setup := newDirectSetup(t, fakeRun{Fragments: 4})
	began := time.Now().Add(-10 * time.Minute).UTC()
	setup.request.ResumeSequence = 2
	setup.writeState(liveState{
		Delivered: 1, Next: 2, Started: true, Known: true, FromNow: true, Origin: began, CapturedAt: began, End: 120, Reached: 120, Open: 120,
	})
	result := setup.mustRecord()
	if !result.Ended || result.CoverageKnown || !result.FirstCapturedAt.Equal(began) || len(setup.taken) != 1 || setup.taken[0].Sequence != 2 {
		t.Fatalf("result %+v, taken %+v", result, setup.taken)
	}
	gaps := setup.report().Gaps
	if len(gaps) != 1 || gaps[0].At != 120 || gaps[0].Length < 479 || gaps[0].Length > 540 || gaps[0].Reason != "missing" {
		t.Errorf("gaps %+v, want 8 minutes from second 120 on", gaps)
	}
}

// The report is there, too, when the site ends the recording with a refusal: the
// caller decides then whether it is over.
func TestRecordingReportSurvivesARefusal(t *testing.T) {
	t.Parallel()
	setup := newDirectSetup(t, fakeRun{Fragments: 8})
	setup.site.Probes = []fakeProbe{directProbe(twitchStream), {Error: "[twitch:stream] x: x is only for subscriber-only content"}}
	if _, err := setup.record(t.Context()); !errors.Is(err, domain.ErrMembersOnly) {
		t.Errorf("error %v", err)
	}
	if got := setup.report(); got.FirstCapturedAt.IsZero() {
		t.Errorf("report %+v", got)
	}
}

// A past broadcast that is recorded while it grows begins with the stream. It
// has a number of its own, so nothing of the above is needed.
func TestRecordRunningTwitchBroadcast(t *testing.T) {
	t.Parallel()
	setup := newDirectSetup(t, fakeRun{Fragments: 8})
	live := fakeProbe{Status: "is_live", ID: "v2966000003", Formats: []liveFormat{
		{ID: twitchFormat, Protocol: "m3u8_native", Video: "avc1", Audio: "mp4a", Start: true},
	}}
	over := live
	over.Status, over.Duration = "was_live", 16
	setup.site.Probes = []fakeProbe{live, over}
	setup.request.ID, setup.request.URL = "v2966000003", "https://www.twitch.tv/videos/2966000003"
	setup.request.Info.ID, setup.request.Info.Extractor = "v2966000003", "twitch:vod"
	setup.request.Chat = domain.ChatMessages
	result := setup.mustRecord()
	if !result.Ended || !result.LiveFromStart || !result.FirstCapturedAt.Equal(liveBegan) || len(result.Files) != 0 {
		t.Errorf("result %+v", result)
	}
	downloads := setup.downloads()
	if len(downloads) != 1 || !slices.Contains(downloads[0].Args, "--live-from-start") || slices.Contains(downloads[0].Args, "--match-filters") {
		t.Errorf("downloads %+v", downloads)
	}
	if first := setup.callsWith("yt-dlp", "--print")[0]; !slices.Contains(first.Args, twitchSelector) {
		t.Errorf("question %q", first.Args)
	}
}

func TestOtherSitesAreRecordedAsBefore(t *testing.T) {
	for _, extractor := range []string{"youtube", "generic", ""} {
		rec := &liveRecorder{request: ports.LiveRecordRequest{ID: "video", Info: domain.Info{Extractor: extractor}}}
		if rec.direct() || rec.onlyThisStream() != nil || strings.Contains(strings.Join(rec.probeArgs(true, false), " "), "av01") {
			t.Errorf("%q is treated like Twitch", extractor)
		}
	}
}
