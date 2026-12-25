//go:build integration

package ytdlp

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// youtubeRunner runs the real yt-dlp with its own YouTube extractor against made-up
// answers. requests returns the kinds of the requests since its last call. A dead
// proxy makes sure that nothing leaves the machine.
func youtubeRunner(t *testing.T) (r *Runner, requests func() []string) {
	t.Helper()
	plugins, err := filepath.Abs(filepath.Join("testdata", "youtube_plugins"))
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "requests")
	r = realRunner(t, Options{
		ExtraArgs: []string{"--plugin-dirs", plugins, "--no-cache-dir", "--proxy", "http://127.0.0.1:9"},
		Env:       []string{"YT2AORG_FAKE_YOUTUBE_LOG=" + log},
	})
	if _, err := exec.LookPath(r.opts.Binary); err != nil {
		t.Skip("yt-dlp is not installed")
	}
	return r, func() []string {
		t.Helper()
		data, err := os.ReadFile(log) //nolint:gosec // G304: a file of this test
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		_ = os.Remove(log)
		return strings.Fields(string(data))
	}
}

const openVideo = "https://www.youtube.com/watch?v=aaaaaaaaaaa"

// A lookup of a YouTube video takes seven requests. The download must not
// repeat them, and its info.json must not differ.
func TestIntegrationYouTubeDownloadRepeatsNoRequest(t *testing.T) {
	r, requests := youtubeRunner(t)
	info, err := r.Probe(t.Context(), openVideo, domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if lookup := requests(); !slices.Contains(lookup, "page") || !slices.Contains(lookup, "player") {
		t.Fatalf("a lookup made the requests %v", lookup)
	}
	separate := domain.FetchOptions{Streams: domain.StreamsSeparate}
	dl, err := r.DownloadProbed(t.Context(), openVideo, info, t.TempDir(), separate)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range requests() {
		if kind != "media" && kind != "thumbnail" {
			t.Errorf("the download asked for the %s again", kind)
		}
	}
	if dl.Info.ID != info.ID || dl.Info.Title != "Title" || dl.Info.Extractor != "youtube" || len(dl.Files) < 3 {
		t.Errorf("download = %+v", dl)
	}
	plain, err := r.Download(t.Context(), openVideo, t.TempDir(), separate)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := topKeys(t, dl.Info.Raw), topKeys(t, plain.Info.Raw); !slices.Equal(got, want) {
		t.Errorf("info.json holds %v\nafter a plain download %v", got, want)
	}
}

// The comments need the page of the video, which holds the first link to them, and
// nothing else beside the comments themselves.
func TestIntegrationYouTubeCommentsReadOnlyThePage(t *testing.T) {
	r, requests := youtubeRunner(t)
	path, err := r.Comments(t.Context(), ports.CommentsRequest{URL: openVideo, Dir: t.TempDir(), Comments: domain.CommentOptions{Mode: domain.CommentsAll}})
	if err != nil || !strings.Contains(readFile(t, path), `"id": "c2"`) {
		t.Fatalf("comments: %v\n%s", err, readFile(t, path))
	}
	if got := requests(); !slices.Equal(got, []string{"page", "comments", "comments"}) {
		t.Errorf("the comments took the requests %v, want the page and the comments", got)
	}
}

// Without the player, only a warning tells about the bot check of the page. The run
// ends there.
func TestIntegrationYouTubeCommentsStopAtABotCheck(t *testing.T) {
	r, requests := youtubeRunner(t)
	path, err := r.Comments(t.Context(), ports.CommentsRequest{
		URL: "https://www.youtube.com/watch?v=bbbbbbbbbbb", Dir: t.TempDir(), Comments: domain.CommentOptions{Mode: domain.CommentsAll}})
	if !errors.Is(err, domain.ErrBotCheck) {
		t.Fatalf("comments = %q, %v after %v", path, err, requests())
	}
}

// topKeys returns the names of the fields of a JSON object in order.
func topKeys(t *testing.T, raw []byte) []string {
	t.Helper()
	fields := map[string]any{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(fields))
}
