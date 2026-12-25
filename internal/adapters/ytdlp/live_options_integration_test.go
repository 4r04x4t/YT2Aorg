//go:build integration

package ytdlp

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The real yt-dlp must accept every set of options the recorder uses.
func TestIntegrationLiveArgumentsReachURLValidation(t *testing.T) {
	media := liveMediaArgs(exactFormat("299"), true, liveHole{}.patience())
	for name, args := range map[string][]string{
		"probe":          liveProbeArgs(true, false),
		"probe upcoming": liveProbeArgs(false, true),
		"pipe":           append(media, livePipeOutput()...),
		"files":          append(media, spoolOutput()...),
		"past a hole":    liveMediaArgs(exactFormat("hls-audio-Français"), true, liveHole{rounds: 2}.patience()),
		"past a big one": liveMediaArgs(exactFormat("299"), true, liveHole{rounds: 4}.patience()),
		"chat":           liveChatArgs(true),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			runner := realRunner(t, Options{})
			args = oneFragmentAtATime(append(args, "--", "unsupported-not-a-url"))
			cmd := exec.CommandContext(ctx, runner.opts.Binary, args...) //nolint:gosec // configured binary and argv
			cmd.Dir = t.TempDir()
			output, err := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			if err == nil || !strings.Contains(string(output), "is not a valid URL") {
				t.Fatalf("yt-dlp did not reach URL validation: err=%v output=%s", err, output)
			}
		})
	}
}
