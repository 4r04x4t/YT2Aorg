package ytdlp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	liveVideoID = "299"
	liveAudioID = "140"
)

// liveBegan is when the fake stream began. It is recent, because the site
// forgets the beginning of a stream after some days.
var liveBegan = time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)

// liveSetup records a fakeSite with short limits.
type liveSetup struct {
	t       *testing.T
	site    fakeSite
	options Options
	request ports.LiveRecordRequest
	limits  liveLimits
	// take, when set, runs before a segment is taken; an error refuses it.
	take func(context.Context, domain.LiveSegment) error

	mu    sync.Mutex
	taken []takenSegment
}

// takenSegment is one segment as the caller saw it.
type takenSegment struct {
	domain.LiveSegment
	packets []fakePacket
}

func quickLimits() liveLimits {
	limits := defaultLiveLimits()
	limits.poll = 5 * time.Millisecond
	limits.silence = time.Minute
	limits.grace = 30 * time.Second
	limits.chatGrace = 30 * time.Second
	limits.replayGrace = 30 * time.Second
	limits.chatRetry = 10 * time.Millisecond
	limits.chatSteady = 50 * time.Millisecond
	limits.startPoll = 10 * time.Millisecond
	limits.retryFirst = 5 * time.Millisecond
	limits.retryMax = 20 * time.Millisecond
	limits.giveUp = 50 * time.Millisecond
	limits.offline = 50 * time.Millisecond
	limits.playlist, limits.stale = 5*time.Millisecond, 500*time.Millisecond
	limits.overlap = 4 * time.Second
	return limits
}

func dashFormat(id, video, audio string) liveFormat {
	return liveFormat{ID: id, Protocol: protocolGenerator, Video: video, Audio: audio, Fragment: 2, Start: true}
}

func separateFormats() []liveFormat {
	return []liveFormat{dashFormat(liveVideoID, "avc1", "none"), dashFormat(liveAudioID, "none", "mp4a")}
}

// quiet is a download that ends the way a live one does: some time after the
// last fragment of both streams, when everything was handed over.
func quiet(fragments int) fakeRun {
	return fakeRun{Fragments: fragments, Together: true}
}

func liveProbe(status string) fakeProbe {
	return fakeProbe{Status: status, Release: liveBegan.Unix(), Formats: separateFormats()}
}

// newLiveSetup is a stream with separate video and audio of 2-second fragments
// that is live once and over afterwards. Segments are 8 seconds long.
func newLiveSetup(t *testing.T, video, audio []fakeRun) *liveSetup {
	t.Helper()
	return &liveSetup{
		t:      t,
		limits: quickLimits(),
		site: fakeSite{
			Dir:    t.TempDir(),
			Probes: []fakeProbe{liveProbe("is_live"), liveProbe("post_live")},
			Formats: map[string]fakeFormat{
				exactFormat(liveVideoID): {Kinds: []string{"video"}, Fragment: 2, Runs: video},
				exactFormat(liveAudioID): {Kinds: []string{"audio"}, Fragment: 2, Runs: audio},
			},
		},
		request: ports.LiveRecordRequest{
			JobID: "job", ID: "video", URL: "https://example.test/live",
			Dir: t.TempDir(), SegmentDuration: 8 * time.Second, ResumeSequence: 1,
		},
	}
}

func (s *liveSetup) runner() *Runner {
	s.t.Helper()
	data, err := json.Marshal(s.site)
	if err != nil {
		s.t.Fatal(err)
	}
	path := filepath.Join(s.site.Dir, "site.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		s.t.Fatal(err)
	}
	options := s.options
	options.Binary, options.FFmpegBinary = os.Args[0], os.Args[0]
	options.Env = append(slices.Clone(options.Env), fakeLiveEnv+"="+path, "GORACE=atexit_sleep_ms=0")
	return New(options)
}

// record runs the recorder like the live archiver: it takes a segment, deletes
// the file and asks for the next number.
func (s *liveSetup) record(ctx context.Context) (ports.LiveRecordResult, error) {
	s.t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	watchdog := time.AfterFunc(3*time.Minute, func() {
		s.t.Errorf("the recorder does not return:\n%s", allStacks())
		cancel()
	})
	defer watchdog.Stop()
	return s.runner().record(ctx, s.request, s.accept, s.limits)
}

func (s *liveSetup) mustRecord() ports.LiveRecordResult {
	s.t.Helper()
	result, err := s.record(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	return result
}

func (s *liveSetup) accept(ctx context.Context, segment domain.LiveSegment) error {
	if s.take != nil {
		if err := s.take(ctx, segment); err != nil {
			return err
		}
	}
	packets := readFakeMedia(segment.Path)
	if err := os.Remove(segment.Path); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.taken = append(s.taken, takenSegment{LiveSegment: segment, packets: packets})
	s.request.ResumeSequence = segment.Sequence + 1
	return nil
}

// reached returns up to which second of the stream one kind of media was
// recorded, and the seconds that are missing before that.
func (s *liveSetup) reached(kind string) (end float64, missing [][2]float64) {
	for _, segment := range s.taken {
		offset := segment.StartedAt.Sub(liveBegan).Seconds()
		for _, packet := range segment.packets {
			if packet.kind != kind {
				continue
			}
			if start := offset + packet.start; start > end+0.01 {
				missing = append(missing, [2]float64{math.Round(end), math.Round(start)})
			}
			end = max(end, offset+packet.start+packet.duration)
		}
	}
	return end, missing
}

// resumeAt makes the next call continue a recording that had reached the given
// second of the stream in one segment.
func (s *liveSetup) resumeAt(end float64) {
	s.t.Helper()
	s.request.ResumeSequence = 2
	s.writeState(liveState{
		Delivered: 1, Next: 2, Started: true, Known: true, FromStart: true,
		Origin: liveBegan, CapturedAt: liveBegan, End: end,
	})
	s.taken = []takenSegment{{
		LiveSegment: domain.LiveSegment{Sequence: 1, StartedAt: liveBegan},
		packets:     []fakePacket{{"video", 0, end}, {"audio", 0, end}},
	}}
}

// checkTaken verifies what must hold for every recording: numbers without a
// hole or a repetition, both streams in each segment, and no missing media.
func (s *liveSetup) checkTaken(until float64) {
	s.t.Helper()
	reached := map[string]float64{}
	for index, segment := range s.taken {
		if segment.Sequence != index+1 {
			s.t.Errorf("segment %d has number %d", index+1, segment.Sequence)
		}
		offset := segment.StartedAt.Sub(liveBegan).Seconds()
		for _, kind := range []string{"video", "audio"} {
			found := false
			for _, packet := range segment.packets {
				if packet.kind != kind {
					continue
				}
				found = true
				if start := offset + packet.start; start > reached[kind]+0.01 {
					s.t.Errorf("segment %d: %s has a gap from %.1f to %.1f", segment.Sequence, kind, reached[kind], start)
				}
				reached[kind] = max(reached[kind], offset+packet.start+packet.duration)
			}
			if !found {
				s.t.Errorf("segment %d has no %s", segment.Sequence, kind)
			}
		}
	}
	for _, kind := range []string{"video", "audio"} {
		if math.Abs(reached[kind]-until) > 0.01 {
			s.t.Errorf("%s ends at %.1f, want %.1f", kind, reached[kind], until)
		}
	}
	if s.t.Failed() && len(s.taken) < 12 {
		s.explain()
	}
}

// explain logs what the recorder did, for a failed test.
func (s *liveSetup) explain() {
	s.t.Helper()
	for _, segment := range s.taken {
		s.t.Logf("segment %d from %.1f to %.1f: %v", segment.Sequence,
			segment.StartedAt.Sub(liveBegan).Seconds(), segment.EndedAt.Sub(liveBegan).Seconds(), segment.packets)
	}
	for _, tool := range []string{"yt-dlp", "ffmpeg"} {
		for _, call := range s.calls(tool) {
			s.t.Logf("%s %q", tool, call.Args)
		}
	}
	s.t.Logf("state %+v", s.state())
}

// calls returns the started processes of one tool.
func (s *liveSetup) calls(tool string) []fakeCall {
	s.t.Helper()
	file, err := os.Open(filepath.Join(s.site.Dir, tool+".jsonl")) //nolint:gosec // G304: log of this test
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	var calls []fakeCall
	lines := bufio.NewScanner(file)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var call fakeCall
		if err := json.Unmarshal(lines.Bytes(), &call); err != nil {
			s.t.Fatal(err)
		}
		calls = append(calls, call)
	}
	return calls
}

func (s *liveSetup) callsWith(tool, arg string) []fakeCall {
	s.t.Helper()
	return slices.DeleteFunc(s.calls(tool), func(call fakeCall) bool { return !slices.Contains(call.Args, arg) })
}

func (s *liveSetup) probes() int { return len(s.callsWith("yt-dlp", "--print")) }

func (s *liveSetup) downloads() []fakeCall { return s.callsWith("yt-dlp", "--fragment-retries") }

func (s *liveSetup) recordings() []fakeCall { return s.callsWith("ffmpeg", "-segment_time") }

// starts returns how many fragments each download skipped, in no order. A
// process that was stopped at once may be missing.
func (s *liveSetup) starts() []int {
	s.t.Helper()
	logs, err := filepath.Glob(filepath.Join(s.site.Dir, "begun-*"))
	if err != nil {
		s.t.Fatal(err)
	}
	var starts []int
	for _, log := range logs {
		data, err := os.ReadFile(log) //nolint:gosec // G304: log of this test
		if err != nil {
			s.t.Fatal(err)
		}
		if done, err := strconv.Atoi(string(data)); err == nil {
			starts = append(starts, done)
		}
	}
	return starts
}

// files lists the work directory without the state file.
func (s *liveSetup) files() []string {
	s.t.Helper()
	entries, err := os.ReadDir(s.request.Dir)
	if err != nil {
		s.t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if entry.Name() != liveStateName {
			names = append(names, entry.Name())
		}
	}
	return names
}

func (s *liveSetup) state() liveState {
	s.t.Helper()
	state, err := readLiveState(filepath.Join(s.request.Dir, liveStateName))
	if err != nil {
		s.t.Fatal(err)
	}
	return state
}

func (s *liveSetup) writeState(state liveState) {
	s.t.Helper()
	state.Version, state.VideoID = liveStateVersion, s.request.ID
	if err := writeLiveState(s.request.Dir, state); err != nil {
		s.t.Fatal(err)
	}
}

func (s *liveSetup) writeSegment(sequence int, content string) string {
	s.t.Helper()
	path := filepath.Join(s.request.Dir, liveSegmentName(s.request.ID, sequence))
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		s.t.Fatal(err)
	}
	return path
}

// fakeMedia is one stream of a segment, in packets of 2 seconds.
func fakeMedia(kind string, until int) string {
	var text strings.Builder
	for start := 0; start < until; start += 2 {
		fmt.Fprintf(&text, "%s %d.0 2.0\n", kind, start)
	}
	return text.String()
}

func allStacks() []byte {
	stacks := make([]byte, 1<<20)
	return stacks[:runtime.Stack(stacks, true)]
}

// checkNothingLeft verifies that no goroutine and no process of the recorder
// is left. It must not run in parallel with other tests.
func (s *liveSetup) checkNothingLeft(goroutines int) {
	s.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for runtime.NumGoroutine() > goroutines {
		if time.Now().After(deadline) {
			s.t.Fatalf("goroutines: %d, want %d\n%s", runtime.NumGoroutine(), goroutines, allStacks())
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, tool := range []string{"yt-dlp", "ffmpeg"} {
		for _, call := range s.calls(tool) {
			for processAlive(call.Pid) {
				if time.Now().After(deadline) {
					s.t.Fatalf("%s %d is still running: %q", tool, call.Pid, call.Args)
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
	}
	for _, name := range s.files() {
		if strings.HasPrefix(name, "work-") || strings.HasPrefix(name, ".live-") {
			s.t.Errorf("%s was left behind", name)
		}
	}
}
