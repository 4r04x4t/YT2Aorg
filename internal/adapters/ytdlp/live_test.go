package ytdlp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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

func TestRecordMaterializesStoredCookies(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		response fakeResponse
		cancel   bool
		wantErr  bool
	}{
		{name: "success", response: fakeResponse{Stdout: "stream"}},
		{name: "process failure", response: fakeResponse{Exit: 2}, wantErr: true},
		{name: "cancellation", response: fakeResponse{Sleep: "10s"}, cancel: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, fake := fakeLiveRunnerWithConfig(t, fakeFFmpegConfig{}, fakeConfig{
				Default: tc.response, CaptureCookies: true,
			})
			request := liveTestRequest(t)
			request.Fetch.CookieData = []byte("private cookie content")
			ctx := t.Context()
			if tc.cancel {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, time.Second)
				defer cancel()
			}
			_, err := runner.Record(ctx, request, func(context.Context, domain.LiveSegment) error { return nil })
			if (err != nil) != tc.wantErr {
				t.Fatalf("Record error = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.cancel && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Record error = %v, want deadline exceeded", err)
			}
			records := fake.readLog(fake.log + ".cookies.config")
			if len(records) != 1 || len(records[0]) != 3 ||
				records[0][1] != string(request.Fetch.CookieData) ||
				(runtime.GOOS != "windows" && records[0][2] != "384") {
				t.Fatalf("cookie capture = %v", records)
			}
			if _, err := os.Stat(records[0][0]); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("cookie file remains after recording: %v", err)
			}
		})
	}
}

func TestRecordDoesNotExposeApplicationSecrets(t *testing.T) {
	keys := []string{"YT2AORG_TELEGRAM_TOKEN", "YT2AORG_SECRET_KEY", "IA_ACCESS_KEY_ID", "IA_SECRET_ACCESS_KEY"}
	for _, key := range keys {
		t.Setenv(key, "private-value")
	}
	for _, process := range []string{"yt-dlp", "ffmpeg"} {
		t.Run(process, func(t *testing.T) {
			yt := fakeConfig{Default: fakeResponse{Stdout: "stream"}}
			ff := fakeFFmpegConfig{}
			if process == "yt-dlp" {
				yt.Default.RejectEnv = keys
			} else {
				ff.RejectEnv = keys
			}
			runner, _ := fakeLiveRunnerWithConfig(t, ff, yt)
			runner.opts.Env = append(runner.opts.Env, "YT2AORG_SECRET_KEY=explicit-secret")
			runner.opts.FFmpegEnv = append(runner.opts.FFmpegEnv, "IA_SECRET_ACCESS_KEY=explicit-secret")
			_, err := runner.Record(t.Context(), liveTestRequest(t),
				func(context.Context, domain.LiveSegment) error { return nil })
			if err != nil {
				t.Fatalf("record with protected environment: %v", err)
			}
		})
	}
}

func TestRecordReportsProxyCleanupFailureAfterSegment(t *testing.T) {
	runner, _ := fakeLiveRunnerWithConfig(t, fakeFFmpegConfig{Segments: 1}, fakeConfig{
		Default: fakeResponse{Stdout: "stream", BreakConfigCleanup: true},
	})
	runner.opts.TempDir = t.TempDir()
	request := liveTestRequest(t)
	request.Fetch.Proxy = secretProxy
	segments := 0
	_, err := runner.Record(t.Context(), request, func(_ context.Context, segment domain.LiveSegment) error {
		segments++
		return os.Remove(segment.Path)
	})
	if err == nil || !strings.Contains(err.Error(), "remove private yt-dlp config") || segments != 1 {
		t.Fatalf("Record error = %v, segments = %d", err, segments)
	}
	if strings.Contains(err.Error(), runner.opts.TempDir) || strings.Contains(err.Error(), secretPassword) {
		t.Fatalf("cleanup error leaks a path or secret: %v", err)
	}
}

func TestRecordRedactsCookiePathAndProxyFromErrors(t *testing.T) {
	runner, fake := fakeLiveRunnerWithConfig(t, fakeFFmpegConfig{}, fakeConfig{
		Default: fakeResponse{
			Exit: 1, StderrArg: "--cookies",
			Stderr: "ERROR: failed to connect to proxy.example:8080\n",
		},
		CaptureCookies: true,
	})
	request := liveTestRequest(t)
	request.Fetch.CookieData = []byte(".example.test\tTRUE\t/\tTRUE\t0\tSID\tsecret-cookie\n")
	request.Fetch.Proxy = "http://proxy.example:8080"
	_, err := runner.Record(t.Context(), request, func(context.Context, domain.LiveSegment) error { return nil })
	records := fake.readLog(fake.log + ".cookies.config")
	if err == nil || len(records) != 1 || len(records[0]) != 3 {
		t.Fatalf("record error or cookie capture missing: %v", err)
	}
	for _, private := range []string{records[0][0], "proxy.example", "secret-cookie"} {
		if strings.Contains(err.Error(), private) {
			t.Fatalf("record error exposed private data: %v", err)
		}
	}
}

func fakeLiveRunner(t *testing.T, ffmpeg fakeFFmpegConfig) *Runner {
	t.Helper()
	runner, _ := fakeLiveRunnerWithConfig(t, ffmpeg, fakeConfig{Default: fakeResponse{Stdout: "stream"}})
	return runner
}

func fakeLiveRunnerWithConfig(t *testing.T, ffmpeg fakeFFmpegConfig, yt fakeConfig) (*Runner, *fake) {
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
	runner, fake := newFake(t, yt, Options{
		FFmpegBinary: os.Args[0],
		FFmpegEnv: []string{
			fakeFFmpegEnv + "=" + cfgPath,
			"GORACE=atexit_sleep_ms=0",
		},
	})
	return runner, fake
}

func liveTestRequest(t *testing.T) ports.LiveRecordRequest {
	t.Helper()
	return ports.LiveRecordRequest{
		JobID: "job", ID: "video", URL: "https://example.test/live",
		Dir: t.TempDir(), SegmentDuration: 30 * time.Minute, ResumeSequence: 1,
	}
}
