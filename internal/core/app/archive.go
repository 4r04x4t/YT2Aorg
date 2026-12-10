package app

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var (
	// ErrCollectionRequired reports a channel or playlist without an explicit
	// collection; the Internet Archive treats dumping channels into the
	// community collections as abuse.
	ErrCollectionRequired = errors.New("a collection is required when archiving more than one video")
	// ErrLiveNotFinished reports a live or upcoming stream; finished streams
	// are archived as normal videos.
	ErrLiveNotFinished = errors.New("live stream has not finished")
)

// ItemFactory turns yt-dlp metadata into Internet Archive items. The
// production implementation follows tubeup's format.
type ItemFactory interface {
	// Identifier returns the item identifier for the video.
	Identifier(info domain.Info) string
	// Metadata returns the item metadata; collection "" selects the default
	// and custom values override the generated ones.
	Metadata(info domain.Info, collection string, custom map[string][]string) domain.Metadata
	// Scrub removes private data from a raw info.json document.
	Scrub(raw []byte) ([]byte, error)
}

// Archiver archives every video behind a link: it skips what the Internet
// Archive already holds, then downloads, uploads, verifies and deletes one
// video at a time, so at most one video is on disk.
type Archiver struct {
	Resolver   ports.Resolver
	Downloader ports.Downloader
	Store      ports.Archive
	Disk       ports.DiskSpace
	Items      ItemFactory
	// WorkDir is where videos are downloaded; each video gets a subdirectory
	// that is removed after the upload.
	WorkDir string
	// ReserveBytes is free space that must remain after a download.
	ReserveBytes uint64
	// MaxWorkBytes is the storage cap: the largest download allowed in
	// WorkDir. 0 means no cap.
	MaxWorkBytes uint64
	// Budget enforces a data cap; nil means no cap.
	Budget ports.DataBudget
	// OnEvent, when set, receives progress events.
	OnEvent func(Event)
	// Pause, when set, runs between two videos (rate limiting, D36). It
	// returns an error when ctx is cancelled while waiting.
	Pause func(ctx context.Context) error
}

// Options controls one archive run.
type Options struct {
	// Collection is the target collection. Required for links that expand
	// to more than one video.
	Collection string
	// Fetch holds cookies, proxy and stream mode for yt-dlp.
	Fetch domain.FetchOptions
	// DryRun resolves and plans items without downloading or uploading.
	DryRun bool
	// Meta holds custom metadata that overrides the generated values.
	Meta map[string][]string
	// IncludeMembersOnly archives members-only videos instead of skipping
	// them. Only for content the user may publish.
	IncludeMembersOnly bool
}

// Archive processes every video behind url and reports the outcome of each.
// It returns an error only when the link cannot be resolved, the options are
// invalid, or ctx is cancelled; per-video failures are in the report.
func (a *Archiver) Archive(ctx context.Context, url string, opts Options) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	entries, err := a.Resolver.Entries(ctx, url, opts.Fetch)
	if err != nil {
		return Report{}, fmt.Errorf("resolve %s: %w", url, err)
	}
	if len(entries) > 1 && opts.Collection == "" {
		return Report{}, ErrCollectionRequired
	}
	var rep Report
	blocked := false
	for i, entry := range entries {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		if i > 0 && a.Pause != nil && !blocked {
			if err := a.Pause(ctx); err != nil {
				return rep, err
			}
		}
		if blocked {
			rep.Results = append(rep.Results, Result{URL: entry.URL, Status: StatusBlocked,
				Err: fmt.Errorf("not attempted after an earlier block: %w", domain.ErrBotCheck)})
			continue
		}
		res := a.archiveOne(ctx, entry, opts)
		rep.Results = append(rep.Results, res)
		// A bot check applies to the whole address: stop instead of hammering.
		blocked = errors.Is(res.Err, domain.ErrBotCheck)
	}
	return rep, nil
}

// archiveOne runs the full pipeline for one video.
func (a *Archiver) archiveOne(ctx context.Context, entry ports.Entry, opts Options) Result {
	res := Result{URL: entry.URL}
	a.emit(EventChecking, &res)

	quick := domain.Info{ID: entry.ID, Extractor: entry.Extractor, WebpageURL: entry.URL, Title: entry.Title}
	if existing, found, err := a.Store.Find(ctx, quick); err != nil {
		return res.fail(fmt.Errorf("check archive: %w", err))
	} else if found {
		return res.skip(existing)
	}

	info, err := a.Resolver.Probe(ctx, entry.URL, opts.Fetch)
	if err != nil {
		return res.fail(fmt.Errorf("read metadata: %w", err))
	}
	res.Identifier = a.Items.Identifier(info)
	res.Title = info.Title
	if res.Identifier != a.Items.Identifier(quick) {
		if existing, found, err := a.Store.Find(ctx, info); err != nil {
			return res.fail(fmt.Errorf("check archive: %w", err))
		} else if found {
			return res.skip(existing)
		}
	}
	if err := checkPolicy(info, opts); err != nil {
		return res.fail(err)
	}
	if opts.DryRun {
		res.Status = StatusPlanned
		res.Metadata = a.Items.Metadata(info, opts.Collection, opts.Meta)
		return res
	}
	if err := a.checkSpace(info); err != nil {
		return res.fail(err)
	}
	if err := a.checkBudget(ctx, info); err != nil {
		return res.fail(err)
	}
	return a.transfer(ctx, &res, opts)
}

// checkPolicy applies the archiving rules that depend on the video's state.
func checkPolicy(info domain.Info, opts Options) error {
	switch info.LiveStatus {
	case "is_live", "is_upcoming", "post_live":
		return fmt.Errorf("%w (%s)", ErrLiveNotFinished, info.LiveStatus)
	}
	switch info.Availability {
	case "subscriber_only", "premium_only":
		if !opts.IncludeMembersOnly {
			return fmt.Errorf("%w (%s)", domain.ErrMembersOnly, info.Availability)
		}
	}
	if info.AgeLimit >= 18 && opts.Fetch.CookiesFile == "" {
		return domain.ErrAgeRestricted
	}
	return nil
}

// checkSpace fails when the estimated size does not fit the free space.
func (a *Archiver) checkSpace(info domain.Info) error {
	free, err := a.Disk.Free(a.WorkDir)
	if err != nil {
		return fmt.Errorf("check free space: %w", err)
	}
	size := uint64(max(info.EstimatedSize(), 0))
	if a.MaxWorkBytes > 0 && size > a.MaxWorkBytes {
		return fmt.Errorf("%w: video needs %d bytes, storage cap is %d", domain.ErrNeedsSpace, size, a.MaxWorkBytes)
	}
	need := a.ReserveBytes + size
	if free < need {
		return fmt.Errorf("%w: need %d bytes, %d free", domain.ErrNeedsSpace, need, free)
	}
	return nil
}

// checkBudget fails when the data cap cannot cover downloading and uploading
// the video (its size counts twice).
func (a *Archiver) checkBudget(ctx context.Context, info domain.Info) error {
	if a.Budget == nil {
		return nil
	}
	remaining, limited, err := a.Budget.Remaining(ctx)
	if err != nil {
		return fmt.Errorf("check data cap: %w", err)
	}
	if need := 2 * max(info.EstimatedSize(), 0); limited && remaining < need {
		return fmt.Errorf("%w: need %d bytes, %d left", domain.ErrDataCap, need, remaining)
	}
	return nil
}

// transfer downloads, scrubs, uploads, verifies and deletes one video.
func (a *Archiver) transfer(ctx context.Context, res *Result, opts Options) Result {
	dir := filepath.Join(a.WorkDir, res.Identifier)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return res.fail(fmt.Errorf("create work directory: %w", err))
	}
	defer func() { _ = os.RemoveAll(dir) }()

	a.emit(EventDownloading, res)
	dl, err := a.Downloader.Download(ctx, res.URL, dir, opts.Fetch)
	if err != nil {
		return res.fail(fmt.Errorf("download: %w", err))
	}
	if err := a.scrubInfoFiles(dir, dl.Files); err != nil {
		return res.fail(err)
	}
	item := domain.Item{Identifier: res.Identifier, Metadata: a.Items.Metadata(dl.Info, opts.Collection, opts.Meta), Files: dl.Files}
	res.Metadata = item.Metadata

	a.emit(EventUploading, res)
	if err := a.Store.Upload(ctx, item); err != nil {
		return res.fail(fmt.Errorf("upload: %w", err))
	}
	a.emit(EventVerifying, res)
	if err := a.Store.Verify(ctx, item); err != nil {
		return res.fail(fmt.Errorf("verify upload: %w", err))
	}
	a.record(ctx, item.Files)
	res.Status = StatusDone
	res.ItemURL = itemURL(res.Identifier)
	a.emit(EventDone, res)
	return *res
}

// scrubInfoFiles rewrites every info.json in place without private data. Files
// are opened through an os.Root, so a path outside dir is rejected.
func (a *Archiver) scrubInfoFiles(dir string, files []domain.File) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open work directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	for i, f := range files {
		if filepath.Ext(f.Name) != ".json" {
			continue
		}
		rel, err := filepath.Rel(dir, f.Path)
		if err != nil {
			return fmt.Errorf("locate %s: %w", f.Name, err)
		}
		raw, err := root.ReadFile(rel)
		if err != nil {
			return fmt.Errorf("read %s: %w", f.Name, err)
		}
		clean, err := a.Items.Scrub(raw)
		if err != nil {
			return fmt.Errorf("scrub %s: %w", f.Name, err)
		}
		if err := root.WriteFile(rel, clean, 0o600); err != nil {
			return fmt.Errorf("write %s: %w", f.Name, err)
		}
		files[i].Size = int64(len(clean))
	}
	return nil
}

// record charges the transferred bytes (downloaded and uploaded) to the data
// cap. A failure to record never fails an upload that already succeeded.
func (a *Archiver) record(ctx context.Context, files []domain.File) {
	if a.Budget == nil {
		return
	}
	var total int64
	for _, f := range files {
		total += f.Size
	}
	_ = a.Budget.Record(ctx, 2*total)
}

// emit sends an event when a handler is set.
func (a *Archiver) emit(kind EventKind, res *Result) {
	if a.OnEvent != nil {
		a.OnEvent(Event{Kind: kind, URL: res.URL, Identifier: res.Identifier, Title: res.Title})
	}
}

// itemURL returns the public page of an item.
func itemURL(identifier string) string {
	return "https://archive.org/details/" + identifier
}

// RandomPause returns a Pause function that waits a random duration between
// minimum and maximum, or returns early when ctx is cancelled.
func RandomPause(minimum, maximum time.Duration) func(context.Context) error {
	return func(ctx context.Context) error {
		d := minimum
		if maximum > minimum {
			d += rand.N(maximum - minimum) // #nosec G404 -- jitter, not security
		}
		if d <= 0 {
			return ctx.Err()
		}
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
}
