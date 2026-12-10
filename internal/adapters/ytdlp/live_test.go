package ytdlp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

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
			sequences = append(sequences, segment.Sequence)
			return os.Remove(segment.Path)
		})
	if err != nil {
		t.Fatal(err)
	}
	if !result.LiveFromStart || !result.Ended || len(sequences) != 2 ||
		sequences[0] != 1 || sequences[1] != 2 || len(result.Files) != 1 ||
		result.Files[0].Name != filepath.Base(chatPath) {
		t.Fatalf("result=%+v sequences=%v", result, sequences)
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
