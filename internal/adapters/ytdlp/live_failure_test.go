package ytdlp

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const forbiddenNotice = "[download] Got error: HTTP Error 403: Forbidden. Retrying fragment 5 (1/5)...\n"

// One source ends without media, and by then the stream is over. ffmpeg cannot
// open an empty input. That must not end the call: the next round gets both.
func TestRecordAsksAgainForAStreamWithoutMedia(t *testing.T) {
	t.Parallel()
	full := fakeRun{Fragments: 20}
	for name, runs := range map[string][2][]fakeRun{
		"video": {{{}, full}, {full}},
		"audio": {{full}, {{}, full}},
	} {
		t.Run(name, func(t *testing.T) {
			setup := newLiveSetup(t, runs[0], runs[1])
			if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
				t.Errorf("result = %+v", result)
			}
			setup.checkTaken(40)
		})
	}
}

// The site refuses in the middle of a recording. What was recorded is handed
// over, the reason keeps its class, and nobody asks the site again.
func TestRecordReturnsAClassifiedErrorAfterTheFinishedSegments(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]error{
		"Sign in to confirm you're not a bot.":                         domain.ErrBotCheck,
		"This video requires login.":                                   domain.ErrLoginRequired,
		"Join this channel to get access to members-only content.":     domain.ErrMembersOnly,
		"Private video. Sign in if you've been granted access to this": domain.ErrPrivateContent,
	} {
		t.Run(text, func(t *testing.T) {
			t.Parallel()
			blocked := quiet(10)
			blocked.Exit, blocked.After = 1, "ERROR: [youtube] video: "+text+"\n"
			setup := newLiveSetup(t, []fakeRun{blocked}, []fakeRun{{Fragments: 500, Delay: "50ms"}})
			setup.site.Formats[exactFormat(liveAudioID)] = fakeFormat{
				Kinds: []string{"audio"}, Fragment: 2, Runs: []fakeRun{{Fragments: 10, Stall: "1m"}},
			}
			_, err := setup.record(t.Context())
			if !errors.Is(err, want) {
				t.Fatalf("error = %v, want %v", err, want)
			}
			setup.checkTaken(20)
			if setup.probes() != 1 {
				t.Errorf("the site was asked %d times", setup.probes())
			}
		})
	}
}

// A repeated request is no bot check, even when the recording fails later.
func TestRecordDoesNotMistakeARepeatedRequestForABotCheck(t *testing.T) {
	t.Parallel()
	broken := quiet(10)
	broken.Before, broken.Exit, broken.After = forbiddenNotice, 1, "ERROR: unable to write data: broken\n"
	waiting := fakeRun{Fragments: 10, Together: true, Stall: "1m"} // ends second
	setup := newLiveSetup(t, []fakeRun{broken, quiet(20)}, []fakeRun{waiting, quiet(20)})
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), liveProbe("is_live"), liveProbe("post_live")}
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(40)
}

// The warnings explain nothing once something was recorded: old fragments that
// are refused would stop all work on the site.
func TestRecordIgnoresWarningsAfterASuccess(t *testing.T) {
	t.Parallel()
	broken := fakeRun{Fragments: 10, Before: forbiddenNotice, Exit: 1, After: "ERROR: connection lost\n"}
	setup := newLiveSetup(t, []fakeRun{quiet(10), broken}, []fakeRun{quiet(10), broken})
	setup.site.Probes = []fakeProbe{liveProbe("is_live")}
	if _, err := setup.record(t.Context()); err == nil || errors.Is(err, domain.ErrBotCheck) {
		t.Errorf("error = %v, want the lost connection", err)
	}
	setup.checkTaken(20)
}

// Nothing can be recorded at all: then the warnings are the best explanation.
func TestRecordExplainsWhyNothingArrives(t *testing.T) {
	t.Parallel()
	refused := fakeRun{Before: strings.Repeat(forbiddenNotice, 5), Exit: 1, After: "ERROR: something failed\n"}
	setup := newLiveSetup(t, []fakeRun{refused}, []fakeRun{refused})
	setup.site.Probes = []fakeProbe{liveProbe("is_live")}
	started := time.Now()
	_, err := setup.record(t.Context())
	if !errors.Is(err, domain.ErrBotCheck) {
		t.Fatalf("error = %v, want a bot check", err)
	}
	if rounds := len(setup.recordings()); rounds < liveIdleRounds {
		t.Errorf("gave up after %d rounds in %s", rounds, time.Since(started))
	}
}

func TestRecordReturnsProbeErrorsAtOnce(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]error{
		"Sign in to confirm you're not a bot.":                                  domain.ErrBotCheck,
		"Join this channel to get access to members-only content":               domain.ErrMembersOnly,
		"Private video. Sign in if you've been granted access":                  domain.ErrUnavailable,
		"This video has been removed by the uploader":                           domain.ErrUnavailable,
		"The channel is not currently live":                                     domain.ErrUnavailable,
		"Unable to download webpage: <urlopen error timed out>":                 nil,
		"Sign in to confirm your age. This video may be inappropriate for some": domain.ErrAgeRestricted,
	} {
		t.Run(text, func(t *testing.T) {
			setup := newLiveSetup(t, nil, nil)
			setup.site.Probes = []fakeProbe{{Error: text}}
			_, err := setup.record(t.Context())
			if err == nil || want != nil && !errors.Is(err, want) {
				t.Fatalf("error = %v, want %v", err, want)
			}
			if setup.probes() != 1 || len(setup.downloads()) != 0 {
				t.Errorf("probes = %d, downloads = %d", setup.probes(), len(setup.downloads()))
			}
		})
	}
}

// A stream that becomes private or members-only during the recording.
func TestRecordStopsWhenTheSiteTakesTheStreamAway(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{quiet(10)}, []fakeRun{quiet(10)})
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), {Error: "Join this channel to get access to members-only content"}}
	if _, err := setup.record(t.Context()); !errors.Is(err, domain.ErrMembersOnly) {
		t.Fatalf("error = %v", err)
	}
	setup.checkTaken(20)
	if setup.probes() != 2 {
		t.Errorf("the site was asked %d times", setup.probes())
	}
}

func TestRecordDoesNotWaitForADistantStart(t *testing.T) {
	t.Parallel()
	start := time.Now().Add(26 * time.Hour).Truncate(time.Second)
	for name, tc := range map[string]struct {
		release int64
		want    time.Time
	}{"scheduled": {start.Unix(), start}, "unknown": {}} {
		t.Run(name, func(t *testing.T) {
			setup := newLiveSetup(t, nil, nil)
			setup.site.Probes = []fakeProbe{{Status: liveUpcoming, Release: tc.release, Error: "This live event will begin in 26 hours."}}
			_, err := setup.record(t.Context())
			var notStarted *domain.StreamNotStartedError
			if !errors.As(err, &notStarted) || !notStarted.StartsAt.Equal(tc.want) {
				t.Fatalf("error = %v, want a start at %s", err, tc.want)
			}
			if setup.probes() != 2 {
				t.Errorf("the site was asked %d times", setup.probes())
			}
		})
	}
}

func TestRecordWaitsForAStreamThatIsDue(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 5}}, []fakeRun{{Fragments: 5}})
	due := fakeProbe{Status: liveUpcoming, Release: time.Now().Unix(), Error: "This live event will begin in a few moments."}
	setup.site.Probes = []fakeProbe{due, due, due, due, liveProbe("is_live"), liveProbe("post_live")}
	if result := setup.mustRecord(); !result.Ended {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(10)

	setup = newLiveSetup(t, nil, nil)
	setup.site.Probes = []fakeProbe{due}
	setup.limits.startWait = 100 * time.Millisecond
	_, err := setup.record(t.Context())
	if !isNotStarted(err) {
		t.Fatalf("error = %v", err)
	}
}

// The second look at an upcoming stream hides other errors, so its answer only
// counts when it really says "upcoming".
func TestRecordDoesNotTrustTheSecondLook(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	setup.site.Probes = []fakeProbe{{Status: "is_live", Error: "This live event will begin in 2 hours. Video unavailable"}}
	if _, err := setup.record(t.Context()); !errors.Is(err, domain.ErrUnavailable) || isNotStarted(err) {
		t.Fatalf("error = %v", err)
	}
}

func TestRecordRefusesAnotherVideoBehindTheLink(t *testing.T) {
	t.Parallel()
	other := liveProbe("is_live")
	other.ID = "other"
	setup := newLiveSetup(t, []fakeRun{quiet(10)}, []fakeRun{quiet(10)})
	setup.site.Probes = []fakeProbe{other}
	if _, err := setup.record(t.Context()); !errors.Is(err, domain.ErrAccessUnverified) {
		t.Fatalf("error = %v", err)
	}
	// Later the same answer means that the recorded broadcast is over.
	setup.site.Dir = t.TempDir()
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), other}
	if result := setup.mustRecord(); !result.Ended {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(20)
}

func TestRecordRejectsUnusableFormats(t *testing.T) {
	t.Parallel()
	hostile := liveProbe("is_live")
	hostile.Formats = []liveFormat{dashFormat(`1"]/b[x`, "avc1", "mp4a")}
	escaped := liveProbe("is_live")
	escaped.Formats = []liveFormat{dashFormat(`1\`, "avc1", "mp4a")}
	many := liveProbe("is_live")
	many.Formats = append(separateFormats(), separateFormats()...)
	for name, probe := range map[string]fakeProbe{"hostile": hostile, "escaped": escaped, "many": many, "none": {Status: "is_live"}} {
		t.Run(name, func(t *testing.T) {
			setup := newLiveSetup(t, nil, nil)
			setup.site.Probes = []fakeProbe{probe}
			if _, err := setup.record(t.Context()); !errors.Is(err, domain.ErrInvalidInfo) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

// ffmpeg announces a segment even when a full disk cut it off.
func TestRecordDoesNotPublishATruncatedSegment(t *testing.T) {
	goroutines := runtime.NumGoroutine()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 40, Delay: "2ms"}}, []fakeRun{{Fragments: 40, Delay: "2ms"}})
	setup.site.FFmpeg.CutAt = 3
	_, err := setup.record(t.Context())
	if err == nil || !strings.Contains(err.Error(), "No space left") {
		t.Fatalf("error = %v", err)
	}
	setup.checkTaken(16)
	if files := setup.files(); len(files) != 1 || files[0] != "video-000003.mkv" {
		t.Fatalf("files = %q", files)
	}
	setup.checkNothingLeft(goroutines)

	setup.site.FFmpeg.CutAt = 0
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	if result := setup.mustRecord(); !result.Ended {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(80)
}

// The first fragment can expire while the recording starts. One more attempt
// is made before the beginning is given up.
func TestRecordFallsBackWhenTheBeginningIsGone(t *testing.T) {
	t.Parallel()
	gone := fakeRun{Exit: 1, After: "ERROR: fragment 1 not found, unable to continue\n"}
	setup := newLiveSetup(t, []fakeRun{gone}, []fakeRun{gone})
	hls := []liveFormat{{ID: "hls", Protocol: "m3u8_native", Video: "avc1", Audio: "mp4a"}}
	setup.site.Formats[exactFormat("hls")] = fakeFormat{Kinds: []string{"video", "audio"}, Fragment: 2, Runs: []fakeRun{quiet(5)}}
	setup.site.Probes = []fakeProbe{
		liveProbe("is_live"), liveProbe("is_live"),
		{Status: "is_live", Formats: hls}, {Status: "was_live", Formats: hls},
	}
	result := setup.mustRecord()
	if !result.Ended || result.LiveFromStart || !result.CoverageKnown || len(setup.taken) != 2 {
		t.Errorf("result = %+v, segments = %d", result, len(setup.taken))
	}
	if rounds := len(setup.recordings()); rounds != 3 {
		t.Errorf("recorded %d times, want two attempts at the beginning and one without it", rounds)
	}
}

func TestRecordReportsMissingFragments(t *testing.T) {
	t.Parallel()
	holes := quiet(20)
	holes.Missing = []int{7}
	setup := newLiveSetup(t, []fakeRun{holes}, []fakeRun{quiet(20)})
	result := setup.mustRecord()
	if !result.Ended || result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	if len(setup.taken) != 5 || packetEnd(setup.taken[4].packets, "video") != 8 {
		t.Errorf("segments = %+v", setup.taken)
	}
}

// An expired media address makes yt-dlp skip everything that is left and exit
// with status 0. The recorder must notice and continue with a new address.
func TestRecordRestartsAfterRefusedFragments(t *testing.T) {
	t.Parallel()
	expired := fakeRun{Fragments: 60, Missing: numbers(11, 60), Together: true}
	setup := newLiveSetup(t, []fakeRun{expired, {Fragments: 60}}, []fakeRun{expired, {Fragments: 60}})
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), liveProbe("is_live"), liveProbe("post_live")}
	if result := setup.mustRecord(); !result.Ended {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(120)
}

func numbers(from, to int) []int {
	var list []int
	for number := from; number <= to; number++ {
		list = append(list, number)
	}
	return list
}

// A source that stays open but silent would stop the recording for ever.
func TestRecordStopsASilentSource(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t,
		[]fakeRun{{Fragments: 10, Stall: "2m"}, {Fragments: 20}}, []fakeRun{{Fragments: 10, Stall: "2m"}, {Fragments: 20}})
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), liveProbe("post_live")}
	setup.limits.silence = 2 * time.Second
	if result := setup.mustRecord(); !result.Ended {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(40)
}

// While the caller is busy about two complete segments and the open one may
// exist, however fast the site is. A busy machine notices them late, so the test
// only asks that the recording stops long before its end.
func TestRecordPausesWhileTheCallerIsBehind(t *testing.T) {
	t.Parallel()
	// Fragments larger than all pipes, so that a pause reaches yt-dlp.
	large := []fakeRun{{Fragments: 120, Pad: 300 << 10}}
	setup := newLiveSetup(t, large, large)
	most := 0
	setup.take = func(ctx context.Context, segment domain.LiveSegment) error {
		if segment.Sequence > 1 {
			return nil
		}
		for idle := 0; idle < 20; idle++ { // until no new file has come for a second
			if err := sleepContext(ctx, 50*time.Millisecond); err != nil {
				return err
			}
			files, err := liveSegmentFiles(setup.request.Dir, "video")
			if err != nil {
				return err
			}
			if len(files) > most {
				most, idle = len(files), 0
			}
		}
		return nil
	}
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(240)
	if most > 15 {
		t.Errorf("%d of 30 segment files existed at once", most)
	}
}

// Live HLS cannot be paused, because the site forgets it. While uploads are slower
// than the stream, the recording goes on: only the disk ends it, and the caller
// watches that.
func TestRecordGoesOnWhileManySegmentsWait(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	hls := []liveFormat{{ID: "hls", Protocol: "m3u8_native", Video: "avc1", Audio: "mp4a"}}
	setup.site.Formats = map[string]fakeFormat{exactFormat("hls"): {
		Kinds: []string{"video", "audio"}, Fragment: 2, Runs: []fakeRun{{Fragments: 120}},
	}}
	setup.site.Probes = []fakeProbe{{Status: "is_live", Formats: hls}, {Status: "was_live", Formats: hls}}
	setup.take = func(ctx context.Context, segment domain.LiveSegment) error {
		for waiting := 0; segment.Sequence == 1 && waiting < 30; {
			files, err := liveSegmentFiles(setup.request.Dir, "video")
			if err != nil {
				return err
			}
			waiting = len(files)
			if err := sleepContext(ctx, 10*time.Millisecond); err != nil {
				return err
			}
		}
		return nil
	}
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	if len(setup.recordings()) != 1 || len(setup.taken) != 30 {
		t.Errorf("ffmpeg ran %d times for %d segments, want once for 30", len(setup.recordings()), len(setup.taken))
	}
}

// Resumed downloads keep fragments on disk. At the limit yt-dlp is stopped and
// later started at exactly the next fragment.
func TestRecordLimitsTheFragmentsOnDisk(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	first, later := fakeRun{Fragments: 5, Together: true}, fakeRun{Fragments: 60, Pad: 100 << 10}
	setup.site.Formats[exactFormat(liveVideoID)] = fakeFormat{Kinds: []string{"video"}, Fragment: 2, Runs: []fakeRun{first, later}}
	setup.site.Formats[exactFormat(liveAudioID)] = fakeFormat{Kinds: []string{"audio"}, Fragment: 2, Runs: []fakeRun{first, later}}
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), liveProbe("is_live"), liveProbe("post_live")}
	setup.limits.spoolBytes = 1 << 20
	setup.take = func(ctx context.Context, _ domain.LiveSegment) error {
		return sleepContext(ctx, 100*time.Millisecond)
	}
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(120)
	downloads := len(setup.callsWith("yt-dlp", "--keep-fragments"))
	if downloads < 4 {
		t.Errorf("yt-dlp was started %d times for resumed downloads, want restarts", downloads)
	}
	// Every round after the first begins with two downloads. All others were
	// started while ffmpeg went on.
	if rounds := len(setup.recordings()) - 1; downloads <= 2*rounds {
		t.Errorf("%d downloads in %d rounds: a restart of yt-dlp interrupted the segments", downloads, rounds)
	}
}
