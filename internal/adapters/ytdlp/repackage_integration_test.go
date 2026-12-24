//go:build integration

package ytdlp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// ffmpegOutput runs the real ffmpeg.
func ffmpegOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	cmd := exec.CommandContext(t.Context(), ffmpeg, append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}, args...)...) //nolint:gosec // test media
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("ffmpeg %q: %v", args, err)
	}
	return string(out)
}

// mediaHash is a checksum of the video and of the audio data, without the container.
func mediaHash(t *testing.T, path string) string {
	t.Helper()
	return ffmpegOutput(t, filepath.Dir(path), "-i", path, "-map", "0", "-c", "copy", "-f", "streamhash", "-hash", "sha256", "-")
}

// TestIntegrationFragmentedMP4 downloads a playlist of fragmented MP4 pieces
// whose clock does not begin at 0, as Twitch delivers them.
func TestIntegrationFragmentedMP4(t *testing.T) {
	dir := t.TempDir()
	ffmpegOutput(t, dir, "-f", "lavfi", "-i", "testsrc=s=320x180:r=10:d=8", "-f", "lavfi", "-i", "sine=d=8",
		"-c:v", "libx264", "-g", "10", "-pix_fmt", "yuv420p", "-c:a", "aac", "-output_ts_offset", "64",
		"-f", "hls", "-hls_segment_type", "fmp4", "-hls_time", "2", "-hls_playlist_type", "vod", "index.m3u8")
	site := httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(site.Close)

	download := func(mode domain.StreamMode) (string, mp4Shape) {
		dl, err := realRunner(t, Options{OnWarning: func(text string) { t.Errorf("warning: %s", text) }}).
			Download(t.Context(), site.URL+"/index.m3u8", t.TempDir(), domain.FetchOptions{Streams: mode})
		if err != nil {
			t.Fatal(err)
		}
		at := slices.IndexFunc(dl.Files, func(f domain.File) bool { return strings.HasSuffix(f.Name, ".mp4") })
		if at < 0 {
			t.Fatalf("no .mp4 in %+v", dl.Files)
		}
		if size := fileSize(t, dl.Files[at].Path); size != dl.Files[at].Size {
			t.Errorf("reported size %d, the file has %d", dl.Files[at].Size, size)
		}
		shape, err := readMP4(dl.Files[at].Path)
		if err != nil {
			t.Fatal(err)
		}
		return dl.Files[at].Path, shape
	}
	delivered, before := download(domain.StreamsSeparate)
	if !before.fragments || before.length {
		t.Fatalf("the test needs a file in fragments without a length, got %+v", before)
	}
	repackaged, after := download(domain.StreamsMux)
	if want := (mp4Shape{length: true, media: before.media}); after != want {
		t.Errorf("shape = %+v, want %+v", after, want)
	}
	if a, b := mediaHash(t, delivered), mediaHash(t, repackaged); a != b {
		t.Errorf("the media changed:\n%s\n%s", a, b)
	}
}

// TestIntegrationRepackageSample repackages a copy of the file named in
// YT2AORG_FRAGMENTED_SAMPLE, for example the beginning of a real broadcast.
func TestIntegrationRepackageSample(t *testing.T) {
	sample := os.Getenv("YT2AORG_FRAGMENTED_SAMPLE")
	if sample == "" {
		t.Skip("YT2AORG_FRAGMENTED_SAMPLE is not set")
	}
	data, err := os.ReadFile(sample) //nolint:gosec // named by the person who runs the test
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sample.mp4")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	dl := ports.Download{Files: []domain.File{{Name: "sample.mp4", Path: path, Size: int64(len(data))}}}
	if err := realRunner(t, Options{}).repackage(t.Context(), dl, domain.StreamsMux, func(text string) { t.Error(text) }); err != nil {
		t.Fatal(err)
	}
	if shape, err := readMP4(path); err != nil || shape.fragments || !shape.length {
		t.Errorf("shape = %+v, %v", shape, err)
	}
	if a, b := mediaHash(t, sample), mediaHash(t, path); a != b {
		t.Errorf("the media changed:\n%s\n%s", a, b)
	}
}
