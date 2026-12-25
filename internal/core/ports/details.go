package ports

import (
	"context"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// DetailsRequest asks for what a page tells about its video.
type DetailsRequest struct {
	URL string
	// Dir receives the files. It must be used for nothing else.
	Dir   string
	Fetch domain.FetchOptions
	// Timeout ends the request; 0 means no limit.
	Timeout time.Duration
}

// DetailsFetcher fetches what describes a video, without the video.
type DetailsFetcher interface {
	// Details returns the info.json, the description and the thumbnail of a video,
	// named like those of Downloader. Without a description or a thumbnail that
	// file is missing. The errors have the same kinds as those of Downloader.
	Details(ctx context.Context, request DetailsRequest) (Download, error)
}
