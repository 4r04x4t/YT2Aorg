package wire

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// ytdlpArgs turns thread and rate-limit settings into yt-dlp options.
func ytdlpArgs(cfg config.Config) []string {
	var args []string
	if n := cfg.Threads.Fragments; n > 1 {
		args = append(args, "--concurrent-fragments", strconv.Itoa(n))
	}
	if rate := cfg.RateLimit.Download; rate > 0 {
		args = append(args, "--limit-rate", strconv.FormatUint(uint64(rate), 10))
	}
	if d := cfg.RateLimit.SleepRequests.Std(); d > 0 {
		args = append(args, "--sleep-requests", seconds(d.Seconds()))
	}
	return args
}

// seconds formats a duration in seconds for yt-dlp.
func seconds(s float64) string {
	return strconv.FormatFloat(s, 'f', -1, 64)
}

// toolEnv puts YT2Aorg's own tool directory first on PATH, so yt-dlp finds
// the Deno and ffmpeg that `yt2aorg setup` installed.
func toolEnv(binDir string) []string {
	path := binDir
	if old := os.Getenv("PATH"); old != "" {
		path += string(os.PathListSeparator) + old
	}
	return []string{fmt.Sprintf("PATH=%s", path)}
}

// ensureDirs creates directories with owner-only permissions.
func ensureDirs(dirs ...string) error {
	for _, d := range dirs {
		if d == "" {
			continue
		}
		if err := os.MkdirAll(filepath.Clean(d), 0o700); err != nil {
			return fmt.Errorf("create %s: %w", d, err)
		}
	}
	return nil
}

// trimVersion shortens a tool's version line for display.
func trimVersion(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 60 {
		return s[:60] + "…"
	}
	return s
}
