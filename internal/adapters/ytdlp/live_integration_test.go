//go:build integration

package ytdlp

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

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
