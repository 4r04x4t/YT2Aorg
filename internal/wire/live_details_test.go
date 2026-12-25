package wire

import (
	"runtime"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Without a fetcher the item of a recording would silently lack its info.json,
// its description and its thumbnail.
func TestSharedArchiverFetchesTheDetailsOfStreams(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
		t.Fatal(err)
	}
	shared := &sharedArchiver{w: w, cfg: config.Default(), paths: paths}
	runner, err := shared.runner(t.Context(), domain.Job{ID: "job", Kind: domain.JobLive}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if live, ok := runner.(*app.LiveArchiver); !ok || live.Details == nil {
		t.Fatalf("runner = %#v", runner)
	}
}
