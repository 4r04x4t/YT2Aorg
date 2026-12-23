package ytdlp

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestValidateLiveRequest(t *testing.T) {
	t.Parallel()
	valid := ports.LiveRecordRequest{
		JobID: "job", ID: "video", URL: "https://example.test/live",
		Dir: "work", SegmentDuration: time.Minute, ResumeSequence: 1,
	}
	for _, id := range []string{"abcdefghijk", "clip-123_45", "clip.v1", "COM10", "árvíz123"} {
		request := valid
		request.ID = id
		if err := validateLiveRequest(request); err != nil {
			t.Errorf("portable ID %q rejected: %v", id, err)
		}
	}
	for name, change := range map[string]func(*ports.LiveRecordRequest){
		"job":      func(r *ports.LiveRecordRequest) { r.JobID = "" },
		"URL":      func(r *ports.LiveRecordRequest) { r.URL = "" },
		"dir":      func(r *ports.LiveRecordRequest) { r.Dir = "" },
		"duration": func(r *ports.LiveRecordRequest) { r.SegmentDuration = 0 },
		"sequence": func(r *ports.LiveRecordRequest) { r.ResumeSequence = 0 },
	} {
		request := valid
		change(&request)
		if err := validateLiveRequest(request); err == nil {
			t.Errorf("request without a valid %s accepted", name)
		}
	}
}

func TestLiveMediaArguments(t *testing.T) {
	t.Parallel()
	args := oneFragmentAtATime(append(liveMediaArgs(exactFormat("299"), true, liveHole{}.patience()), "--concurrent-fragments", "4", "--", "url"))
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--live-from-start", `-f b*[format_id="299"]`, "--retries infinite", "--retry-sleep http:exp=1:30",
		"--fragment-retries 5", "--concurrent-fragments 4 --concurrent-fragments 1 -- url",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("arguments %q lack %q", joined, want)
		}
	}
	for _, unwanted := range []string{"--write-subs", "--wait-for-video", "--abort-on-unavailable-fragments"} {
		if slices.Contains(args, unwanted) {
			t.Errorf("arguments contain %s", unwanted)
		}
	}
	if !slices.Contains(liveMediaArgs("x", false, livePatience{}), "--no-live-from-start") {
		t.Error("the beginning is requested although the site has none")
	}
}

// yt-dlp names HLS renditions after the text in the playlist.
func TestLiveFormatIDs(t *testing.T) {
	t.Parallel()
	for id, usable := range map[string]bool{
		"299": true, "hls-audio-Français": true, "720p@60:a~b": true, "1]/b[x": true, "audio 2": true, "it's": true,
		"": false, `a"b`: false, `a\`: false, "a\nb": false, "a\u0085b": false,
	} {
		if usableFormatID(id) != usable {
			t.Errorf("format ID %q: usable = %t", id, !usable)
		}
	}
}

func TestLiveFFmpegArguments(t *testing.T) {
	t.Parallel()
	cut := liveCut{
		dir: filepath.Join("work %(title)s", "100%"), id: "video", keepClock: true, from: 12.5,
		inputs: [][]string{{"-i", "pipe:0"}, {"-i", "pipe:3"}}, maps: []string{"0:v:0", "1:a:0"},
		length: 30 * time.Minute, sequence: 3,
	}
	args := liveFFmpegArgs(cut)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-copyts -i pipe:0 -i pipe:3 -map 0:v:0 -map 1:a:0 -c copy -ss 12.5 -f segment",
		"-segment_time 1800", "-segment_start_number 3", "-segment_list pipe:1",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("arguments %q lack %q", joined, want)
		}
	}
	if want := filepath.Join("work %%(title)s", "100%%", "video-%06d.mkv"); args[len(args)-1] != want {
		t.Errorf("template = %q, want %q", args[len(args)-1], want)
	}
	cut.keepClock, cut.from = false, 0
	if args := liveFFmpegArgs(cut); slices.Contains(args, "-copyts") || slices.Contains(args, "-ss") {
		t.Errorf("arguments = %q", args)
	}
}

func FuzzLiveVideoID(f *testing.F) {
	for _, id := range []string{"abcdefghijk", "../escape", `..\escape`, "video%(title)s", "COM¹"} {
		f.Add(id)
	}
	f.Fuzz(func(t *testing.T, id string) {
		if !validLiveID(id) {
			return
		}
		pattern := liveFFmpegArgs(liveCut{id: id, dir: "parent", length: time.Minute})
		output := pattern[len(pattern)-1]
		if filepath.Dir(output) != "parent" || strings.Count(output, "%") != 1 {
			t.Fatalf("unsafe segment template for ID %q: %q", id, output)
		}
	})
}

func TestLivePlanStreams(t *testing.T) {
	t.Parallel()
	https := func(id, video, audio string) liveFormat {
		return liveFormat{ID: id, Protocol: "https", Video: video, Audio: audio}
	}
	hls := func(id, video, audio string) liveFormat {
		return liveFormat{ID: id, Protocol: "m3u8_native", Video: video, Audio: audio}
	}
	for name, tc := range map[string]struct {
		plan     livePlan
		maps     string
		separate bool
		streams  liveStreams
	}{
		"dash":        {livePlan{live: true, formats: separateFormats()}, "0:v:0 1:a:0", true, liveStreams{true, true, true}},
		"video files": {livePlan{formats: []liveFormat{https("1", "vp9", "none"), https("2", "none", "opus")}}, "0:v:0 1:a:0", true, liveStreams{true, true, true}},
		"live files":  {livePlan{live: true, formats: []liveFormat{https("1", "vp9", "none"), https("2", "none", "opus")}}, "0:v:0 0:a:0", false, liveStreams{Video: true, Audio: true}},
		"hls pair":    {livePlan{live: true, formats: []liveFormat{hls("1", "avc1", "none"), hls("2", "none", "mp4a")}}, "0:v:0 0:a:0", false, liveStreams{Video: true, Audio: true}},
		"one format":  {livePlan{live: true, formats: []liveFormat{hls("1", "avc1", "mp4a")}}, "0:v:0 0:a:0", false, liveStreams{Video: true, Audio: true}},
		"audio":       {livePlan{live: true, formats: []liveFormat{hls("1", "none", "mp4a")}}, "0:a:0", false, liveStreams{Audio: true}},
		"unknown":     {livePlan{live: true, formats: []liveFormat{hls("1", "", "")}}, "0:v:0? 0:a:0?", false, liveStreams{}},
	} {
		if got := strings.Join(tc.plan.maps(), " "); got != tc.maps {
			t.Errorf("%s: maps = %q, want %q", name, got, tc.maps)
		}
		if tc.plan.separate() != tc.separate || tc.plan.streams() != tc.streams {
			t.Errorf("%s: separate = %t, streams = %+v", name, tc.plan.separate(), tc.plan.streams())
		}
	}
}

func TestLiveSegmentFilesAreOrdered(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, name := range []string{
		"video-000012.mkv", "video-000002.mkv", "video-000001.mkv", "other.mkv", "video-3.mkv",
		"video-000004.mkv.repair", "video--00005.mkv", "video-abc.mkv",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := liveSegmentFiles(dir, "video")
	if err != nil {
		t.Fatal(err)
	}
	var sequences []int
	for _, file := range files {
		sequences = append(sequences, file.sequence)
	}
	if !slices.Equal(sequences, []int{1, 2, 12}) {
		t.Errorf("sequences = %v", sequences)
	}
	if files, err := liveSegmentFiles(filepath.Join(dir, "missing"), "video"); files != nil || err != nil {
		t.Errorf("missing directory: %v, %v", files, err)
	}
}

func TestLiveLinesSurviveAnything(t *testing.T) {
	t.Parallel()
	var got []string
	lines := &liveLines{fn: func(line string) { got = append(got, line) }}
	long := strings.Repeat("y", 3*liveLineLimit)
	for _, chunk := range []string{"one\ntw", "o\r\nthree\r", long, long + "\nend"} {
		if n, err := lines.Write([]byte(chunk)); n != len(chunk) || err != nil {
			t.Fatalf("write = %d, %v", n, err)
		}
	}
	lines.flush()
	if want := []string{"one", "two", "three", long[:liveLineLimit], "end"}; !slices.Equal(got, want) {
		t.Errorf("lines = %.60q", got)
	}
}

// Fragments of exactly three seconds are complete. The difference of two times
// can come out a little larger than it is, depending on the times themselves and
// on the processor, because some round the steps of a calculation together.
func TestLiveContentAllowsPausesOfExactlyTheLimit(t *testing.T) {
	t.Parallel()
	for step, want := range map[int]bool{3000: false, 3001: false, 3002: true, 6000: true} {
		for first := range 1000 {
			output := "#tb 0: 1/1000\n#media_type 0: video\n"
			for number := range 12 {
				output += fmt.Sprintf("0, %d, %d, 40, 1, 0x0\n", first+number*step, first+number*step)
			}
			if got := parsePackets(output).gap(); got != want {
				t.Fatalf("packets every %d ms from %d ms on: gap = %t, want %t", step, first, got, want)
			}
		}
	}
	for _, limit := range []float64{liveEven, liveGap, liveSkew} {
		if longer(math.Nextafter(limit, math.Inf(1)), limit) || !longer(limit+0.002, limit) {
			t.Errorf("the limit of %.0f s is not compared with the precision of the times", limit)
		}
	}
}

func parsePackets(output string) liveContent {
	var parser framecrcParser
	for line := range strings.Lines(output) {
		parser.line(strings.TrimRight(line, "\n"))
	}
	return parser.content()
}

func TestFramecrcParser(t *testing.T) {
	t.Parallel()
	content := parsePackets("#software: Lavf63\n#tb 0: 1/1000\n#media_type 0: video\n#tb 1: 1/48000\n#media_type 1: audio\n" +
		"0,       -80,          0,       40,    15901, 0x2387dbe5, F=0x0\n" +
		"1,         0,          0,    96000,        4, 0x00e1005a\n" +
		"0,      3000,       3080,       40,    15901, 0x2387dbe5\nnonsense\n0, a, b, c\n1, 0, NOPTS, 1\n")
	if content.video == nil || content.audio == nil {
		t.Fatalf("content = %+v", content)
	}
	if math.Abs(content.shortest()-2) > 1e-9 || math.Abs(content.longest()-3.12) > 1e-9 || !content.gap() {
		t.Errorf("content = %+v %+v", content.video, content.audio)
	}
	if content.lacks(liveStreams{Video: true, Audio: true}) {
		t.Error("streams were not recognized")
	}
	if content := parsePackets("#media_type 0: video\n#tb 0: 1/0\n"); !content.lacks(liveStreams{Video: true}) {
		t.Error("a stream without packets counts as present")
	}
}

func FuzzFramecrcParser(f *testing.F) {
	f.Add("#tb 0: 1/1000\n#media_type 0: video\n0, 1, 2, 3, 4, 0x0\n")
	f.Add("#tb 0: /\n#media_type\n0,,,\n")
	f.Fuzz(func(_ *testing.T, output string) {
		content := parsePackets(output)
		_ = content.gap()
		_ = content.longest() - content.shortest()
	})
}

func FuzzSegmentList(f *testing.F) {
	f.Add("video-000001.mkv,0.000000,8.000000")
	f.Add(`"video-000001.mkv",x,`)
	f.Fuzz(func(t *testing.T, line string) {
		if entry, ok := parseListEntry(line, "video"); ok && strings.Count(line, ",") != 2 {
			t.Fatalf("%q parsed as %+v", line, entry)
		}
	})
}

// The state decides what is published, so a crash must never leave half of it
// and other users must not see it.
func TestLiveLedgerIsPrivateAndReplacedAtOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ledger, found, err := openLiveLedger(dir, "video")
	if err != nil || found {
		t.Fatalf("new ledger: %t, %v", found, err)
	}
	change := ledger.watch()
	if err := ledger.update(func(s *liveState) {
		s.Next, s.Pending = 2, []livePart{{Sequence: 1, Name: "video-000001.mkv", liveStreams: liveStreams{Audio: true}}}
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-change:
	default:
		t.Error("nobody was told about the change")
	}
	info, err := os.Stat(filepath.Join(dir, liveStateName))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode())
	}
	again, found, err := openLiveLedger(dir, "video")
	if err != nil || !found || again.waiting() != 1 || !again.snapshot().Pending[0].Audio {
		t.Fatalf("reopened: %t, %v, %+v", found, err, again.snapshot())
	}
	if _, found, err := openLiveLedger(dir, "other"); found || err == nil {
		t.Errorf("the state of another video was used: %t, %v", found, err)
	}
}

func TestLiveLedgerReportsAFailedWrite(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ledger, _, err := openLiveLedger(dir, "video")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := ledger.update(func(*liveState) {}); err == nil {
		t.Error("a state that cannot be saved was accepted")
	}
}
