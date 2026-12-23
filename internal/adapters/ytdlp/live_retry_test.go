package ytdlp

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const timedOut = "Unable to download webpage: <urlopen error timed out>"

// One unanswered question does not end a recording that is going on.
func TestRecordAsksAgainWhenTheSiteDoesNotAnswer(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{quiet(10), quiet(20)}, []fakeRun{quiet(10), quiet(20)})
	setup.site.Probes = []fakeProbe{
		liveProbe("is_live"), {Error: timedOut}, {Error: timedOut}, liveProbe("is_live"), liveProbe("post_live"),
	}
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(40)

	setup = newLiveSetup(t, []fakeRun{quiet(10)}, []fakeRun{quiet(10)})
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), {Error: timedOut}}
	if _, err := setup.record(t.Context()); err == nil || isFinal(err) {
		t.Errorf("error = %v, want the timeout", err)
	}
	setup.checkTaken(20)
}

// YouTube offers the beginning only some moments after a stream has started.
func TestRecordGivesYouTubeTimeToOfferTheBeginning(t *testing.T) {
	t.Parallel()
	early := liveProbe("is_live")
	early.NeedsNow = true
	setup := newLiveSetup(t, []fakeRun{{Fragments: 5}}, []fakeRun{{Fragments: 5}})
	setup.request.Info.Extractor = "youtube"
	setup.site.Probes = []fakeProbe{early, early, liveProbe("is_live"), liveProbe("post_live")}
	if result := setup.mustRecord(); !result.LiveFromStart {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(10)
}

// A recording that began in the middle has no known place in the finished
// video, so nothing of that video is added to it.
func TestRecordFromNowIsNotCompletedFromTheFinishedVideo(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	setup.request.ResumeSequence = 2
	setup.writeState(liveState{Delivered: 1, Next: 2, Started: true, FromNow: true, Origin: liveBegan, End: 8})
	setup.site.Probes = []fakeProbe{{
		Status: "was_live", Duration: 7200, Formats: []liveFormat{{ID: "137", Protocol: "https", Video: "avc1", Audio: "mp4a"}},
	}}
	result := setup.mustRecord()
	if !result.Ended || result.CoverageKnown || len(setup.downloads()) != 0 {
		t.Errorf("result = %+v, downloads = %d", result, len(setup.downloads()))
	}
	if from := setup.callsWith("yt-dlp", "--live-from-start"); len(from) != 0 {
		t.Errorf("the beginning was requested: %q", from[0].Args)
	}
}

func TestRecordReportsMissingTools(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing-tool")
	setup := newLiveSetup(t, []fakeRun{{Fragments: 5}}, []fakeRun{{Fragments: 5}})
	runner := setup.runner()
	runner.opts.FFmpegBinary = missing
	if _, err := runner.record(t.Context(), setup.request, setup.accept, setup.limits); !isMissing(err) {
		t.Errorf("without ffmpeg: %v", err)
	}
	runner.opts.FFmpegBinary, runner.opts.Binary = "ffmpeg", missing
	if _, err := runner.record(t.Context(), setup.request, setup.accept, setup.limits); !isMissing(err) {
		t.Errorf("without yt-dlp: %v", err)
	}
	if len(setup.files()) != 0 {
		t.Errorf("files left: %q", setup.files())
	}
}

func isMissing(err error) bool {
	var path *exec.Error
	return errors.As(err, &path) || err != nil && errors.Is(err, os.ErrNotExist)
}

func TestRecordStopsWithoutItsCookies(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	setup.request.Fetch = domain.FetchOptions{CookiesFile: filepath.Join(t.TempDir(), "missing.txt")}
	if _, err := setup.record(t.Context()); err == nil || setup.probes() != 0 {
		t.Errorf("error = %v after %d probes", err, setup.probes())
	}
}

func TestLivePace(t *testing.T) {
	t.Parallel()
	limits := quickLimits()
	limits.retryFirst, limits.retryMax, limits.giveUp = time.Millisecond, 3*time.Millisecond, time.Hour
	pace := &livePace{limits: limits, last: time.Now().Add(-2 * time.Hour)}
	queue := newLiveQueue(nil, nil)
	for want := range liveIdleRounds {
		if pace.exhausted() {
			t.Errorf("exhausted after %d rounds", want)
		}
		pace.round(false)
		if err := pace.wait(t.Context(), queue); err != nil {
			t.Fatal(err)
		}
	}
	if !pace.exhausted() || pace.pause != limits.retryMax {
		t.Errorf("pace = %+v", pace)
	}
	if pace.round(true); pace.exhausted() || pace.pause != 0 {
		t.Errorf("pace after progress = %+v", pace)
	}
	pace.limits.retryFirst, pace.limits.retryMax = time.Hour, time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := pace.wait(ctx, queue); !errors.Is(err, context.Canceled) {
		t.Errorf("pause after a cancel = %v", err)
	}
}

// Footage of an earlier run is handed over even when the stream is gone.
func TestRecordHandsOverLeftoversOfALostStream(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	setup.site.Probes = []fakeProbe{{Error: "This video has been removed by the uploader"}}
	setup.writeSegment(1, "video 0.0 8.0\naudio 0.0 8.0\n")
	setup.writeSegment(2, "video 0.0 2.0\naudio 0.0 2.0\nvideo 2.")
	if _, err := setup.record(t.Context()); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("error = %v", err)
	}
	if len(setup.taken) != 2 || packetEnd(setup.taken[1].packets, "audio") != 2 {
		t.Errorf("segments = %+v", setup.taken)
	}
}

// Two streams rarely end in the same moment. The little that one has more is
// no reason to record again, and never a segment of its own.
func TestRecordEndsWithUnequalStreams(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		video, audio int
		end          float64 // of the last segment
	}{"in one segment": {7, 6, 6}, "in a new segment": {5, 4, 8}} {
		t.Run(name, func(t *testing.T) {
			setup := newLiveSetup(t, []fakeRun{quiet(tc.video)}, []fakeRun{quiet(tc.audio)})
			if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
				t.Errorf("result = %+v", result)
			}
			last := setup.taken[len(setup.taken)-1]
			if packetEnd(last.packets, "video") != tc.end || packetEnd(last.packets, "audio") == 0 {
				t.Errorf("last segment = %+v", last)
			}
			if got := len(setup.recordings()); got != 1 {
				t.Errorf("ffmpeg ran %d times", got)
			}
		})
	}
}

// ffmpeg may be in YT2Aorg's own tool directory, which is only on the PATH that
// the child processes get.
func TestLiveFFmpegIsFoundLikeTheOtherTools(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	name := "ffmpeg"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	installed := filepath.Join(dir, name)
	if err := os.WriteFile(installed, []byte("tool"), 0o700); err != nil { //nolint:gosec // G306: a program must be executable
		t.Fatal(err)
	}
	path := "PATH=" + strings.Join([]string{"relative", t.TempDir(), dir}, string(os.PathListSeparator))
	for _, tc := range []struct {
		options Options
		want    string
	}{
		{Options{Env: []string{"OTHER=1", path}}, installed},
		{Options{Env: []string{path}, FFmpegBinary: "missing-ffmpeg"}, "missing-ffmpeg"},
		{Options{Env: []string{path}, FFmpegBinary: filepath.Join("elsewhere", "ffmpeg")}, filepath.Join("elsewhere", "ffmpeg")},
		{Options{}, "ffmpeg"},
	} {
		if got := New(tc.options).ffmpegBinary(); !strings.EqualFold(got, tc.want) {
			t.Errorf("ffmpeg for %+v = %q, want %q", tc.options, got, tc.want)
		}
	}
}
