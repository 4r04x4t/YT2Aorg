package ytdlp

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Fragments that are gone for good must not end the recording: what comes
// after them is still there.
func TestRecordPassesMissingFragments(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		video, audio []int
		status       string
		want         [2]float64 // the missing seconds
	}{
		"over":       {numbers(21, 26), numbers(21, 26), "post_live", [2]float64{40, 52}},
		"live":       {numbers(21, 26), numbers(21, 26), "is_live", [2]float64{40, 52}},
		"only audio": {nil, numbers(21, 26), "post_live", [2]float64{40, 52}},
		"long":       {numbers(21, 80), numbers(21, 80), "post_live", [2]float64{40, 160}},
		// Everything that is left to record at the beginning.
		"early": {numbers(2, 8), numbers(2, 8), "post_live", [2]float64{2, 16}},
	} {
		t.Run(name, func(t *testing.T) {
			// The pause lets the recorder stop yt-dlp before the next fragment.
			run := func(missing []int) []fakeRun {
				return []fakeRun{{Fragments: 100, Missing: missing, Retry: "30ms", Together: true}}
			}
			setup := newLiveSetup(t, run(tc.video), run(tc.audio))
			setup.request.SegmentDuration = 40 * time.Second
			setup.site.Probes = []fakeProbe{liveProbe("is_live"), liveProbe(tc.status)}
			setup.limits.giveUp = 10 * time.Second
			result := setup.mustRecord()
			if result.Ended != (tc.status == "post_live") || result.CoverageKnown {
				t.Errorf("result = %+v", result)
			}
			for kind, gone := range map[string][]int{"video": tc.video, "audio": tc.audio} {
				want := [][2]float64{tc.want}
				if gone == nil {
					want = nil
				}
				if end, missing := setup.reached(kind); end != 200 || !slices.Equal(missing, want) {
					t.Errorf("%s ends at %.0f without %v, want 200 without %v", kind, end, missing, want)
				}
			}
			downloads := setup.downloads()
			if got := argValue(downloads[len(downloads)-1].Args, "--fragment-retries"); got != "5" {
				t.Errorf("after the missing part a fragment is only tried %s times again", got)
			}
		})
	}
}

// While the site refuses everything, nothing may be skipped for good, and the
// stream may not be called finished.
func TestRecordDoesNotFinishWhatTheSiteRefuses(t *testing.T) {
	t.Parallel()
	refused := fakeRun{Fragments: 200, Missing: numbers(11, 200), Status: 403, Retry: "1ms"}
	setup := newLiveSetup(t, []fakeRun{refused}, []fakeRun{refused})
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	setup.limits.giveUp = 3 * time.Second
	setup.resumeAt(20)
	result, err := setup.record(t.Context())
	if !errors.Is(err, errLiveRefused) || errors.Is(err, domain.ErrBotCheck) || setup.state().Ended {
		t.Fatalf("result = %+v, %v", result, err)
	}
	if state := setup.state(); state.End != 20 {
		t.Errorf("the next call would begin at %.0f, want 20", state.End)
	}
	// The next call gets everything.
	setup.site.Dir = t.TempDir()
	for id, format := range setup.site.Formats {
		format.Runs = []fakeRun{{Fragments: 200}}
		setup.site.Formats[id] = format
	}
	if result := setup.mustRecord(); !result.Ended {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(400)
}

// The site serves the stream again while the recorder is skipping what it
// could not get. The skipped part is then asked for once more.
func TestRecordGoesBackWhenTheSiteServesAgain(t *testing.T) {
	t.Parallel()
	refused := fakeRun{Fragments: 60, Missing: numbers(11, 60), Status: 403, Retry: "20ms"}
	recovers := refused
	recovers.Served = 25
	runs := []fakeRun{refused, refused, recovers, {Fragments: 60}}
	setup := newLiveSetup(t, runs, runs)
	if result := setup.mustRecord(); !result.Ended {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(120)
}

// The recorder ends yt-dlp after five refused fragments, but the next ones can
// arrive before it is gone. They must not hide that the others were never asked
// for again.
func TestRecordAsksAgainAlthoughLaterFragmentsArrive(t *testing.T) {
	t.Parallel()
	refused := fakeRun{Fragments: 60, Missing: numbers(11, 15), Status: 403}
	runs := []fakeRun{refused, {Fragments: 60}}
	setup := newLiveSetup(t, runs, runs)
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	setup.resumeAt(20)
	if result := setup.mustRecord(); !result.Ended {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(120)
}

// The last fragments never existed. Each stream has to miss them in two rounds,
// on a busy machine not in the same ones. One more look is then enough.
func TestRecordEndsWithoutTheLastFragments(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		missing []int
		status  int
	}{"few refused": {numbers(18, 20), 403}, "many gone": {numbers(18, 60), 404}} {
		t.Run(name, func(t *testing.T) {
			last := tc.missing[len(tc.missing)-1]
			run := []fakeRun{{Fragments: last, Missing: tc.missing, Status: tc.status, Retry: "50ms"}}
			setup := newLiveSetup(t, run, run)
			if result := setup.mustRecord(); !result.Ended || result.CoverageKnown {
				t.Errorf("result = %+v", result)
			}
			setup.checkTaken(34)
			if got := len(setup.recordings()); got > 2+2+1 {
				t.Errorf("the end was recorded %d times", got)
			}
		})
	}
}

// The media address can expire just before the end of the stream. The last
// fragments are then asked for once more with a new one.
func TestRecordAsksAgainForTheLastFragments(t *testing.T) {
	t.Parallel()
	expired := fakeRun{Fragments: 20, Missing: numbers(18, 20), Together: true}
	setup := newLiveSetup(t, []fakeRun{expired, {Fragments: 20}}, []fakeRun{expired, {Fragments: 20}})
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	setup.resumeAt(20)
	if result := setup.mustRecord(); !result.Ended {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(40)
}

// Fragments can be longer than announced. The computed start then lies behind
// the last one, and nothing arrives that could correct it.
func TestRecordFindsTheRestOfAnEndedStream(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		announced, real float64 // seconds per fragment
		fragments       int
		end             float64
		downloads       int // at most, for each stream
	}{
		"a little longer": {2, 2.002, 18000, 36016, 2},
		"much longer":     {2, 3, 40, 105, 3},
		"three times":     {1, 3, 200, 580, 4},
	} {
		t.Run(name, func(t *testing.T) {
			run := []fakeRun{{Fragments: tc.fragments, Pad: 100}}
			setup := newLiveSetup(t, run, run)
			setup.request.SegmentDuration = time.Hour
			setup.site.Probes = []fakeProbe{liveProbe("post_live")}
			setup.setFragments(tc.announced, tc.real)
			setup.limits.overlap = defaultLiveLimits().overlap
			setup.resumeAt(tc.end)
			if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
				t.Errorf("result = %+v", result)
			}
			setup.checkTaken(tc.real * float64(tc.fragments))
			if got := len(setup.downloads()); got > 2*tc.downloads {
				t.Errorf("yt-dlp was started %d times for the media", got)
			}
		})
	}
}

// setFragments changes the announced and the real length of all fragments.
func (s *liveSetup) setFragments(announced, length float64) {
	for _, probe := range s.site.Probes {
		for index := range probe.Formats {
			probe.Formats[index].Fragment = announced
		}
	}
	for id, format := range s.site.Formats {
		format.Fragment = length
		s.site.Formats[id] = format
	}
}

// The same on a stream that is still live: yt-dlp waits without a word for
// fragments that do not exist yet.
func TestRecordFindsTheRestOfALiveStream(t *testing.T) {
	t.Parallel()
	waiting := fakeRun{Fragments: 40, Stall: "1m"}
	runs := []fakeRun{waiting, waiting, waiting, {Fragments: 40}}
	setup := newLiveSetup(t, runs, runs)
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), liveProbe("post_live")}
	setup.setFragments(2, 3)
	setup.limits.silence = 2 * time.Second
	setup.resumeAt(105)
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(120)
}

// The search is expensive, so what it found is used for the next round.
func TestLiveSearchRemembersTheFragmentNumbers(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	setup.limits.overlap = defaultLiveLimits().overlap
	setup.resumeAt(1000)
	rec, err := newLiveRecorder(setup.runner(), setup.request, setup.limits)
	if err != nil {
		t.Fatal(err)
	}
	defer rec.close()
	plan := livePlan{formats: separateFormats(), start: true, live: true}
	if resume := rec.resumePoint(plan); resume.skip != 493 || !resume.earlier || resume.from != 990 {
		t.Errorf("first guess = %+v", resume)
	}
	// Fragment 250 was the last one, so they are twice as long as announced.
	rec.learn(plan, liveOutcome{done: 250}, true)
	if resume := rec.resumePoint(plan); resume.skip != 243 {
		t.Errorf("after a round that ended with fragment 250: %+v", resume)
	}
	rec.learn(plan, liveOutcome{done: 600}, true) // or shorter
	if resume := rec.resumePoint(plan); resume.skip != 593 {
		t.Errorf("after a round that ended with fragment 600: %+v", resume)
	}
	rec.search.back = 10000
	if resume := rec.resumePoint(plan); resume.skip != 1 || resume.earlier {
		t.Errorf("the earliest start = %+v", resume)
	}
}

// A site that has no media at all any more ends the recording, after a look
// from the beginning.
func TestRecordEndsWhenNothingIsLeft(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{}}, []fakeRun{{}})
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	setup.resumeAt(1000)
	if result := setup.mustRecord(); !result.Ended || result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	if starts := setup.starts(); !slices.Contains(starts, 496) || !slices.Contains(starts, 1) {
		t.Errorf("the site was asked for what follows fragments %v", starts)
	}
}

// yt-dlp also ends without a word when the media server does not answer for a
// moment. On a live stream that is no reason to look for another beginning,
// which could mean to download days of media again.
func TestRecordDoesNotSearchDuringAFailure(t *testing.T) {
	t.Parallel()
	runs := []fakeRun{{}, {}, {}, {Fragments: 510}}
	setup := newLiveSetup(t, runs, runs)
	// Without a second pipe the sound is only asked for once there is a picture,
	// so its failures come later. The stream goes on until both have recovered.
	setup.site.Probes = append(slices.Repeat([]fakeProbe{liveProbe("is_live")}, 9), liveProbe("post_live"))
	setup.limits.giveUp = time.Hour
	setup.resumeAt(1000)
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(1020)
	for _, start := range setup.starts() {
		if start < 490 {
			t.Errorf("a round began after fragment %d", start)
		}
	}
}

// The site keeps 120 hours. A recording that began with the stream can go on
// after that, although yt-dlp then counts from the oldest fragment.
func TestRecordResumesAStreamOlderThanTheSiteKeeps(t *testing.T) {
	t.Parallel()
	const window, age, recorded = 432000, 131 * 3600, 131*3600 - 400
	run := fakeRun{
		Fragments: window / 2, Pad: 100, Stall: "1s",
		Before: "WARNING: [youtube] Starting download from the last 120 hours of the live stream\n",
	}
	setup := newLiveSetup(t, []fakeRun{run}, []fakeRun{run})
	for id, format := range setup.site.Formats {
		format.Begin = age - window
		setup.site.Formats[id] = format
	}
	began := time.Now().UTC().Add(-age * time.Second)
	for index := range setup.site.Probes {
		setup.site.Probes[index].Release = began.Unix()
	}
	setup.request.SegmentDuration = 45 * time.Minute
	setup.request.ResumeSequence = 200
	setup.limits.overlap = defaultLiveLimits().overlap
	setup.writeState(liveState{
		Delivered: 199, Next: 200, Started: true, Known: true, FromStart: true,
		Origin: began, CapturedAt: began, End: recorded,
	})
	result := setup.mustRecord()
	if !result.Ended || !result.CoverageKnown || !result.LiveFromStart {
		t.Errorf("result = %+v", result)
	}
	if len(setup.taken) != 1 {
		t.Fatalf("segments = %+v", setup.taken)
	}
	from, until := setup.taken[0].StartedAt.Sub(began).Seconds(), setup.taken[0].EndedAt.Sub(began).Seconds()
	if from > recorded || from < recorded-15 || math.Abs(until-age) > 0.1 {
		t.Errorf("recorded %.0f to %.0f, want %d to %d", from, until, recorded, age)
	}
	if got := len(setup.recordings()); got != 1 {
		t.Errorf("ffmpeg ran %d times: the right fragment was not found at once", got)
	}
}

// The recorder stopped shortly before the end of the broadcast.
func TestRecordFetchesTheLastSeconds(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 60}}, []fakeRun{{Fragments: 60}})
	over := liveProbe("post_live")
	over.Duration = 92 // sites round, and are sometimes wrong for a while
	setup.site.Probes = []fakeProbe{over}
	setup.resumeAt(91)
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(120)
}

// Fragments of one second are common, so even a single one counts.
func TestRecordFetchesTheLastSecond(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 92}}, []fakeRun{{Fragments: 92}})
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	setup.setFragments(1, 1)
	setup.resumeAt(91)
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(92)
}

// A stream that cannot be rewound went on without the recorder and is over now.
func TestRecordReportsTheMissingEndOfAStreamFromNow(t *testing.T) {
	t.Parallel()
	hls := []liveFormat{{ID: "hls", Protocol: "m3u8_native", Video: "avc1", Audio: "mp4a"}}
	for name, probe := range map[string]fakeProbe{
		"video": {Status: "was_live", Duration: 7200, Formats: hls},
		"gone":  {Error: "The channel is not currently live"},
	} {
		t.Run(name, func(t *testing.T) {
			setup := newLiveSetup(t, nil, nil)
			setup.request.ResumeSequence = 2
			setup.writeState(liveState{Delivered: 1, Next: 2, Started: true, Known: true, FromNow: true, Origin: liveBegan, End: 8})
			setup.site.Probes = []fakeProbe{probe}
			if result := setup.mustRecord(); !result.Ended || result.CoverageKnown {
				t.Errorf("result = %+v", result)
			}
		})
	}
}

// The upload fails and the site does not answer either. The caller has to
// learn about its upload at once.
func TestRecordReturnsARefusedSegmentAtOnce(t *testing.T) {
	t.Parallel()
	for name, probe := range map[string]fakeProbe{"no answer": {Error: timedOut}, "still live": liveProbe("is_live")} {
		t.Run(name, func(t *testing.T) {
			setup := newLiveSetup(t, []fakeRun{quiet(10)}, []fakeRun{quiet(10)})
			setup.site.Probes = []fakeProbe{liveProbe("is_live"), probe}
			setup.limits.giveUp, setup.limits.retryFirst, setup.limits.retryMax = time.Hour, time.Hour, time.Hour
			refused := errors.New("no route to host")
			setup.take = func(ctx context.Context, segment domain.LiveSegment) error {
				if segment.Sequence < 3 {
					return nil
				}
				// By now the recorder waits before it asks or records again.
				if err := sleepContext(ctx, 2*time.Second); err != nil {
					return err
				}
				return refused
			}
			if _, err := setup.record(t.Context()); !errors.Is(err, refused) {
				t.Errorf("error = %v", err)
			}
		})
	}
}
