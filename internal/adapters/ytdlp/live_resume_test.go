package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Every ordinary stop used to leave a file that blocked the job for ever.
func TestRecordResumesAfterCancel(t *testing.T) {
	goroutines := runtime.NumGoroutine()
	setup := newLiveSetup(t,
		[]fakeRun{{Fragments: 5000, Delay: "10ms"}, {Fragments: 300}},
		[]fakeRun{{Fragments: 5000, Delay: "10ms"}, {Fragments: 300}})
	setup.request.SegmentDuration = 40 * time.Second
	ctx, cancel := context.WithCancel(t.Context())
	setup.take = func(_ context.Context, segment domain.LiveSegment) error {
		if segment.Sequence == 2 {
			cancel()
		}
		return nil
	}
	if _, err := setup.record(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	setup.checkNothingLeft(goroutines)
	state := setup.state()
	if len(state.Pending) == 0 || state.Delivered != 2 || state.Ended {
		t.Fatalf("state after cancel = %+v", state)
	}
	last := filepath.Join(setup.request.Dir, state.Pending[len(state.Pending)-1].Name)
	if data, err := os.ReadFile(last); err != nil || !strings.HasSuffix(string(data), "\n") { //nolint:gosec // test file
		t.Errorf("ffmpeg could not finish its last file: %q, %v", data, err)
	}

	setup.take = nil
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	result := setup.mustRecord()
	if !result.Ended || !result.CoverageKnown || !result.LiveFromStart || !result.FirstCapturedAt.Equal(liveBegan) {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(600)
	setup.checkNothingLeft(goroutines)
	first := setup.callsWith("yt-dlp", "--keep-fragments")
	if len(first) == 0 {
		t.Error("the second run downloaded everything again")
	}
}

// ffmpeg that does not react to the end of its input must not stop a shutdown.
func TestRecordKillsAnFFmpegThatHangs(t *testing.T) {
	goroutines := runtime.NumGoroutine()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 5}, quiet(10)}, []fakeRun{{Fragments: 5}, quiet(10)})
	setup.site.FFmpeg.Hang = true
	setup.limits.grace = 300 * time.Millisecond
	_, err := setup.record(t.Context())
	if err == nil {
		t.Fatal("a killed ffmpeg was taken for success")
	}
	setup.checkNothingLeft(goroutines)

	// The unfinished file is used by the next run.
	setup.site.FFmpeg.Hang = false
	setup.limits = quickLimits()
	if result := setup.mustRecord(); !result.Ended {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(20)
}

func TestRecordKeepsASegmentTheCallerRefused(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t,
		[]fakeRun{{Fragments: 5000, Delay: "5ms"}, {Fragments: 300}},
		[]fakeRun{{Fragments: 5000, Delay: "5ms"}, {Fragments: 300}})
	setup.request.SegmentDuration = 40 * time.Second
	refused := errors.New("archive.org: HTTP 503")
	setup.take = func(_ context.Context, segment domain.LiveSegment) error {
		if segment.Sequence == 2 {
			return refused
		}
		return nil
	}
	if _, err := setup.record(t.Context()); !errors.Is(err, refused) || strings.Count(err.Error(), "503") != 1 {
		t.Fatalf("error = %v", err)
	}
	if state := setup.state(); state.Delivered != 1 || len(state.Pending) == 0 || state.Pending[0].Sequence != 2 {
		t.Fatalf("state = %+v", state)
	}
	setup.take = nil
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(600)
}

// The live archiver moves a segment out of the directory before its upload. When
// the archive is too busy for it and the program stops, closed segments wait
// behind it, and the next call starts with the number after the caller's one.
func TestRecordGoesOnAfterABusyArchive(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{quiet(20)}, []fakeRun{quiet(20)})
	held := filepath.Join(t.TempDir(), "held.mkv")
	busy := fmt.Errorf("upload: %w", domain.ErrArchiveBusy)
	var first []fakePacket
	setup.take = func(_ context.Context, segment domain.LiveSegment) error {
		first = readFakeMedia(segment.Path)
		if err := os.Rename(segment.Path, held); err != nil {
			return err
		}
		return busy
	}
	if _, err := setup.record(t.Context()); !errors.Is(err, domain.ErrArchiveBusy) {
		t.Fatalf("err = %v", err)
	}
	if files := setup.files(); len(files) == 0 {
		t.Fatal("no closed segment waits behind the busy upload")
	}
	setup.take, setup.request.ResumeSequence = nil, 2
	setup.taken = []takenSegment{{
		LiveSegment: domain.LiveSegment{Sequence: 1, StartedAt: liveBegan}, packets: first,
	}}
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(40)
	if files := setup.files(); len(files) != 0 {
		t.Errorf("files left: %q", files)
	}
}

// The stream is over and recorded, only the last upload failed. The next run
// must not fetch the stream again: its copy would be added to a public item.
func TestRecordDoesNotRepeatAnEndedStream(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 10}}, []fakeRun{{Fragments: 10}})
	setup.request.Chat = domain.ChatMessages
	setup.site.Probes[0].Chat = true
	setup.site.Chat.Lines = []string{`{"a":1}`, ""}
	setup.take = func(_ context.Context, segment domain.LiveSegment) error {
		if segment.Sequence == 3 {
			return errors.New("upload failed")
		}
		return nil
	}
	if _, err := setup.record(t.Context()); err == nil {
		t.Fatal("upload error was lost")
	}
	if !setup.state().Ended {
		t.Fatal("the end of the stream was not saved before the last upload")
	}
	calls := len(setup.calls("yt-dlp"))
	setup.take = nil
	result := setup.mustRecord()
	if !result.Ended || !result.LiveFromStart || len(result.Files) != 1 {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(20)
	if len(setup.calls("yt-dlp")) != calls {
		t.Error("the site was asked again about an ended stream")
	}
}

// A crash leaves a file without an end and nothing about it in the state.
func TestRecordAdoptsFilesOfACrash(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 20}}, []fakeRun{{Fragments: 20}})
	setup.request.ResumeSequence = 2
	setup.writeState(liveState{
		Delivered: 1, Next: 2, Started: true, Known: true, FromStart: true,
		Streams: liveStreams{Video: true, Audio: true, Separate: true},
		Origin:  liveBegan, CapturedAt: liveBegan, Open: 8, End: 8,
	})
	setup.taken = []takenSegment{{
		LiveSegment: domain.LiveSegment{Sequence: 1, StartedAt: liveBegan},
		packets:     []fakePacket{{"video", 0, 8}, {"audio", 0, 8}},
	}}
	setup.writeSegment(2, "video 0.000 8.000\naudio 0.000 8.000\n")
	setup.writeSegment(3, "video 0.000 2.000\naudio 0.000 2.000\nvideo 2.0")
	stale := filepath.Join(setup.request.Dir, "work-123", "round-1")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	result := setup.mustRecord()
	if !result.Ended || !result.CoverageKnown || !result.LiveFromStart {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(40)
	if got := setup.taken[2].EndedAt; !got.Equal(liveBegan.Add(18 * time.Second)) {
		t.Errorf("recovered segment ends at %s", got)
	}
	if files := setup.files(); len(files) != 0 {
		t.Errorf("files left: %q", files)
	}
}

func TestRecordIsNotBlockedByAnUnreadableFile(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 5}}, []fakeRun{{Fragments: 5}})
	setup.writeSegment(1, "no media")
	result := setup.mustRecord()
	if !result.Ended || result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(10)
	files := setup.files()
	if len(files) != 1 || !strings.HasPrefix(files[0], "video-000001.mkv.unreadable-") {
		t.Fatalf("files = %q", files)
	}
	data, err := os.ReadFile(filepath.Join(setup.request.Dir, files[0]))
	if err != nil || string(data) != "no media" {
		t.Errorf("the unreadable file changed: %q, %v", data, err)
	}
}

// Without a state file only the caller's count is known. The recorder goes on
// near the right place and does not claim anything about the coverage.
func TestRecordContinuesWithoutItsState(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{"missing": "", "damaged": `{"version":1,`,
		"impossible":   `{"version":1,"video_id":"video","next":0}`,
		"foreign file": `{"version":1,"video_id":"video","next":3,"pending":[{"sequence":2,"name":"../video-000002.mkv"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			setup := newLiveSetup(t, []fakeRun{{Fragments: 20}}, []fakeRun{{Fragments: 20}})
			setup.request.ResumeSequence = 3
			if content != "" {
				if err := os.WriteFile(filepath.Join(setup.request.Dir, liveStateName), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			old := setup.writeSegment(2, "video 0.000 8.000\naudio 0.000 8.000\n")
			result := setup.mustRecord()
			if !result.Ended || result.CoverageKnown || result.LiveFromStart {
				t.Errorf("result = %+v", result)
			}
			if len(setup.taken) == 0 || setup.taken[0].Sequence != 3 || !setup.taken[0].StartedAt.Equal(liveBegan.Add(12*time.Second)) {
				t.Fatalf("segments = %+v", setup.taken)
			}
			if _, err := os.Stat(old); !os.IsNotExist(err) {
				t.Errorf("a file older than the caller's count was not set aside: %v", err)
			}
		})
	}
}

// The caller deleted the segment, but the program stopped before that was saved.
func TestRecordSkipsASegmentTheCallerAlreadyHas(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	streams := liveStreams{Video: true, Audio: true, Separate: true}
	setup.writeState(liveState{
		Delivered: 1, Next: 4, Started: true, Ended: true, Known: true, FromStart: true, Origin: liveBegan, End: 24,
		Pending: []livePart{
			{Sequence: 2, Name: "video-000002.mkv", Start: 8, End: 16, liveStreams: streams},
			{Sequence: 3, Name: "video-000003.mkv", Start: 16, End: 24, liveStreams: streams},
		},
	})
	setup.writeSegment(3, "video 0.000 8.000\naudio 0.000 8.000\n")
	setup.mustRecord()
	if len(setup.taken) != 1 || setup.taken[0].Sequence != 3 || !setup.taken[0].StartedAt.Equal(liveBegan.Add(16*time.Second)) {
		t.Fatalf("segments = %+v", setup.taken)
	}
	if state := setup.state(); state.Delivered != 3 || len(state.Pending) != 0 {
		t.Errorf("state = %+v", state)
	}
}

// yt-dlp counts fragments, the recorder counts seconds. When fragments are
// longer than announced, the first guess begins too late.
func TestRecordSearchesForTheRightFragment(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 60}}, []fakeRun{{Fragments: 60}})
	setup.request.SegmentDuration = 30 * time.Second
	setup.request.ResumeSequence = 2
	for id, format := range setup.site.Formats {
		format.Fragment = 3 // the probe says 2
		setup.site.Formats[id] = format
	}
	setup.writeState(liveState{
		Delivered: 1, Next: 2, Started: true, Known: true, FromStart: true, Origin: liveBegan, CapturedAt: liveBegan, End: 90,
	})
	setup.taken = []takenSegment{{
		LiveSegment: domain.LiveSegment{Sequence: 1, StartedAt: liveBegan},
		packets:     []fakePacket{{"video", 0, 90}, {"audio", 0, 90}},
	}}
	result := setup.mustRecord()
	if !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(180)
	if got := len(setup.recordings()); got != 2 {
		t.Errorf("ffmpeg ran %d times, want 2", got)
	}
}

// If yt-dlp ever ignores the resume files, it starts from the beginning and
// ffmpeg drops what is known already.
func TestRecordResumesEvenWhenYtDlpStartsOver(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t,
		[]fakeRun{quiet(10), {Fragments: 20, Restart: true}}, []fakeRun{quiet(10), {Fragments: 20, Restart: true}})
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), liveProbe("is_live"), liveProbe("post_live")}
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	setup.checkTaken(40)
}

// Long streams lose their beginning. The recording then begins at the oldest
// part, and fragment numbers are counted from there.
func TestRecordStreamThatLostItsBeginning(t *testing.T) {
	t.Parallel()
	const warning = "WARNING: [youtube] Starting download from the last 120 hours of the live stream\n"
	run := func(fragments int) fakeRun {
		return fakeRun{Fragments: fragments, Before: warning, Together: true}
	}
	setup := newLiveSetup(t, []fakeRun{run(10), run(20)}, []fakeRun{run(10), run(20)})
	for id, format := range setup.site.Formats {
		format.Begin = 900000
		setup.site.Formats[id] = format
	}
	setup.site.Probes = []fakeProbe{liveProbe("is_live"), liveProbe("is_live"), liveProbe("post_live")}
	result := setup.mustRecord()
	if !result.Ended || !result.CoverageKnown || result.LiveFromStart {
		t.Errorf("result = %+v", result)
	}
	if age := time.Since(result.FirstCapturedAt); age < liveWindow || age > liveWindow+time.Minute {
		t.Errorf("first captured %s ago", age)
	}
	last := setup.taken[len(setup.taken)-1]
	if got := last.EndedAt.Sub(result.FirstCapturedAt).Round(time.Second); got != 40*time.Second {
		t.Errorf("recorded %s, want 40s", got)
	}
}

// A finished video that is not longer than the recording is not downloaded.
func TestRecordTrustsTheLengthOfTheFinishedVideo(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	setup.request.ResumeSequence = 4
	setup.writeState(liveState{Delivered: 3, Next: 4, Started: true, Known: true, FromStart: true, Origin: liveBegan, End: 3600})
	video := liveFormat{ID: "137", Protocol: "https", Video: "avc1", Audio: "mp4a"}
	setup.site.Probes = []fakeProbe{{Status: "was_live", Duration: 3601, Formats: []liveFormat{video}}}
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	if len(setup.downloads()) != 0 {
		t.Error("the finished video was downloaded")
	}

	setup.site.Probes[0].Duration = 3610
	setup.site.Formats[exactFormat("137")] = fakeFormat{
		Kinds: []string{"video", "audio"}, Fragment: 10, Runs: []fakeRun{{Fragments: 361}},
	}
	setup.request.SegmentDuration = time.Hour
	setup.writeState(liveState{Delivered: 3, Next: 4, Started: true, Known: true, FromStart: true, Origin: liveBegan, End: 3600})
	setup.site.Dir = t.TempDir()
	result := setup.mustRecord()
	if !result.Ended || result.CoverageKnown || len(setup.taken) != 1 {
		t.Fatalf("result = %+v, segments = %d", result, len(setup.taken))
	}
	if got := setup.taken[0].EndedAt; !got.Equal(liveBegan.Add(3610 * time.Second)) {
		t.Errorf("recorded until %s", got)
	}
	from, _ := strconv.ParseFloat(argValue(setup.recordings()[0].Args, "-ss"), 64)
	if from != 3596 || slices.Contains(setup.downloads()[0].Args, "--keep-fragments") {
		t.Errorf("resumed at %.0f with %q", from, setup.downloads()[0].Args)
	}
}

// A stream that is joined late, or whose media began before the broadcast, has a
// clock that does not start at 0. The clock of the finished video does, and it
// must be moved: otherwise everything new looks older than what is recorded
// already and is dropped, while the recording counts as complete.
func TestRecordPutsTheFinishedVideoOnTheClockOfTheStream(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		protocol string
		recorded float64 // seconds before the interruption
		from     float64 // where the video is read from, on its own clock
		begins   float64 // the first media of the video
		start    float64 // the start of the first new segment in the broadcast
	}{
		"most is recorded":                {protocol: "https", recorded: 3600, from: 3596, start: 3596},
		"nearly nothing is recorded":      {protocol: "https", recorded: 2},
		"the video begins later":          {protocol: "https", recorded: 2, begins: 10, start: 10},
		"HLS, most is recorded":           {protocol: "m3u8_native", recorded: 3600, from: 3596, start: 3596},
		"HLS, nearly nothing is recorded": {protocol: "m3u8_native", recorded: 2},
	} {
		t.Run(name, func(t *testing.T) {
			const base, length = 100, 3610
			setup := newLiveSetup(t, nil, nil)
			setup.request.ResumeSequence, setup.request.SegmentDuration = 4, 30*time.Minute
			setup.writeState(liveState{Delivered: 3, Next: 4, Started: true, Known: true, FromStart: true,
				Origin: liveBegan, Base: base, End: base + tc.recorded, Reached: base + tc.recorded, Open: base + tc.recorded})
			setup.site.Probes = []fakeProbe{{Status: "was_live", Duration: length,
				Formats: []liveFormat{{ID: "137", Protocol: tc.protocol, Video: "avc1", Audio: "mp4a"}}}}
			setup.site.Formats[exactFormat("137")] = fakeFormat{
				Kinds: []string{"video", "audio"}, Fragment: 10, Begin: tc.begins, Runs: []fakeRun{{Fragments: length / 10}},
			}
			result := setup.mustRecord()
			if !result.Ended || len(setup.taken) == 0 {
				t.Fatalf("result = %+v, segments = %d; want the rest of the video", result, len(setup.taken))
			}
			after := func(seconds float64) time.Time { return liveBegan.Add(time.Duration(seconds) * time.Second) }
			if got, want := setup.taken[len(setup.taken)-1].EndedAt, after(tc.begins+length); !got.Equal(want) {
				t.Errorf("recorded until %s, want %s", got, want)
			}
			if got, want := setup.taken[0].StartedAt, after(tc.start); !got.Equal(want) {
				t.Errorf("recorded from %s, want %s", got, want)
			}
			from, _ := strconv.ParseFloat(argValue(setup.recordings()[0].Args, "-ss"), 64)
			if from != tc.from {
				t.Errorf("read the video from %.0f, want %.0f", from, tc.from)
			}
		})
	}
}

// As long as the site still lists the fragments of an ended stream, they have the
// clock of the stream, and nothing may be moved.
func TestRecordLeavesTheClockOfFragmentsAlone(t *testing.T) {
	t.Parallel()
	const base = 100
	runs := []fakeRun{{Fragments: 20}}
	setup := newLiveSetup(t, runs, runs)
	for selector, format := range setup.site.Formats {
		format.Begin = base
		setup.site.Formats[selector] = format
	}
	setup.request.ResumeSequence = 4
	setup.writeState(liveState{Delivered: 3, Next: 4, Started: true, Known: true, FromStart: true,
		Origin: liveBegan, Base: base, End: base + 20, Reached: base + 20, Open: base + 20})
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown || len(setup.taken) == 0 {
		t.Fatalf("result = %+v, segments = %d", result, len(setup.taken))
	}
	first, last := setup.taken[0], setup.taken[len(setup.taken)-1]
	if !first.StartedAt.Equal(liveBegan.Add(16*time.Second)) || !last.EndedAt.Equal(liveBegan.Add(40*time.Second)) {
		t.Errorf("recorded from %s to %s of a stream that began at %s", first.StartedAt, last.EndedAt, liveBegan)
	}
}

// One stream can reach further than the other when a recording is stopped. The
// one-sided part is not published and is fetched again with both streams.
func TestRecordCutsTheOneSidedEndOfASegment(t *testing.T) {
	t.Parallel()
	both, streams := "", liveStreams{Video: true, Audio: true, Separate: true}
	for start := 0; start < 8; start += 2 {
		both += "video " + strconv.Itoa(start) + ".0 2.0\naudio " + strconv.Itoa(start) + ".0 2.0\n"
	}
	video := ""
	for start := 8; start < 40; start += 2 {
		video += "video " + strconv.Itoa(start) + ".0 2.0\n"
	}
	for name, tc := range map[string]struct {
		files   []string
		dropped int // segments that disappear
	}{
		"long rest":       {files: []string{both + video}},
		"later segments":  {files: []string{both + video, "video 0.0 2.0\n", "video 0.0 2.0\naudio 0.0 2.0\n"}, dropped: 2},
		"nothing in both": {files: []string{both, "video 0.0 2.0\n"}, dropped: 1},
	} {
		t.Run(name, func(t *testing.T) {
			setup := newLiveSetup(t, []fakeRun{{Fragments: 30}}, []fakeRun{{Fragments: 30}})
			setup.site.Probes = []fakeProbe{liveProbe("post_live")}
			setup.request.SegmentDuration = 40 * time.Second
			state := liveState{Next: len(tc.files) + 1, Started: true, Known: true, FromStart: true, Origin: liveBegan, CapturedAt: liveBegan}
			for index, content := range tc.files {
				length := packetEnd(readFakeMedia(setup.writeSegment(index+1, content)), "video")
				state.Pending = append(state.Pending, livePart{
					Sequence: index + 1, Name: liveSegmentName("video", index+1),
					Start: state.End, End: state.End + length, Last: true, liveStreams: streams,
				})
				state.End += length
			}
			setup.writeState(state)
			if result := setup.mustRecord(); !result.Ended || !result.CoverageKnown {
				t.Errorf("result = %+v", result)
			}
			setup.checkTaken(60)
			first := setup.taken[0]
			if packetEnd(first.packets, "video") != 8 || !first.EndedAt.Equal(liveBegan.Add(8*time.Second)) {
				t.Errorf("first segment = %+v", first)
			}
			if got := len(setup.taken); got != len(tc.files)-tc.dropped+2 {
				t.Errorf("%d segments were published", got)
			}
		})
	}
}

// A stream that is missing in the middle of a recording is an error, but the
// segment stays on disk and the next call goes on.
func TestRecordRejectsASegmentWithoutAnAnnouncedStream(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{{Fragments: 12}}, []fakeRun{{Fragments: 12}})
	setup.site.Probes = []fakeProbe{liveProbe("post_live")}
	streams := liveStreams{Video: true, Audio: true, Separate: true}
	setup.writeState(liveState{
		Next: 3, Started: true, Known: true, FromStart: true, Origin: liveBegan, End: 16,
		Pending: []livePart{
			{Sequence: 1, Name: "video-000001.mkv", End: 8, liveStreams: streams},
			{Sequence: 2, Name: "video-000002.mkv", Start: 8, End: 16, liveStreams: streams},
		},
	})
	setup.writeSegment(1, "video 0.0 8.0\n")
	setup.writeSegment(2, "video 0.0 8.0\naudio 0.0 8.0\n")
	if _, err := setup.record(t.Context()); !errors.Is(err, errLiveNoStream) {
		t.Fatalf("error = %v", err)
	}
	if files := setup.files(); len(files) != 2 || !strings.HasPrefix(files[0], "video-000001.mkv.incomplete-") {
		t.Fatalf("files = %q", files)
	}
	result := setup.mustRecord()
	if !result.Ended || result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	// The good segment took the free number, and the numbers have no hole.
	for index, segment := range setup.taken {
		if segment.Sequence != index+1 || segment.Name != liveSegmentName("video", index+1) {
			t.Errorf("segment %d = %+v", index+1, segment.LiveSegment)
		}
	}
	if len(setup.taken) == 0 || !setup.taken[0].StartedAt.Equal(liveBegan.Add(8*time.Second)) {
		t.Errorf("segments = %+v", setup.taken)
	}
}

func TestRenumberKeepsAFileThatIsInTheWay(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, nil, nil)
	setup.request.ResumeSequence = 7
	setup.writeState(liveState{
		Next: 3, Delivered: 0, Started: true, Ended: true, Known: true, Origin: liveBegan,
		Pending: []livePart{{Sequence: 2, Name: "video-000002.mkv", End: 8, liveStreams: liveStreams{Video: true}}},
	})
	setup.writeSegment(1, "video 0.0 1.0\n")
	setup.writeSegment(2, "video 0.0 8.0\n")
	if result := setup.mustRecord(); result.CoverageKnown {
		t.Error("the caller knows segments that the state does not, and still the coverage is called complete")
	}
	if len(setup.taken) != 1 || setup.taken[0].Sequence != 1 || packetEnd(setup.taken[0].packets, "video") != 8 {
		t.Errorf("segments = %+v", setup.taken)
	}
	if files := setup.files(); len(files) != 1 || !strings.HasPrefix(files[0], "video-000001.mkv.old-") {
		t.Errorf("files = %q", files)
	}
	if state := setup.state(); state.Next != 7 {
		t.Errorf("next = %d", state.Next)
	}
}
