package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// Handing a recording over (ADR-0019)
//
// Twitch may list the past broadcast of a stream only some time after the stream
// began. The recording starts at once, because nobody can tell whether there
// will be one. Until something of it is uploaded, the site is asked again: before
// the recording starts and before each upload. If there is a public past
// broadcast by then, it is the better copy, because it begins with the stream. A
// video job takes over, and the recording is deleted. After the first upload the
// recording stays, so that nothing is archived twice. A past broadcast that this
// server has no room for is no better copy: a recording needs room for two of its
// files, but yt-dlp needs twice the size of the whole broadcast.

// likelyLength is how long a broadcast has to fit that still runs: nobody knows how
// long it will be, and a job that finds no room later archives nothing at all.
const likelyLength = 12 * time.Hour

// errLiveKeptUnknown holds a segment back until the site has said whether it
// keeps a video of the stream.
var errLiveKeptUnknown = errors.New("nobody can tell yet whether the site keeps a video of this stream; the segment waits")

// keptVideoFinder is implemented by a resolver that can tell whether the site
// keeps a public video of a stream that is recorded directly. An error means that
// the question was not answered.
type keptVideoFinder interface {
	KeptVideo(ctx context.Context, stream domain.Info, opts domain.FetchOptions) (kept domain.Info, found bool, err error)
}

// handOverNow reports whether a video job takes over before anything new is
// recorded. Without an answer the recording starts.
func (r *liveRun) handOverNow(ctx context.Context) bool {
	taken, err := r.offer(ctx)
	if err != nil {
		r.warn(fmt.Errorf("look for a video of the live stream: %w", err))
	}
	return taken
}

// handOverFirst is called before so many segments are uploaded. nil means that
// the upload may go on.
func (r *liveRun) handOverFirst(ctx context.Context, waiting int) error {
	if waiting == 0 {
		return nil
	}
	var taken bool
	err := r.retry(ctx, "look for a video of the live stream", func() (err error) {
		taken, err = r.offer(ctx)
		if errors.Is(err, domain.ErrBotCheck) && !r.state.Ended {
			return &liveStop{err} // the segment can wait, and more questions make it worse
		}
		return err
	})
	switch {
	case taken:
		return &liveStop{ErrLiveHandedOver}
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return err
	case r.state.Ended:
		// Nothing is left to wait for, and the footage must not stay on this disk.
		r.warn(fmt.Errorf("the recording is published, although nobody could tell whether the site keeps a video of it: %w", err))
		return nil
	}
	// Without %w: the recording goes on, whatever kind of error this is.
	return fmt.Errorf("%w: %v", errLiveKeptUnknown, err)
}

// offer asks for a public video of the stream and lets a video job archive it.
// taken reports that there is such a job now.
func (r *liveRun) offer(ctx context.Context) (taken bool, err error) {
	finder, ok := r.Resolver.(keptVideoFinder)
	stream := r.stream()
	if !ok || r.HandOver == nil || r.owned || r.state.Creating || !twitch.IsStream(stream) {
		return false, nil
	}
	kept, found, err := finder.KeptVideo(ctx, stream, r.options.Fetch)
	if err != nil || !found {
		return false, err
	}
	address := kept.WebpageURL
	if err := r.Disk.holds(kept, r.options.Fetch.Mode()); err != nil {
		r.state.KeptTooLarge = true
		r.warn(fmt.Errorf("the recording goes on, although the site keeps %s: %w", address, err))
		return false, nil
	}
	var began time.Time
	if stream.ReleaseTimestamp > 0 {
		began = time.Unix(stream.ReleaseTimestamp, 0)
	}
	if taken, err = r.HandOver(ctx, address, began); err != nil {
		return false, fmt.Errorf("create a job for %s: %w", address, err)
	}
	return taken, nil
}

// holds returns why a video could never be downloaded here, or nil. What other
// videos take now does not count, because they finish.
func (d *LiveDisk) holds(info domain.Info, mode domain.StreamMode) error {
	if d == nil {
		return nil
	}
	if info.LiveStatus == "is_live" || info.LiveStatus == "post_live" {
		info = expected(info)
	}
	a := d.archiver
	n, err := a.needFor(info, mode)
	if err != nil {
		return err
	}
	if err := a.checkStorageCap(n.disk, 0); err != nil {
		return err
	}
	free, err := a.Disk.Free(a.WorkDir)
	if err != nil {
		return nil // the download finds out
	}
	taken, _ := dirSize(a.WorkDir)
	if room := less(free+uint64(max(taken, 0)), a.ReserveBytes); room < n.disk { // #nosec G115 -- not negative
		return fmt.Errorf("%w: it needs %d bytes, and there is room for %d", domain.ErrNeedsSpace, n.disk, room)
	}
	return nil
}

// expected is a running broadcast with the length that it has to fit.
func expected(info domain.Info) domain.Info {
	info.Duration = max(info.Duration, likelyLength.Seconds())
	info.Filesize, info.FilesizeApprox = 0, 0
	formats := info.RequestedFormats
	info.RequestedFormats = nil
	for _, format := range formats {
		info.RequestedFormats = append(info.RequestedFormats, domain.Format{Tbr: format.Tbr})
	}
	return info
}

// stream describes the recorded stream. A job that finds it over before it was
// ever recorded knows only the link.
func (r *liveRun) stream() domain.Info {
	if r.info.ID != "" {
		return r.info
	}
	if target, ok := links.Twitch(r.url); ok && target.Kind == links.TwitchStream {
		return domain.Info{ID: target.ID, Extractor: twitch.ExtractorStream, WebpageURL: target.Canonical}
	}
	return domain.Info{}
}

// leave ends a job whose stream a video job archives now. That job exists
// already, so nothing is lost when this one stops in between.
func (r *liveRun) leave() Result {
	if err := os.RemoveAll(r.dir); err != nil {
		r.warn(fmt.Errorf("delete a recording that is not needed any more: %w", err))
	}
	return r.result.fail(ErrLiveHandedOver)
}
