//go:build journeys && linux

package journeys

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// mediaDir holds the media files inside the kit.
const mediaDir = "media"

// The files that makeMedia writes.
const (
	videoOnly = "video.mp4" // H.264 without sound
	audioOnly = "audio.m4a" // AAC
	bigVideo  = "big.mp4"   // about 8 MB with sound in one file
	thumbnail = "thumbnail.jpg"
	playlist  = "stream.m3u8" // HLS, segments stream0.ts and so on
)

// mediaLength is the length of every test video but the live stream in seconds.
const mediaLength = 6

// makeMedia creates short test videos with the installed ffmpeg.
func makeMedia(kit string) error {
	dir := filepath.Join(kit, mediaDir)
	if err := os.Mkdir(dir, 0o755); err != nil { // #nosec G301 -- read by the user of the sandbox
		return err
	}
	length := fmt.Sprintf(":duration=%d", mediaLength)
	picture := []string{"-f", "lavfi", "-i", "testsrc=size=160x90:rate=25" + length}
	noise := []string{"-f", "lavfi", "-i", "nullsrc=size=640x360:rate=25" + length + ",geq=random(1)*255:128:128"}
	sound := []string{"-f", "lavfi", "-i", "sine=frequency=440" + length}
	x264 := []string{"-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast", "-g", "25"}
	for _, args := range [][]string{
		join(picture, x264, []string{videoOnly}),
		join(sound, []string{"-c:a", "aac", audioOnly}),
		join(noise, sound, x264, []string{"-b:v", "10M", "-c:a", "aac", bigVideo}),
		join(picture, []string{"-frames:v", "1", thumbnail}),
		join(picture, sound, x264, []string{"-c:a", "aac", "-f", "hls", "-hls_time", "1", "-hls_list_size", "0", playlist}),
	} {
		if err := ffmpeg(dir, args...); err != nil {
			return err
		}
	}
	return errors.Join(makeLiveMedia(dir), makeTwitchMedia(dir))
}

// ffmpeg runs the installed ffmpeg in dir. The last argument is the output.
func ffmpeg(dir string, args ...string) error {
	cmd := exec.Command("ffmpeg", join([]string{"-hide_banner", "-nostdin", "-loglevel", "error"}, args)...) // #nosec G204 -- fixed arguments
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	switch {
	case err == nil:
		return nil
	case strings.Contains(string(out), "libx264"):
		return missingError("ffmpeg has no H.264 encoder (libx264)")
	}
	return fmt.Errorf("make %s: %w\n%s", args[len(args)-1], err, out)
}

func join(parts ...[]string) []string {
	var all []string
	for _, part := range parts {
		all = append(all, part...)
	}
	return all
}

// stream is one track of a media file.
type stream struct {
	Kind  string `json:"codec_type"`
	Codec string `json:"codec_name"`
}

// inspect plays the whole file with ffmpeg and lists its tracks. A file that
// does not decode without errors is not worth archiving.
func inspect(path string) ([]stream, error) {
	if out, err := exec.Command("ffmpeg", "-v", "error", "-xerror", "-i", path, "-f", "null", "-").CombinedOutput(); err != nil || len(out) > 0 { // #nosec G204 -- fixed arguments
		return nil, fmt.Errorf("play %s: %v\n%s", filepath.Base(path), err, out)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type,codec_name", "-of", "json", path).Output() // #nosec G204 -- fixed arguments
	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", filepath.Base(path), err)
	}
	var found struct {
		Streams []stream `json:"streams"`
	}
	if err := json.Unmarshal(out, &found); err != nil {
		return nil, err
	}
	return found.Streams, nil
}

// duration returns the length of a media file in seconds.
func duration(path string) (float64, error) {
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", path).Output() // #nosec G204 -- fixed arguments
	if err != nil {
		return 0, fmt.Errorf("measure %s: %w", filepath.Base(path), err)
	}
	return strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
}

// fileSize returns the size of a file in bytes.
func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	stat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return stat.Size()
}

// megabytes writes a size for config.yaml.
func megabytes(bytes int64) string { return fmt.Sprintf("%dMB", bytes/1_000_000) }
