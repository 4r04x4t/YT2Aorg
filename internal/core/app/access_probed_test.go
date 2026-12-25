package app

import (
	"context"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// tellingSite writes into the title how it was asked.
type tellingSite struct{ *fakeResolver }

func asker(fetch domain.FetchOptions) string {
	switch {
	case !fetch.Session.IsZero():
		return "session"
	case fetch.CookiesFile != "":
		return "file"
	default:
		return "nobody"
	}
}

func (s tellingSite) Probe(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
	info, err := s.fakeResolver.Probe(ctx, url, fetch)
	info.Title = asker(fetch)
	return info, err
}

// loadedWith notes whose metadata a download was started from, and with what.
type loadedWith struct {
	*fakeDownloader
	loads []string
}

func (d *loadedWith) DownloadProbed(
	ctx context.Context, url string, info domain.Info, dir string, fetch domain.FetchOptions,
) (ports.Download, error) {
	d.loads = append(d.loads, info.Title+" for "+asker(fetch))
	return d.Download(ctx, url, dir, fetch)
}

// TestMetadataIsUsedOnlyWithItsOwnLogin: a site that does not say who may see a
// video is asked twice, with and without the login. The download must begin with
// the answer to the request that it repeats, and the answer to the one must not
// stand in for the other.
func TestMetadataIsUsedOnlyWithItsOwnLogin(t *testing.T) {
	for _, tt := range []struct {
		name  string
		fetch domain.FetchOptions
		bot   bool
		want  string
		reads int
	}{
		{"no login", domain.FetchOptions{}, false, "nobody for nobody", 1},
		{"configured cookies", domain.FetchOptions{CookiesFile: "x"}, false, "file for file", 2},
		{"session of the last attempt", domain.FetchOptions{}, true, "nobody for nobody", 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := newAccessBench(t, "", 0)
			visitor := access.Visitor{Owner: domain.OwnerOf(7)}
			if tt.bot {
				b.login("mine", 7, nil)
				visitor.Session = b.sessionID("mine")
			}
			downloader := &loadedWith{fakeDownloader: b.downloader}
			b.runner.Resolver, b.runner.Downloader = tellingSite{b.resolver}, downloader
			report, err := b.runner.ArchiveMany(t.Context(), []string{videoURL}, Options{Fetch: tt.fetch, Collection: "c", Visit: b.guard.Visit(visitor)})
			if err != nil || report.Results[0].Status != StatusDone {
				t.Fatalf("report = %+v, %v", report, err)
			}
			if len(downloader.loads) != 1 || downloader.loads[0] != tt.want || len(b.resolver.probed) != tt.reads {
				t.Errorf("downloads %q after %d requests, want %q after %d", downloader.loads, len(b.resolver.probed), tt.want, tt.reads)
			}
		})
	}
}
