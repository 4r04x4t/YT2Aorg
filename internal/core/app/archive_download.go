package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// watchInterval is how often a download of unknown size is measured.
const watchInterval = time.Second

// transferInRoom claims room for the video and transfers it. A video of
// unknown size may turn out larger than its first share of the room; it is
// then tried once more with all the room there is.
func (a *Archiver) transferInRoom(ctx context.Context, res Result, info domain.Info, opts Options, existing existingState) Result {
	mode := opts.Fetch.Mode()
	opts.lasting = expires(info)
	cl, err := a.claimFor(ctx, info, opts)
	if err != nil {
		return res.fail(err)
	}
	out := a.transferWith(ctx, res, opts, cl, existing)
	if cl.short == nil || !overRoom(out.Err) {
		return out
	}
	if !cl.whole {
		if cl, err = a.claimWhole(ctx, info, mode); err != nil {
			return res.fail(err)
		}
		out = a.transferWith(ctx, res, opts, cl, existing)
		if !overRoom(out.Err) {
			return out
		}
	}
	return reportOverRoom(out, cl)
}

// claimFor claims the room of the video. What an earlier attempt has downloaded
// takes no new room, and a part of it goes when the whole video does not fit next
// to it.
func (a *Archiver) claimFor(ctx context.Context, info domain.Info, opts Options) (claim, error) {
	if opts.kept != nil {
		return a.claimKept(ctx, opts.kept)
	}
	cl, err := a.claim(ctx, info, opts.Fetch.Mode())
	if dir := a.keptDir(opts); errors.Is(err, domain.ErrNeedsSpace) && dir != "" && fileExists(dir) {
		if err := os.RemoveAll(dir); err != nil {
			return claim{}, fmt.Errorf("delete a part of the video: %w", err)
		}
		return a.claim(ctx, info, opts.Fetch.Mode())
	}
	return cl, err
}

// transferWith transfers the video within cl and releases it.
func (a *Archiver) transferWith(ctx context.Context, res Result, opts Options, cl claim, existing existingState) Result {
	defer func() { a.release(cl) }() // the extras may have enlarged it
	opts.claim = &cl
	if cl.maxFilesize > 0 {
		opts.Fetch.MaxFilesize = cl.maxFilesize
		opts.maxDownload = cl.disk
	}
	return a.transfer(ctx, &res, opts, cl.dir, existing)
}

// overRoom reports whether a download of unknown size ended because of its
// size limit. Any other failure, such as a lost fragment, says nothing about
// the size and keeps its own meaning.
func overRoom(err error) bool { return errors.Is(err, domain.ErrNeedsSpace) }

// reportOverRoom explains a download that did not fit all the room there was.
// It waits for the next period when the data cap set the limit. Otherwise the
// video is blocked: every further attempt could fill the room again only to
// fail.
func reportOverRoom(res Result, cl claim) Result {
	if errors.Is(cl.short, domain.ErrDataCap) {
		return res.fail(fmt.Errorf("%w (%v)", cl.short, res.Err))
	}
	out := res.fail(fmt.Errorf("%w; the site does not tell the size, so the download was limited to %d bytes (%v)",
		res.Err, cl.maxFilesize, cl.short))
	out.Status = StatusBlocked
	return out
}

// download fetches the video and charges what was written to the data cap.
func (a *Archiver) download(ctx context.Context, url, dir string, opts Options) (ports.Download, error) {
	dl, downloadErr := a.downloadWithin(ctx, url, dir, opts)
	size, measureErr := dirSize(dir)
	if measureErr != nil {
		measureErr = fmt.Errorf("measure downloaded data: %w", measureErr)
	}
	chargeErr := a.charge(ctx, size, true, measureErr)
	if downloadErr != nil {
		downloadErr = fmt.Errorf("download: %w", downloadErr)
	}
	return dl, errors.Join(downloadErr, chargeErr)
}

// downloadWithin runs the downloader and, when opts.maxDownload is set, stops
// it once dir holds more than that. The downloader's own limit applies only
// to files whose size the server announces, not to fragmented streams.
func (a *Archiver) downloadWithin(ctx context.Context, url, dir string, opts Options) (ports.Download, error) {
	if opts.maxDownload == 0 {
		return a.fetch(ctx, url, dir, opts)
	}
	watched, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	ended := make(chan struct{})
	watcher := make(chan struct{})
	go func() {
		defer close(watcher)
		ticker := time.NewTicker(watchInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ended:
				return
			case <-ticker.C:
			}
			// Files come and go while yt-dlp works, so a failed measurement
			// is simply repeated.
			if size, err := dirSize(dir); err == nil && size > 0 && uint64(size) > opts.maxDownload {
				stop(fmt.Errorf("%w: stopped after %d bytes", domain.ErrNeedsSpace, size))
				return
			}
		}
	}()
	dl, err := a.fetch(watched, url, dir, opts)
	close(ended)
	<-watcher
	if cause := context.Cause(watched); err != nil && ctx.Err() == nil && cause != nil {
		return dl, cause
	}
	return dl, err
}

// dirSize returns the total size of the regular files under dir.
func dirSize(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		// On Windows d.Info repeats the size in the directory listing, which
		// can lag behind while another process writes to the file.
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Size() < 0 || info.Size() > math.MaxInt64-total {
			return errors.New("downloaded file sizes exceed supported range")
		}
		total += info.Size()
		return nil
	})
	return total, err
}
