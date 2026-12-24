//go:build integration

package ytdlp

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestIntegrationLiveArgumentsReachURLValidation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	runner := realRunner(t, Options{})
	args := liveYtDlpArgs(ports.LiveRecordRequest{ID: "video", Dir: t.TempDir()})
	args = append(args, "--simulate", "--", "unsupported-not-a-url")
	cmd := exec.CommandContext(ctx, runner.opts.Binary, args...) //nolint:gosec // configured binary and argv
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
	if err == nil || !strings.Contains(string(output), "is not a valid URL") {
		t.Fatalf("yt-dlp did not reach URL validation: err=%v output=%s", err, output)
	}
}
