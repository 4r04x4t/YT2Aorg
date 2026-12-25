//go:build integration

package ytdlp

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// The real yt-dlp writes the files next to a video without fetching it.
func TestIntegrationLoopbackDetails(t *testing.T) {
	site := newMediaSite(t)
	r := realRunner(t, Options{})
	found, err := r.Details(t.Context(), ports.DetailsRequest{URL: site.URL + "/page.html", Dir: t.TempDir(), Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"page-1.gif", "page-1.info.json"}; !slices.Equal(fileNames(found.Files), want) || found.Info.ID != "page-1" {
		t.Errorf("details = %+v, want %v", found, want)
	}
	if site.count("poster.gif") == 0 || len(found.Info.Raw) == 0 {
		t.Errorf("thumbnail requests = %d", site.count("poster.gif"))
	}
	site.set(0, map[string]int{"page.html": 410})
	if _, err := r.Details(t.Context(), ports.DetailsRequest{URL: site.URL + "/page.html", Dir: t.TempDir()}); err == nil || errors.Is(err, domain.ErrBotCheck) {
		t.Errorf("error of a page that is gone = %v", err)
	}
}

// Right after a long stream YouTube offers it as single fragments, and yt-dlp
// would write each of them, for every format, into info.json.
func TestIntegrationLoopbackDetailsOfAStreamThatJustEnded(t *testing.T) {
	const fragments = 100_000 // two days
	plugins, err := filepath.Abs(filepath.Join("testdata", "live_plugins"))
	if err != nil {
		t.Fatal(err)
	}
	site := newLiveSite(t, t.TempDir())
	site.total, site.backlog, site.over = fragments, fragments, true
	r := realRunner(t, Options{ExtraArgs: []string{"--plugin-dirs", plugins}})
	found, err := r.Details(t.Context(), ports.DetailsRequest{URL: site.URL + "/watch", Dir: t.TempDir(), Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Files) != 1 || found.Files[0].Name != "watch.info.json" || found.Files[0].Size > 20_000 {
		t.Fatalf("files = %+v, want a small info.json", found.Files)
	}
	type format struct {
		ID     string `json:"format_id"`
		Codec  string `json:"vcodec"`
		Height int
	}
	var info struct {
		Title   string
		Status  string `json:"live_status"`
		Began   int64  `json:"release_timestamp"`
		Key     string `json:"extractor_key"`
		Formats []format
	}
	if err := json.Unmarshal(found.Info.Raw, &info); err != nil {
		t.Fatal(err)
	}
	if info.Title != "fake" || info.Status != "post_live" || info.Began == 0 || info.Key != "FakeLive" ||
		len(info.Formats) != 2 || !slices.Contains(info.Formats, format{ID: "V", Codec: "avc1.42c00d", Height: 90}) {
		t.Errorf("info.json = %s", found.Info.Raw)
	}
}
