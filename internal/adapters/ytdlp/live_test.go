package ytdlp

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestRecordSeparateFormatsFromTheStart(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 10}}, []fakeRun{{Fragments: 10}})
	result := setup.mustRecord()
	if !result.Ended || !result.CoverageKnown || !result.LiveFromStart || !result.FirstCapturedAt.Equal(liveBegan) {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(20)
	if len(setup.taken) != 3 {
		t.Fatalf("segments = %d, want 3", len(setup.taken))
	}
	last := setup.taken[2]
	if !last.StartedAt.Equal(liveBegan.Add(16*time.Second)) || !last.EndedAt.Equal(liveBegan.Add(20*time.Second)) {
		t.Errorf("last segment covers %s to %s", last.StartedAt, last.EndedAt)
	}
	if !last.CoverageKnown || !last.LiveFromStart || !last.CapturedAt.Equal(liveBegan) || last.JobID != "job" || last.Size == 0 {
		t.Errorf("last segment = %+v", last.LiveSegment)
	}
	if files := setup.files(); len(files) != 0 {
		t.Errorf("files left: %q", files)
	}
	if calls := setup.recordings(); len(calls) != 1 {
		t.Errorf("ffmpeg ran %d times, want once", len(calls))
	}
}

// Fragments of two processes in one directory would replace each other, and a
// fragment left by an earlier recording would be taken for a new one.
func TestRecordGivesEveryProcessItsOwnEmptyDirectory(t *testing.T) {
	before, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	setup := newLiveSetup(t, []fakeRun{{Fragments: 6}, {Fragments: 8}}, []fakeRun{{Fragments: 6}, {Fragments: 8}})
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), liveProbe("is_live"), liveProbe("post_live")}
	setup.request.Chat = domain.ChatMessages
	for index := range setup.site.Probes {
		setup.site.Probes[index].Chat = true
	}
	setup.mustRecord()
	// macOS reports the directory of a process without symbolic links, Windows
	// the way it was given, even with the short name of a user.
	resolved, err := filepath.EvalSymlinks(setup.request.Dir)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, call := range setup.calls("yt-dlp") {
		if seen[call.Dir] {
			t.Errorf("directory %s was used twice", call.Dir)
		}
		seen[call.Dir] = true
		resumes := slices.Contains(call.Args, "--keep-fragments")
		if want := map[bool]int{true: 2}[resumes]; call.Files != want {
			t.Errorf("directory had %d files at the start, want %d: %q", call.Files, want, call.Args)
		}
		inside := func(dir string) bool { return strings.HasPrefix(call.Dir, dir+string(filepath.Separator)) }
		if !inside(setup.request.Dir) && !inside(resolved) {
			t.Errorf("process ran in %s, outside the work directory", call.Dir)
		}
	}
	after, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Errorf("the recorder changed its own working directory: %v", after)
	}
}

// Exit status 0 only means that nothing new came for a while.
func TestRecordContinuesWhenTheStreamIsStillLive(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t,
		[]fakeRun{quiet(10), quiet(17), quiet(25)}, []fakeRun{quiet(10), quiet(17), quiet(25)})
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), liveProbe("is_live"), liveProbe("is_live"), liveProbe("post_live")}
	result := setup.mustRecord()
	if !result.Ended || !result.CoverageKnown || !result.LiveFromStart {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(50)
	resumed := setup.callsWith("yt-dlp", "--keep-fragments")
	if len(resumed) < 2 {
		t.Fatalf("resumed downloads = %d, want at least 2", len(resumed))
	}
	for _, segment := range setup.taken[1:] {
		first := segment.StartedAt
		previous := setup.taken[segment.Sequence-2].EndedAt
		if previous.Sub(first) > setup.limits.overlap+2*time.Second {
			t.Errorf("segment %d repeats %s", segment.Sequence, previous.Sub(first))
		}
	}
}

// A pause without new media must not publish the overlap as a new segment.
func TestRecordDropsARoundWithoutNewMedia(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{quiet(10)}, []fakeRun{quiet(10)})
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), liveProbe("is_live"), liveProbe("post_live")}
	result := setup.mustRecord()
	if !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(20)
	if len(setup.taken) != 3 || len(setup.recordings()) != 2 {
		t.Errorf("segments = %d, recordings = %d", len(setup.taken), len(setup.recordings()))
	}
	if files := setup.files(); len(files) != 0 {
		t.Errorf("files left: %q", files)
	}
}

func TestRecordReturnsWhenALiveStreamServesNothingNew(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{quiet(10)}, []fakeRun{quiet(10)})
	setup.site.Probes = []fakeProbe{liveProbe("is_live")}
	result := setup.mustRecord()
	if result.Ended || result.Files != nil {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(20)
}

// When one format disappears, the other goes on alone. Nothing of that may be
// published, and the missing part has to be fetched again.
func TestRecordNeverPublishesOneStreamAlone(t *testing.T) {
	t.Parallel()
	const large = 200 << 10 // more than the pipes hold, like real video
	setup := newLiveSetup(t, []fakeRun{{Fragments: 100, Pad: large}}, []fakeRun{{Fragments: 45}})
	setup.request.SegmentDuration = 40 * time.Second
	other := []liveFormat{dashFormat(liveVideoID, "avc1", "none"), dashFormat("251", "none", "opus")}
	setup.site.Formats[exactFormat("251")] = fakeFormat{Kinds: []string{"audio"}, Fragment: 2, Runs: []fakeRun{{Fragments: 100}}}
	setup.site.Probes = []fakeProbe{
		liveProbe("is_live"),
		// Without a pause the video would go on alone for a second.
		{Status: "is_live", Release: liveBegan.Unix(), Formats: other, Delay: "1s"},
		{Status: "post_live", Release: liveBegan.Unix(), Formats: other},
	}
	result := setup.mustRecord()
	if !result.Ended {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(200)
	for _, segment := range setup.taken {
		video, audio := packetEnd(segment.packets, "video"), packetEnd(segment.packets, "audio")
		if difference := video - audio; math.Abs(difference) > liveSkew {
			t.Errorf("segment %d: video ends at %.1f, audio at %.1f", segment.Sequence, video, audio)
		}
	}
}

func packetEnd(packets []fakePacket, kind string) float64 {
	end := 0.0
	for _, packet := range packets {
		if packet.kind == kind {
			end = max(end, packet.start+packet.duration)
		}
	}
	return end
}

func TestRecordStreamsWithOneKindOfMedia(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		format liveFormat
		kind   string
		maps   string
	}{
		{"audio only", dashFormat(liveAudioID, "none", "mp4a"), "audio", "0:a:0"},
		{"video only", dashFormat(liveVideoID, "avc1", "none"), "video", "0:v:0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := newLiveSetup(t, []fakeRun{{Fragments: 6}}, []fakeRun{{Fragments: 6}})
			for index := range setup.site.Probes {
				setup.site.Probes[index].Formats = []liveFormat{tc.format}
			}
			if result := setup.mustRecord(); !result.Ended || !result.LiveFromStart {
				t.Errorf("result = %+v", result)
			}
			if len(setup.taken) != 2 || packetEnd(setup.taken[1].packets, tc.kind) != 4 {
				t.Errorf("segments = %+v", setup.taken)
			}
			if got := argValue(setup.recordings()[0].Args, "-map"); got != tc.maps {
				t.Errorf("map = %q, want %q", got, tc.maps)
			}
		})
	}
}

func TestRecordFailsWhenAnAnnouncedStreamIsMissing(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 6}}, []fakeRun{{Fragments: 6}})
	setup.site.Formats[exactFormat(liveAudioID)] = setup.site.Formats[exactFormat(liveVideoID)]
	_, err := setup.record(t.Context())
	if err == nil || !strings.Contains(err.Error(), "matches no streams") {
		t.Fatalf("error = %v", err)
	}
	if len(setup.taken) != 0 || len(setup.recordings()) != 1 {
		t.Errorf("segments = %d, recordings = %d", len(setup.taken), len(setup.recordings()))
	}
}

// Live HLS has no beginning to go back to. yt-dlp merges it itself.
func TestRecordMergedStreamFromNow(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	formats := []liveFormat{
		{ID: "hlsV", Protocol: "m3u8_native", Video: "avc1", Audio: "none"},
		{ID: "hlsA", Protocol: "m3u8_native", Video: "none", Audio: "mp4a"},
	}
	selector := exactFormat("hlsV") + "+" + exactFormat("hlsA")
	setup.site.Formats = map[string]fakeFormat{selector: {
		Kinds: []string{"video", "audio"}, Begin: 5000, Fragment: 2, Runs: []fakeRun{{Fragments: 6}},
	}}
	setup.site.Probes = []fakeProbe{
		{Status: "is_live", NeedsNow: true, Formats: formats},
		{Status: "is_live", Formats: formats},
		{Error: "The channel is not currently live"},
	}
	before := time.Now().Add(-time.Second)
	result := setup.mustRecord()
	if !result.Ended || !result.CoverageKnown || result.LiveFromStart || result.FirstCapturedAt.Before(before) {
		t.Errorf("result = %+v", result)
	}
	if len(setup.taken) != 2 || setup.taken[1].StartedAt.Sub(setup.taken[0].StartedAt) != 8*time.Second {
		t.Fatalf("segments = %+v", setup.taken)
	}
	recording := setup.recordings()[0].Args
	if slices.Contains(recording, "-copyts") || !strings.Contains(strings.Join(recording, " "), "-map 0:v:0 -map 0:a:0") {
		t.Errorf("ffmpeg arguments = %q", recording)
	}
	for _, call := range setup.downloads() {
		if !slices.Contains(call.Args, "--no-live-from-start") {
			t.Errorf("download arguments = %q", call.Args)
		}
	}
}

func TestRecordReportsTheGapOfAStreamThatCannotBeRewound(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	formats := []liveFormat{{ID: "hls", Protocol: "m3u8_native", Video: "avc1", Audio: "mp4a"}}
	setup.site.Formats = map[string]fakeFormat{exactFormat("hls"): {
		Kinds: []string{"video", "audio"}, Fragment: 2, Runs: []fakeRun{{Fragments: 4}},
	}}
	live, over := fakeProbe{Status: "is_live", Formats: formats}, fakeProbe{Status: "was_live", Formats: formats}
	setup.site.Probes = []fakeProbe{live, live, over}
	result := setup.mustRecord()
	if !result.Ended || result.CoverageKnown || result.LiveFromStart {
		t.Errorf("result = %+v", result)
	}
	if len(setup.taken) != 2 || !setup.taken[0].CoverageKnown || setup.taken[1].CoverageKnown {
		t.Errorf("segments = %+v", setup.taken)
	}
}

// The second pipe does not exist on Windows; the loopback input must give the
// same result everywhere.
func TestRecordThroughLoopbackInput(t *testing.T) {
	goroutines := runtime.NumGoroutine()
	setup := newLiveSetup(t, []fakeRun{quiet(10), quiet(17)}, []fakeRun{quiet(10), quiet(17)})
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), liveProbe("is_live"), liveProbe("post_live")}
	setup.limits.pipe = newHTTPInput
	setup.request.SegmentDuration = 20 * time.Second // the sockets hold much more than pipes
	if result := setup.mustRecord(); !result.Ended || !result.LiveFromStart {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(34)
	setup.checkNothingLeft(goroutines)
	if got := strings.Join(setup.recordings()[0].Args, " "); !strings.Contains(got, "-i http://127.0.0.1:") {
		t.Errorf("ffmpeg arguments = %s", got)
	}
}

func TestRecordRejectsUnsafeVideoIDsBeforeCreatingFiles(t *testing.T) {
	t.Parallel()
	ids := []string{
		"../escape", `..\escape`, "/absolute", `C:\absolute`, "video%06d",
		"video%(title)s", "video\nname", "..", ".hidden", "video.",
		"CON", "aux.data", "LPT9", "COM¹", strings.Repeat("x", 201), string([]byte{0xff}),
	}
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "not-created")
			request := ports.LiveRecordRequest{
				JobID: "job", ID: id, URL: "https://example.test/live",
				Dir: dir, SegmentDuration: time.Minute, ResumeSequence: 1,
			}
			_, err := new(Runner).Record(t.Context(), request, nil)
			if err == nil {
				t.Fatal("unsafe ID accepted")
			}
			if _, statErr := os.Stat(dir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("unsafe ID created the work directory: %v", statErr)
			}
		})
	}
}

// Record itself, with the limits of the real program.
func TestRecordWithDefaultLimits(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 5}}, []fakeRun{{Fragments: 5}})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	result, err := setup.runner().Record(ctx, setup.request, setup.accept)
	if err != nil || !result.Ended {
		t.Fatalf("result = %+v, %v", result, err)
	}
	setup.checkTaken(10)
}
