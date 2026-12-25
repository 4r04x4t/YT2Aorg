//go:build integration

package ytdlp

import (
	"context"
	"embed"
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// These tests use the real yt-dlp and ffmpeg with a loopback server only:
//
//	go test -tags integration -run IntegrationRecord ./internal/adapters/ytdlp/
//
// YT2AORG_YTDLP and YT2AORG_FFMPEG select other binaries for the recorder.

//go:embed testdata/live_plugins
var livePlugins embed.FS

// realRecording records a liveSite and keeps the segments.
type realRecording struct {
	t       *testing.T
	site    *liveSite
	runner  *Runner
	request ports.LiveRecordRequest
	limits  liveLimits
	take    func(domain.LiveSegment)
	kept    string
	taken   []domain.LiveSegment
}

func newRealRecording(t *testing.T, site *liveSite) *realRecording {
	t.Helper()
	plugins := t.TempDir()
	if err := os.CopyFS(plugins, livePlugins); err != nil {
		t.Fatal(err)
	}
	plugins = filepath.Join(plugins, "testdata", "live_plugins")
	limits := defaultLiveLimits()
	limits.poll = 50 * time.Millisecond
	limits.retryFirst = time.Second
	return &realRecording{
		t: t, site: site, limits: limits, kept: t.TempDir(),
		// More than one fragment at a time would hold back everything until
		// the stream has ended; the recorder has to override the setting.
		runner: realRunner(t, Options{
			FFmpegBinary: os.Getenv("YT2AORG_FFMPEG"),
			ExtraArgs:    []string{"--plugin-dirs", plugins, "--concurrent-fragments", "4"},
		}),
		request: ports.LiveRecordRequest{
			JobID: "job", ID: "watch", URL: site.URL + "/watch", Dir: t.TempDir(),
			SegmentDuration: 10 * time.Second, ResumeSequence: 1,
		},
	}
}

func (r *realRecording) record(ctx context.Context) (ports.LiveRecordResult, error) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	return r.runner.record(ctx, r.request, func(_ context.Context, segment domain.LiveSegment) error {
		kept := filepath.Join(r.kept, segment.Name)
		if err := os.Rename(segment.Path, kept); err != nil {
			return err
		}
		segment.Path = kept
		r.taken = append(r.taken, segment)
		r.request.ResumeSequence = segment.Sequence + 1
		if r.take != nil {
			r.take(segment)
		}
		return nil
	}, r.limits)
}

func (r *realRecording) mustRecord() ports.LiveRecordResult {
	r.t.Helper()
	result, err := r.record(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	return result
}

// checkMedia verifies that every segment has both streams, that they are in
// step, and that the segments cover the stream without a hole.
func (r *realRecording) checkMedia() {
	r.t.Helper()
	if len(r.taken) == 0 {
		r.t.Fatal("nothing was recorded")
	}
	covered := 0.0
	began := r.taken[0].StartedAt
	for index, segment := range r.taken {
		if segment.Sequence != index+1 {
			r.t.Errorf("segment %d has number %d", index+1, segment.Sequence)
		}
		content, err := r.runner.inspectLive(r.t.Context(), segment.Path)
		if err != nil {
			r.t.Fatal(err)
		}
		if content.video == nil || content.audio == nil {
			r.t.Fatalf("segment %d: video %v, audio %v", segment.Sequence, content.video, content.audio)
		}
		start, end := segment.StartedAt.Sub(began).Seconds(), segment.EndedAt.Sub(began).Seconds()
		if start > covered+0.1 {
			r.t.Errorf("segment %d starts at %.2f, but only %.2f is covered", segment.Sequence, start, covered)
		}
		if length := content.longest(); math.Abs(length-(end-start)) > 0.2 {
			r.t.Errorf("segment %d is %.2f s long, reported %.2f to %.2f", segment.Sequence, length, start, end)
		}
		covered = max(covered, start+content.shortest())
		r.checkSync(segment, content.shortest())
	}
	if math.Abs(covered-siteLength) > 0.3 {
		r.t.Errorf("covered %.2f s, want %d", covered, siteLength)
	}
}

// until is the length of the recording in seconds.
func (r *realRecording) until() float64 {
	r.t.Helper()
	if len(r.taken) == 0 {
		r.t.Fatal("nothing was recorded")
	}
	return r.taken[len(r.taken)-1].EndedAt.Sub(r.taken[0].StartedAt).Seconds()
}

var (
	blackEnd   = regexp.MustCompile(`black_end:([0-9.]+)`)
	silenceEnd = regexp.MustCompile(`silence_end: ([0-9.]+)`)
)

// checkSync compares the flashes of a segment with its beeps.
func (r *realRecording) checkSync(segment domain.LiveSegment, length float64) {
	r.t.Helper()
	report := runFFmpeg(r.t, r.kept, "-hide_banner", "-nostdin", "-i", segment.Path,
		"-vf", "blackdetect=d=0.2:pic_th=0.9", "-af", "silencedetect=noise=-30dB:d=0.3", "-f", "null", "-")
	flashes, beeps := times(blackEnd, report), times(silenceEnd, report)
	compared := 0
	for _, flash := range flashes {
		if flash > length-0.2 {
			continue // the end of the shorter stream, not a flash
		}
		closest := math.Inf(1)
		for _, beep := range beeps {
			if math.Abs(beep-flash) < math.Abs(closest-flash) {
				closest = beep
			}
		}
		if math.Abs(closest-flash) > 0.1 {
			r.t.Errorf("segment %d: flash at %.3f, beep at %.3f", segment.Sequence, flash, closest)
		}
		compared++
	}
	if compared == 0 && length > 6 {
		r.t.Errorf("segment %d: no flash found\n%s", segment.Sequence, report)
	}
}

func times(pattern *regexp.Regexp, text string) []float64 {
	var found []float64
	for _, match := range pattern.FindAllStringSubmatch(text, -1) {
		if value, err := strconv.ParseFloat(match[1], 64); err == nil {
			found = append(found, value)
		}
	}
	return found
}

func TestIntegrationRecord(t *testing.T) {
	media := makeLiveMedia(t, siteLength)
	t.Run("group", func(t *testing.T) {
		for name, test := range map[string]func(*testing.T, string){
			"growing stream":       recordGrowingStream,
			"loopback input":       recordThroughLoopback,
			"cancel and resume":    recordAfterCancel,
			"pause":                recordAcrossPause,
			"format disappears":    recordFormatChange,
			"missing fragment":     recordMissingFragment,
			"lost beginning":       recordLostBeginning,
			"audio only":           recordAudioOnly,
			"without a beginning":  recordHLS,
			"announced but absent": recordAbsentStream,
			"many missing":         recordPastAHole,
			"wrong length":         recordWithAWrongLength,
			"sound ends early":     recordOneSidedEnd,
			"two playlists":        recordTwoPlaylists,
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				test(t, media)
			})
		}
	})
}

func recordGrowingStream(t *testing.T, media string) {
	site := newLiveSite(t, media)
	site.backlog, site.total, site.chat = 25, 30, true
	recording := newRealRecording(t, site)
	recording.request.Chat = domain.ChatMessages
	result := recording.mustRecord()
	if !result.Ended || !result.CoverageKnown || !result.LiveFromStart || result.FirstCapturedAt.IsZero() {
		t.Errorf("result = %+v", result)
	}
	recording.checkMedia()
	if len(result.Files) != 1 || result.Files[0].Name != "watch.live_chat.json" {
		t.Fatalf("files = %+v", result.Files)
	}
	chat, err := os.ReadFile(result.Files[0].Path)
	if err != nil || !strings.Contains(string(chat), "message 1") || strings.Count(string(chat), "\n") < 3 {
		t.Errorf("chat = %.300q, %v", chat, err)
	}
	entries, err := os.ReadDir(recording.request.Dir)
	if err != nil || len(entries) != 2 {
		t.Errorf("work directory = %v, %v", entries, err)
	}
}

func recordThroughLoopback(t *testing.T, media string) {
	site := newLiveSite(t, media)
	site.backlog, site.total = 27, 30
	recording := newRealRecording(t, site)
	recording.limits.pipe = newHTTPInput
	if result := recording.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	recording.checkMedia()
}

// The second call must continue near the old end, not fetch everything again.
func recordAfterCancel(t *testing.T, media string) {
	site := newLiveSite(t, media)
	site.backlog, site.total = 15, 30
	recording := newRealRecording(t, site)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	recording.take = func(segment domain.LiveSegment) {
		if segment.Sequence == 2 {
			cancel()
		}
	}
	if _, err := recording.record(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	recording.take = nil
	if result := recording.mustRecord(); !result.Ended || !result.CoverageKnown || !result.LiveFromStart {
		t.Errorf("result = %+v", result)
	}
	recording.checkMedia()
	for _, format := range []string{"V", "A"} {
		if firsts := site.firstRequests(format); len(firsts) < 2 || firsts[0] != 0 || firsts[1] < 2 {
			t.Errorf("downloads of %s begin at fragments %v", format, firsts)
		}
	}
}

// yt-dlp ends with status 0 about 40 seconds after the last fragment.
func recordAcrossPause(t *testing.T, media string) {
	site := newLiveSite(t, media)
	site.backlog, site.pauseAt, site.pause, site.total = 14, 16, 70*time.Second, 30
	recording := newRealRecording(t, site)
	if result := recording.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	recording.checkMedia()
}

func recordFormatChange(t *testing.T, media string) {
	site := newLiveSite(t, media)
	site.backlog, site.total = 10, 30
	site.formats = []string{"V", "A"}
	for number := 12; number < 30; number++ {
		site.gone["A/"+strconv.Itoa(number)] = true
	}
	recording := newRealRecording(t, site)
	recording.take = func(domain.LiveSegment) {
		site.mu.Lock()
		defer site.mu.Unlock()
		site.formats = []string{"V", "B"}
	}
	if result := recording.mustRecord(); !result.Ended {
		t.Errorf("result = %+v", result)
	}
	recording.checkMedia()
}

// The recorder reads yt-dlp's message about it; if the text changes, this fails.
func recordMissingFragment(t *testing.T, media string) {
	site := newLiveSite(t, media)
	site.backlog, site.total = 28, 30
	site.gone["A/10"] = true
	recording := newRealRecording(t, site)
	result := recording.mustRecord()
	if !result.Ended || result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
}

// The recorder also reads yt-dlp's message about streams of more than 5 days.
func recordLostBeginning(t *testing.T, media string) {
	site := newLiveSite(t, media)
	site.backlog, site.total, site.age = 28, 30, 121*time.Hour
	recording := newRealRecording(t, site)
	if result := recording.mustRecord(); !result.Ended || !result.CoverageKnown || result.LiveFromStart {
		t.Errorf("result = %+v", result)
	}
	recording.checkMedia()
}

func recordAudioOnly(t *testing.T, media string) {
	site := newLiveSite(t, media)
	site.backlog, site.total, site.formats = 28, 30, []string{"A"}
	recording := newRealRecording(t, site)
	if result := recording.mustRecord(); !result.Ended || !result.LiveFromStart {
		t.Errorf("result = %+v", result)
	}
	for _, segment := range recording.taken {
		content, err := recording.runner.inspectLive(t.Context(), segment.Path)
		if err != nil || content.video != nil || content.audio == nil {
			t.Errorf("segment %d = %+v, %v", segment.Sequence, content, err)
		}
	}
	if last := recording.taken[len(recording.taken)-1]; math.Abs(last.EndedAt.Sub(recording.taken[0].StartedAt).Seconds()-siteLength) > 0.3 {
		t.Errorf("recorded until %s", last.EndedAt)
	}
}

func recordHLS(t *testing.T, media string) {
	site := newLiveSite(t, media)
	site.backlog, site.total, site.hls = 0, 30, true
	recording := newRealRecording(t, site)
	result := recording.mustRecord()
	if !result.Ended || !result.CoverageKnown || result.LiveFromStart || result.FirstCapturedAt.IsZero() {
		t.Errorf("result = %+v", result)
	}
	recording.checkMedia()
}

// The site announces audio, but the format holds video.
func recordAbsentStream(t *testing.T, media string) {
	swapped := t.TempDir()
	if err := os.CopyFS(swapped, os.DirFS(media)); err != nil {
		t.Fatal(err)
	}
	videos, err := filepath.Glob(filepath.Join(swapped, "chunk-0-*.m4s"))
	if err != nil {
		t.Fatal(err)
	}
	for _, video := range append(videos, filepath.Join(swapped, "init-0.m4s")) {
		name := strings.Replace(filepath.Base(video), "-0", "-1", 1)
		if err := os.Rename(video, filepath.Join(swapped, name)); err != nil {
			t.Fatal(err)
		}
	}
	site := newLiveSite(t, swapped)
	site.backlog, site.total, site.formats = 28, 30, []string{"A"}
	recording := newRealRecording(t, site)
	if _, err := recording.record(t.Context()); err == nil || !strings.Contains(err.Error(), "matches no streams") {
		t.Errorf("error = %v", err)
	}
	if len(recording.taken) != 0 {
		t.Errorf("segments = %+v", recording.taken)
	}
}

// Seven fragments in a row are gone for good. yt-dlp is ended before the next
// one arrives, because every answer takes a while.
func recordPastAHole(t *testing.T, media string) {
	site := newLiveSite(t, media)
	site.backlog, site.total, site.latency = 27, 30, 150*time.Millisecond
	for number := 10; number < 17; number++ {
		site.gone["V/"+strconv.Itoa(number)], site.gone["A/"+strconv.Itoa(number)] = true, true
	}
	recording := newRealRecording(t, site)
	recording.runner.opts.ExtraArgs = append(recording.runner.opts.ExtraArgs, "--retry-sleep", "fragment:0") // saves minutes
	result := recording.mustRecord()
	if !result.Ended || result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	if until := recording.until(); math.Abs(until-siteLength) > 0.3 {
		t.Errorf("recorded until %.2f, want %d", until, siteLength)
	}
	for _, number := range []int{9, 17} { // the last one before and the first one after
		if count := site.requested("V/" + strconv.Itoa(number)); count == 0 {
			t.Errorf("fragment %d was not requested", number)
		}
	}
}

// The site says that fragments last one second, but they last two. The end of
// the stream was missed, and the computed start lies behind it.
func recordWithAWrongLength(t *testing.T, media string) {
	site := newLiveSite(t, media)
	site.backlog, site.total, site.says = 30, 30, 1
	recording := newRealRecording(t, site)
	recording.request.ResumeSequence = 2
	began := time.Now().UTC().Add(-time.Hour)
	if err := writeLiveState(recording.request.Dir, liveState{
		Version: liveStateVersion, VideoID: "watch", Delivered: 1, Next: 2, Started: true, Known: true, FromStart: true,
		Origin: began, CapturedAt: began, Base: siteShift, Open: siteShift + 45, End: siteShift + 45,
		Streams: liveStreams{Video: true, Audio: true, Separate: true},
	}); err != nil {
		t.Fatal(err)
	}
	if result := recording.mustRecord(); !result.Ended || !result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	if len(recording.taken) == 0 {
		t.Fatal("nothing was recorded")
	}
	first, last := recording.taken[0], recording.taken[len(recording.taken)-1]
	if first.StartedAt.After(began.Add(45*time.Second)) || math.Abs(last.EndedAt.Sub(began).Seconds()-siteLength) > 0.3 {
		t.Errorf("recorded %s to %s after the beginning", first.StartedAt.Sub(began), last.EndedAt.Sub(began))
	}
}

// The sound stops after 30 seconds, the picture goes on to the end.
func recordOneSidedEnd(t *testing.T, media string) {
	site := newLiveSite(t, media)
	site.backlog, site.total, site.ends = 28, 30, map[string]int{"A": 15}
	recording := newRealRecording(t, site)
	result := recording.mustRecord()
	if !result.Ended || result.CoverageKnown {
		t.Errorf("result = %+v", result)
	}
	if until := recording.until(); math.Abs(until-siteLength) > 0.3 {
		t.Errorf("recorded until %.2f, want %d", until, siteLength)
	}
	covered := 0.0
	for _, segment := range recording.taken {
		start := segment.StartedAt.Sub(recording.taken[0].StartedAt).Seconds()
		content, err := recording.runner.inspectLive(t.Context(), segment.Path)
		if err != nil || content.video == nil || content.audio == nil && start < siteLength/2-1 {
			t.Fatalf("segment %d from %.1f = %+v, %v", segment.Sequence, start, content, err)
		}
		if start > covered+0.1 {
			t.Errorf("segment %d starts at %.2f, but only %.2f is covered", segment.Sequence, start, covered)
		}
		covered = start + content.video.end
	}
}

// yt-dlp calls the sound of such a stream by its name in the playlist.
func recordTwoPlaylists(t *testing.T, media string) {
	site := newLiveSite(t, media)
	site.backlog, site.total, site.rendition = 0, 30, "hls-audio-Français"
	recording := newRealRecording(t, site)
	if result := recording.mustRecord(); !result.Ended || result.LiveFromStart {
		t.Errorf("result = %+v", result)
	}
	recording.checkMedia()
}
