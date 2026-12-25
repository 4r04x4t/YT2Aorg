package ytdlp

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// detailsInfo is what yt-dlp prints for the template.
const detailsInfo = `{"info":{"id": "live1", "extractor": "youtube", "webpage_url": "https://www.youtube.com/watch?v=live1", ` +
	`"title": "Final <b>", "view_count": 12345678901234567890},"formats":[{"format_id": "137"}]}`

func fetchDetails(t *testing.T, resp fakeResponse, options Options, timeout time.Duration) (ports.Download, []string, error) {
	t.Helper()
	r, fake := newFake(t, fakeConfig{Default: resp}, options)
	found, err := r.Details(t.Context(), ports.DetailsRequest{
		URL: videoURL, Dir: filepath.Join(t.TempDir(), "new", "dir"), Timeout: timeout,
	})
	calls := fake.calls()
	if len(calls) != 1 {
		t.Fatalf("calls = %q", calls)
	}
	return found, calls[0], err
}

func fileNames(files []domain.File) []string {
	names := []string{}
	for _, file := range files {
		names = append(names, file.Name)
	}
	return names
}

func TestDetailsFetchEverythingButTheVideo(t *testing.T) {
	found, args, err := fetchDetails(t, fakeResponse{Files: map[string]string{
		"live1.info.json": detailsInfo, "live1.description": "About it", "live1.webp": "picture",
	}}, Options{}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if found.Info.Title != "Final <b>" || !slices.Equal(fileNames(found.Files), []string{"live1.description", "live1.info.json", "live1.webp"}) {
		t.Errorf("details = %+v", found)
	}
	for _, file := range found.Files {
		if content := readFile(t, file.Path); int64(len(content)) != file.Size || !filepath.IsAbs(file.Path) {
			t.Errorf("%+v holds %q", file, content)
		}
	}
	for _, want := range []string{"--skip-download", "--no-playlist", "--no-write-info-json", "--write-description", "--write-thumbnail", "--ignore-config"} {
		if !slices.Contains(args, want) {
			t.Errorf("args lack %s: %q", want, args)
		}
	}
	const want = `{"extractor":"youtube","formats":[{"format_id":"137"}],"id":"live1","title":"Final <b>",` +
		`"view_count":12345678901234567890,"webpage_url":"https://www.youtube.com/watch?v=live1"}`
	if got := strings.TrimSpace(readFile(t, found.Files[1].Path)); got != want || string(found.Info.Raw) != got+"\n" {
		t.Errorf("info.json = %s\nwant %s", got, want)
	}
	if printed := argValue(args, "--print-to-file"); strings.Contains(printed, "fragments") || !strings.Contains(printed, "%(formats.:.{format_id,") {
		t.Errorf("template = %s", printed)
	}
	// It would make a refused page look like a page without media.
	if slices.Contains(args, "--ignore-no-formats-error") || !slices.Equal(args[len(args)-2:], []string{"--", videoURL}) {
		t.Errorf("args = %q", args)
	}
}

func TestDetailsWithoutThumbnailOrDescription(t *testing.T) {
	var warnings []string
	found, _, err := fetchDetails(t, fakeResponse{
		Files:  map[string]string{"live1.info.json": detailsInfo, "live1.description": ""},
		Stderr: "WARNING: Unable to download video thumbnail 1: HTTP Error 404: Not Found\nWARNING: [youtube] something else\n",
	}, Options{OnWarning: func(text string) { warnings = append(warnings, text) }}, 0)
	if err != nil || !slices.Equal(fileNames(found.Files), []string{"live1.info.json"}) {
		t.Fatalf("details = %+v, %v", found, err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "thumbnail") {
		t.Errorf("warnings = %q", warnings)
	}
}

func TestDetailsFailures(t *testing.T) {
	for name, test := range map[string]struct {
		resp fakeResponse
		want error
	}{
		"bot check":   {fakeResponse{Stderr: manyRequests, Exit: 1}, domain.ErrBotCheck},
		"unavailable": {fakeResponse{Stderr: "ERROR: [youtube] x: Video unavailable\n", Exit: 1}, domain.ErrUnavailable},
		"nothing":     {fakeResponse{}, domain.ErrIncompleteDownload},
		"damaged":     {fakeResponse{Files: map[string]string{"live1.info.json": "{"}}, domain.ErrInvalidInfo},
		"no video":    {fakeResponse{Files: map[string]string{"live1.info.json": `{"formats":[]}`}}, domain.ErrInvalidInfo},
		"no address":  {fakeResponse{Files: map[string]string{"live1.info.json": `{"info":{"id":"live1"}}`}}, domain.ErrInvalidInfo},
		"too slow":    {fakeResponse{Sleep: "1m"}, context.DeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			limit := time.Minute
			if test.want == context.DeadlineExceeded {
				limit = 300 * time.Millisecond
			}
			if found, _, err := fetchDetails(t, test.resp, Options{}, limit); !errors.Is(err, test.want) || len(found.Files) != 0 {
				t.Fatalf("details = %+v, %v; want %v", found, err, test.want)
			}
		})
	}
}
