package ytdlp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestLiveFFmpegRejectsSingleStreamInput(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	for _, tc := range []struct {
		name       string
		video      bool
		audio      bool
		wantOutput bool
	}{
		{name: "video and audio", video: true, audio: true, wantOutput: true},
		{name: "video only", video: true},
		{name: "audio only", audio: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			args := []string{"-hide_banner", "-loglevel", "error"}
			if tc.video {
				args = append(args, "-f", "lavfi", "-i", "testsrc=size=64x64:rate=5")
			}
			if tc.audio {
				args = append(args, "-f", "lavfi", "-i", "sine=frequency=1000")
			}
			args = append(args, "-t", "1")
			if tc.video {
				args = append(args, "-c:v", "mpeg2video")
			}
			if tc.audio {
				args = append(args, "-c:a", "mp2")
			}
			args = append(args, "-f", "mpegts", "pipe:1")
			fixture := exec.CommandContext(ctx, ffmpeg, args...) //nolint:gosec // test executable and fixed arguments
			var media, fixtureErr bytes.Buffer
			fixture.Stdout, fixture.Stderr = &media, &fixtureErr
			if err := fixture.Run(); err != nil {
				t.Fatalf("create fixture: %v: %s", err, fixtureErr.String())
			}
			request := ports.LiveRecordRequest{
				ID: "video", Dir: t.TempDir(), SegmentDuration: time.Minute, ResumeSequence: 1,
			}
			cmd := exec.CommandContext(ctx, ffmpeg, liveFFmpegArgs(request)...) //nolint:gosec // test executable and generated arguments
			cmd.Stdin = &media
			output, err := cmd.CombinedOutput()
			if (err == nil) != tc.wantOutput {
				t.Fatalf("ffmpeg error = %v, output = %s", err, output)
			}
			segments, err := closedLiveSegments(request.Dir, request.ID)
			if err != nil {
				t.Fatal(err)
			}
			if (len(segments) > 0) != tc.wantOutput {
				t.Fatalf("segments = %+v, want output %t", segments, tc.wantOutput)
			}
			if tc.wantOutput {
				for _, stream := range []string{"0:v:1", "0:a:1"} {
					check := exec.CommandContext(ctx, ffmpeg, //nolint:gosec // test executable and generated arguments
						"-v", "error", "-i", segments[0].path, "-map", stream, "-f", "null", "-")
					if output, err := check.CombinedOutput(); err == nil {
						t.Fatalf("unexpected duplicate stream %s: %s", stream, output)
					}
				}
			}
		})
	}
}

func TestRecordPipesYtDlpIntoSegmentingFFmpeg(t *testing.T) {
	t.Parallel()

	request := ports.LiveRecordRequest{
		JobID: "job", ID: "video", URL: "https://example.test/live",
		Dir: t.TempDir(), SegmentDuration: 30 * time.Minute, ResumeSequence: 1,
		Chat: domain.ChatMessages,
	}
	chatPath := filepath.Join(request.Dir, "video.live_chat.json")
	if err := os.WriteFile(chatPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := fakeLiveRunner(t, fakeFFmpegConfig{Segments: 2})
	var sequences []int
	result, err := runner.Record(t.Context(), request,
		func(_ context.Context, segment domain.LiveSegment) error {
			if segment.CoverageKnown || segment.LiveFromStart || !segment.CapturedAt.IsZero() {
				t.Fatalf("recorder invented segment coverage: %+v", segment)
			}
			sequences = append(sequences, segment.Sequence)
			return os.Remove(segment.Path)
		})
	if err != nil {
		t.Fatal(err)
	}
	if result.CoverageKnown || result.LiveFromStart || !result.FirstCapturedAt.IsZero() ||
		!result.Ended || len(sequences) != 2 ||
		sequences[0] != 1 || sequences[1] != 2 || len(result.Files) != 1 ||
		result.Files[0].Name != filepath.Base(chatPath) {
		t.Fatalf("result=%+v sequences=%v", result, sequences)
	}
}

func TestRecordPreservesUnrecoveredSegment(t *testing.T) {
	request := liveTestRequest(t)
	path := filepath.Join(request.Dir, request.ID+"-000001.mkv")
	if err := os.WriteFile(path, []byte("unrecovered"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := fakeLiveRunner(t, fakeFFmpegConfig{Segments: 1})
	_, err := runner.Record(t.Context(), request, func(context.Context, domain.LiveSegment) error {
		t.Fatal("unrecovered segment was reported as newly recorded")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "unrecovered segment") {
		t.Fatalf("record with leftover file = %v", err)
	}
	content, err := os.ReadFile(path) // #nosec G304 -- path is under t.TempDir
	if err != nil || string(content) != "unrecovered" {
		t.Fatalf("leftover segment was changed: %q, %v", content, err)
	}
}

func TestRecordPropagatesFFmpegAndCallbackFailures(t *testing.T) {
	t.Parallel()

	t.Run("ffmpeg", func(t *testing.T) {
		runner := fakeLiveRunner(t, fakeFFmpegConfig{Exit: 4, Stderr: "mux failed"})
		_, err := runner.Record(t.Context(), liveTestRequest(t),
			func(context.Context, domain.LiveSegment) error { return nil })
		if err == nil {
			t.Fatal("ffmpeg failure ignored")
		}
	})

	t.Run("segment callback", func(t *testing.T) {
		runner := fakeLiveRunner(t, fakeFFmpegConfig{Segments: 1})
		callbackErr := errors.New("append failed")
		_, err := runner.Record(t.Context(), liveTestRequest(t),
			func(context.Context, domain.LiveSegment) error { return callbackErr })
		if !errors.Is(err, callbackErr) {
			t.Fatalf("callback error = %v", err)
		}
	})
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

func TestValidateLiveRequestAcceptsPortableVideoIDs(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"abcdefghijk", "clip-123_45", "clip.v1", "COM10", "árvíz123"} {
		t.Run(id, func(t *testing.T) {
			request := ports.LiveRecordRequest{
				JobID: "job", ID: id, URL: "https://example.test/live",
				Dir: "work", SegmentDuration: time.Minute, ResumeSequence: 1,
			}
			if err := validateLiveRequest(request); err != nil {
				t.Fatalf("portable ID rejected: %v", err)
			}
		})
	}
}

func TestLiveTemplatesEscapeWorkDirectory(t *testing.T) {
	dir := filepath.Join("work %(title)s", "100%")
	request := ports.LiveRecordRequest{
		ID: "video", Dir: dir, SegmentDuration: time.Minute,
		ResumeSequence: 1, Chat: domain.ChatMessages,
	}
	escapedDir := filepath.Join("work %%(title)s", "100%%")
	ytArgs := liveYtDlpArgs(request)
	wantSubtitle := "subtitle:" + filepath.Join(escapedDir, "video.%(ext)s")
	found := false
	for _, arg := range ytArgs {
		if arg == wantSubtitle {
			found = true
		}
	}
	if !found {
		t.Errorf("yt-dlp args %q lack subtitle template %q", ytArgs, wantSubtitle)
	}
	ffArgs := liveFFmpegArgs(request)
	wantSegment := filepath.Join(escapedDir, "video-%06d.mkv")
	if got := ffArgs[len(ffArgs)-1]; got != wantSegment {
		t.Errorf("ffmpeg template = %q, want %q", got, wantSegment)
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
		request := ports.LiveRecordRequest{ID: id, Dir: "parent", SegmentDuration: time.Minute}
		pattern := liveFFmpegArgs(request)
		output := pattern[len(pattern)-1]
		if filepath.Dir(output) != "parent" || strings.Count(output, "%") != 1 {
			t.Fatalf("unsafe segment template for ID %q: %q", id, output)
		}
	})
}

func fakeLiveRunner(t *testing.T, ffmpeg fakeFFmpegConfig) *Runner {
	t.Helper()
	dir := t.TempDir()
	ffmpeg.Log = filepath.Join(dir, "ffmpeg.jsonl")
	data, err := json.Marshal(ffmpeg)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "ffmpeg.json")
	if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	runner, _ := newFake(t, fakeConfig{Default: fakeResponse{Stdout: "stream"}}, Options{
		FFmpegBinary: os.Args[0],
		FFmpegEnv: []string{
			fakeFFmpegEnv + "=" + cfgPath,
			"GORACE=atexit_sleep_ms=0",
		},
	})
	return runner
}

func liveTestRequest(t *testing.T) ports.LiveRecordRequest {
	t.Helper()
	return ports.LiveRecordRequest{
		JobID: "job", ID: "video", URL: "https://example.test/live",
		Dir: t.TempDir(), SegmentDuration: 30 * time.Minute, ResumeSequence: 1,
	}
}
