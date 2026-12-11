//go:build integration

package ytdlp

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestLiveFFmpegProducesSegmentFromSyntheticInput(t *testing.T) {
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	source, err := exec.CommandContext(t.Context(), binary, "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=size=64x64:rate=5", "-t", "1",
		"-c:v", "mpeg2video", "-f", "mpegts", "pipe:1").Output()
	if err != nil {
		t.Fatalf("generate live test input: %v", err)
	}
	request := ports.LiveRecordRequest{
		JobID: "job", ID: "video", Dir: t.TempDir(), ResumeSequence: 1, SegmentDuration: time.Minute,
	}
	path := filepath.Join(request.Dir, "video-000001.mkv")
	cmd := exec.CommandContext(t.Context(), binary, liveFFmpegArgs(request)...)
	cmd.Stdin = bytes.NewReader(source)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("segment synthetic input: %v, %s", err, output)
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() == 0 {
		t.Fatalf("segment not created: %v", err)
	}
}

func TestLiveYtDlpArgumentsParse(t *testing.T) {
	binary, err := exec.LookPath("yt-dlp")
	if err != nil {
		t.Skip("yt-dlp is not installed")
	}
	request := ports.LiveRecordRequest{
		JobID: "job", ID: "video", Dir: t.TempDir(),
		ResumeSequence: 1, SegmentDuration: time.Minute,
	}
	args := append(liveYtDlpArgs(request), "--simulate", "--", "invalid://local-test")
	output, err := exec.CommandContext(t.Context(), binary, args...).CombinedOutput()
	text := string(output)
	if err == nil || !strings.Contains(text, "invalid://local-test") || strings.Contains(text, "Usage:") {
		t.Fatalf("yt-dlp did not parse the live arguments and reach the local invalid URL: %v\n%s", err, text)
	}
}

func TestLiveYtDlpSelectsOnlyCombinedFormats(t *testing.T) {
	binary, err := exec.LookPath("yt-dlp")
	if err != nil {
		t.Skip("yt-dlp is not installed")
	}
	request := ports.LiveRecordRequest{
		JobID: "job", ID: "video", Dir: t.TempDir(),
		ResumeSequence: 1, SegmentDuration: time.Minute,
	}
	for _, test := range []struct {
		name       string
		formats    string
		wantOutput string
		wantError  bool
	}{
		{name: "combined", formats: `{"format_id":"mux","url":"https://example.test/mux.mp4","ext":"mp4","vcodec":"h264","acodec":"aac"},{"format_id":"v","url":"https://example.test/v.mp4","ext":"mp4","vcodec":"h264","acodec":"none"},{"format_id":"a","url":"https://example.test/a.m4a","ext":"m4a","vcodec":"none","acodec":"aac"}`, wantOutput: "mux"},
		{name: "separate only", formats: `{"format_id":"v","url":"https://example.test/v.mp4","ext":"mp4","vcodec":"h264","acodec":"none"},{"format_id":"a","url":"https://example.test/a.m4a","ext":"m4a","vcodec":"none","acodec":"aac"}`, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "info.json")
			info := `{"id":"video","title":"test","extractor":"generic","formats":[` + test.formats + `]}`
			if err := os.WriteFile(path, []byte(info), 0o600); err != nil {
				t.Fatal(err)
			}
			args := append(liveYtDlpArgs(request), "--simulate", "--print", "%(format_id)s", "--load-info-json", path)
			output, err := exec.CommandContext(t.Context(), binary, args...).CombinedOutput()
			if (err != nil) != test.wantError ||
				(!test.wantError && !strings.Contains(string(output), test.wantOutput)) ||
				(test.wantError && !strings.Contains(string(output), "Requested format is not available")) {
				t.Fatalf("format selection: %v, %s", err, output)
			}
		})
	}
}
