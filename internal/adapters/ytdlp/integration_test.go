//go:build integration

package ytdlp

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// These tests use the real yt-dlp and the network:
//
//	go test -tags integration -run Integration ./internal/adapters/ytdlp/
//
// YT2AORG_YTDLP selects the binary (default: yt-dlp from PATH).
const zooURL = "https://www.youtube.com/watch?v=jNQXAC9IVRw"

func realRunner(t *testing.T, opts Options) *Runner {
	t.Helper()
	opts.Binary = os.Getenv("YT2AORG_YTDLP")
	return New(opts)
}

func TestIntegrationEntriesAndProbe(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	r := realRunner(t, Options{})
	entries, err := r.Entries(ctx, "https://www.youtube.com/@jawed", domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		found = found || e.ID == "jNQXAC9IVRw"
	}
	if !found {
		t.Errorf("entries %+v lack jNQXAC9IVRw", entries)
	}
	info, err := r.Probe(ctx, zooURL, domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != "jNQXAC9IVRw" || info.Extractor != "youtube" {
		t.Errorf("info = %+v", info)
	}
}

func TestIntegrationDownload(t *testing.T) {
	for _, mode := range []domain.StreamMode{domain.StreamsMux, domain.StreamsSeparate} {
		t.Run(string(mode), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			progress := 0
			r := realRunner(t, Options{OnProgress: func(Progress) { progress++ }})
			dl, err := r.Download(ctx, zooURL, t.TempDir(), domain.FetchOptions{Streams: mode})
			if err != nil {
				t.Fatal(err)
			}
			if progress == 0 {
				t.Error("no progress reported")
			}
			var media int
			for _, f := range dl.Files {
				if !strings.HasPrefix(f.Name, "jNQXAC9IVRw.") || f.Size == 0 {
					t.Errorf("unexpected file %+v", f)
				}
				if strings.HasSuffix(f.Name, ".mp4") || strings.HasSuffix(f.Name, ".webm") || strings.HasSuffix(f.Name, ".mkv") {
					media++
				}
			}
			want := map[domain.StreamMode]int{domain.StreamsMux: 1, domain.StreamsSeparate: 2}[mode]
			if media != want {
				t.Errorf("media files = %d, want %d: %+v", media, want, dl.Files)
			}
		})
	}
}
