package ports

import (
	"context"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ProbedDownloader is a Downloader that can start from the metadata which Probe
// or Entries returned a moment ago, so that the site need not be asked for it
// again.
type ProbedDownloader interface {
	// DownloadProbed downloads the video of info, which was read from url, like
	// Download. The returned Info is info itself, with what the download adds.
	// When the media links in info do not work, it reads the page again.
	DownloadProbed(ctx context.Context, url string, info domain.Info, dir string, opts domain.FetchOptions) (Download, error)
}
