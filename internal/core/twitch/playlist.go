package twitch

import (
	"context"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// This file decides whether a past broadcast is complete. yt-dlp looks only at the
// preview picture: with one it takes what is stored for the whole broadcast, and
// without one it takes a broadcast for a running one, however old it is. The list
// of its pieces knows better: it gets an end when the broadcast is over.

// Playlist is what the list of the pieces of a stored broadcast says.
type Playlist struct {
	// Ended reports that no piece will follow.
	Ended bool
	// Length is that of all pieces together.
	Length time.Duration
}

// playlistReader is implemented by a Site that can read the list. info is what it
// answered about the broadcast. An error means that the list cannot be read now.
type playlistReader interface {
	Playlist(ctx context.Context, info domain.Info, opts domain.FetchOptions) (Playlist, error)
}

const (
	// longestStream is how long after its start a stream may still run. Twitch ends
	// one after 48 hours.
	longestStream = 49 * time.Hour
	// lengthSlack is how much shorter than its pieces a downloaded file may be, and
	// lengthShare the same as a part of the length: ffmpeg closes gaps in the
	// clock of the stream.
	lengthSlack = 10 * time.Second
	lengthShare = 100
)

// mayRun reports whether a stream with that start can still be running.
func (r Resolver) mayRun(started time.Time) bool {
	return started.IsZero() || r.now().Sub(started) < longestStream
}

// list reads the list of the pieces, or returns nil when that is not possible.
func (r Resolver) list(ctx context.Context, info domain.Info, opts domain.FetchOptions) *Playlist {
	reader, ok := r.Site.(playlistReader)
	if !ok || !IsVideo(info) {
		return nil
	}
	list, err := reader.Playlist(ctx, info, withoutLogin(opts))
	if err != nil {
		return nil
	}
	return &list
}

// CheckLength compares a downloaded video with what Twitch has of it. length is
// that of the file. domain.ErrIncompleteDownload means that a part is missing: an
// item is never replaced, so that must not be archived.
func (r Resolver) CheckLength(ctx context.Context, info domain.Info, length time.Duration, opts domain.FetchOptions) error {
	if !IsVideo(info) || length <= 0 {
		return nil
	}
	want := time.Duration(info.Duration * float64(time.Second))
	if list := r.list(ctx, info, opts); list != nil && list.Ended {
		want = list.Length
	}
	if missing := want - length; missing > max(lengthSlack, want/lengthShare) {
		return fmt.Errorf("%w: the file holds %s of a video of %s", domain.ErrIncompleteDownload,
			length.Round(time.Second), want.Round(time.Second))
	}
	return nil
}
