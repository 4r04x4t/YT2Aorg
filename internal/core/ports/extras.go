package ports

import (
	"context"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// CommentsRequest asks for the public comments of one video.
type CommentsRequest struct {
	// URL is the page of the video.
	URL string
	// Dir receives the files. It must be used for nothing else.
	Dir   string
	Fetch domain.FetchOptions
	// Comments selects the comments; its limits are filled in.
	Comments domain.CommentOptions
	// Timeout ends the request with what has arrived; 0 means no limit.
	Timeout time.Duration
}

// ChatReplayRequest asks for the chat replay of one finished stream.
type ChatReplayRequest struct {
	// Info is the metadata that the download of the video returned. The replay is
	// fetched with it, so that the video need not be looked up again.
	Info domain.Info
	Dir  string
	// VideoDir is the directory of the video, which is deleted with everything in
	// it, also after this program was killed. The metadata, which can hold cookies
	// of the site, is written there while the request runs.
	VideoDir string
	Fetch    domain.FetchOptions
	// Closed says that the video is not for everybody. A site that keeps the chat
	// apart from the video may be asked for it with the login of Fetch only then:
	// otherwise it could hand out a chat that is not public next to a public video.
	Closed bool
	// Timeout ends the request with what has arrived; 0 means no limit.
	Timeout time.Duration
}

// ExtrasFetcher fetches what a video page shows next to a video that is already
// downloaded. It visits no other page: no profiles and no other videos.
//
// Both methods return the path of a file, or "" when there is none. A path
// together with an error means that the file holds what had arrived before the
// error. The errors have the same kinds as those of Downloader; a request that
// reached its timeout fails with context.DeadlineExceeded.
type ExtrasFetcher interface {
	// Comments returns a document {"id": …, "extractor": …, "comments": […],
	// "comment_count": n} with the comments as yt-dlp describes them. id and
	// extractor name the video they belong to, which may be another one than
	// before when URL leads somewhere else by now. comment_count is absent when
	// the list ended early, and comments when the page has no comment section.
	Comments(ctx context.Context, request CommentsRequest) (path string, err error)
	// ChatReplay returns one JSON document per line, each a complete chat event.
	// Dir then holds nothing but what was downloaded.
	ChatReplay(ctx context.Context, request ChatReplayRequest) (path string, err error)
}
