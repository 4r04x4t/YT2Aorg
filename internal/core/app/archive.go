package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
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

const budgetRecordTimeout = 5 * time.Second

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
	// OnEvent, when set, receives progress events. Calls are serialized, so
	// the handler never runs concurrently with itself.
	OnEvent func(Event)
	// Pause, when set, runs between two videos of the same worker (rate
	// limiting, D36). It returns an error when ctx is cancelled while waiting.
	Pause func(ctx context.Context) error
	// Workers is how many videos are processed at the same time. 0 or 1
	// means strictly sequential (D5): each video is downloaded, uploaded,
	// verified and deleted before the next starts. Every worker follows the
	// same rule for its own video.
	Workers int
	// Uploads caps how many uploads run at the same time across workers.
	// 0 means no cap beyond the number of workers.
	Uploads int
	// RAMDir, when set, is a RAM-backed directory (e.g. /dev/shm) used
	// instead of WorkDir for videos of known size that fit in it with
	// ReserveBytes to spare.
	RAMDir string
	// UnknownSize is assumed for videos whose size is not known in advance;
	// 0 means DefaultUnknownSize.
	UnknownSize int64

	claims     claims
	eventMu    sync.Mutex
	uploadOnce sync.Once
	uploadSem  chan struct{}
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
	// FillIncomplete uploads into an existing item that has no media file
	// (for example after an interrupted upload) instead of reporting it.
	// Only useful for items the account owns.
	FillIncomplete bool
	// IncludeMembersOnly archives members-only videos instead of skipping
	// them. Only for content the user may publish.
	IncludeMembersOnly bool
	// RequirePublicAvailability blocks content not explicitly reported public.
	RequirePublicAvailability bool
	// OnEvent, when set, receives progress for this run. It overrides
	// Archiver.OnEvent so a shared Archiver can serve concurrent jobs.
	OnEvent func(Event)
	// ResumeIdentifier is only for an item whose ownership has been verified.
	// It is runtime state and is never serialized into durable job options.
	ResumeIdentifier string
	// UnverifiedItemIdentifier is a previous attempt's identifier, not proof of ownership.
	UnverifiedItemIdentifier string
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
	return a.runAll(ctx, entries, opts)
}

// ArchiveMany archives the videos behind every link as one run: the pause
// between videos, the worker pool and the bot-check stop span all links, and
// a video listed by several links is archived once. A link that cannot be
// resolved gets a failed (or blocked) result and the run goes on; after a bot
// check while resolving, the remaining links are not contacted. More than
// one video in total requires a collection.
func (a *Archiver) ArchiveMany(ctx context.Context, urls []string, opts Options) (Report, error) {
	jobs, videos, err := a.resolveAll(ctx, urls, opts)
	if err != nil {
		return Report{}, err
	}
	if videos > 1 && opts.Collection == "" {
		return Report{}, ErrCollectionRequired
	}
	return a.runJobs(ctx, jobs, opts)
}

// resolveAll lists the videos behind every link in order, without duplicates,
// and counts them. Unresolvable links become finished jobs.
func (a *Archiver) resolveAll(ctx context.Context, urls []string, opts Options) ([]job, int, error) {
	var (
		jobs    []job
		videos  int
		blocked bool
		seen    = map[string]bool{}
	)
	for _, url := range urls {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if blocked {
			jobs = append(jobs, job{done: notAttempted(url)})
			continue
		}
		entries, err := a.Resolver.Entries(ctx, url, opts.Fetch)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, 0, ctxErr
			}
			res := ResultFor(url, fmt.Errorf("resolve %s: %w", url, err))
			jobs = append(jobs, job{done: &res})
			blocked = errors.Is(err, domain.ErrBotCheck)
			continue
		}
		for _, e := range entries {
			if key := entryKey(e); !seen[key] {
				seen[key] = true
				jobs = append(jobs, job{entry: e})
				videos++
			}
		}
	}
	return jobs, videos, nil
}

// entryKey identifies a video across links.
func entryKey(e ports.Entry) string {
	if e.ID == "" {
		return e.URL
	}
	return e.Extractor + "\x00" + e.ID
}

// archiveOne runs the full pipeline for one video.
func (a *Archiver) archiveOne(ctx context.Context, entry ports.Entry, opts Options) Result {
	res := Result{URL: entry.URL}
	a.emit(opts, EventChecking, &res)

	quick := domain.Info{ID: entry.ID, Extractor: entry.Extractor, WebpageURL: entry.URL, Title: entry.Title}
	var existingFiles []string
	if existing, found, err := a.Store.Find(ctx, quick); err != nil {
		return res.fail(fmt.Errorf("check archive: %w", err))
	} else if found {
		if err := checkExistingOwnership(existing, opts); err != nil {
			return res.fail(err)
		}
		files, skip := existingItemDecision(existing, opts)
		if skip {
			return res.skip(existing)
		}
		existingFiles = files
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
			if err := checkExistingOwnership(existing, opts); err != nil {
				return res.fail(err)
			}
			files, skip := existingItemDecision(existing, opts)
			if skip {
				return res.skip(existing)
			}
			existingFiles = files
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
	claim, err := a.claim(ctx, info, opts.Fetch.Mode())
	if err != nil {
		return res.fail(err)
	}
	defer a.release(claim)
	if claim.maxFilesize > 0 {
		opts.Fetch.MaxFilesize = claim.maxFilesize
	}
	return a.transfer(ctx, &res, opts, claim.dir, existingFiles)
}

func checkExistingOwnership(existing domain.ExistingItem, opts Options) error {
	if opts.UnverifiedItemIdentifier != "" && existing.Identifier == opts.UnverifiedItemIdentifier {
		return domain.ErrItemOwnershipUnverified
	}
	return nil
}

func existingItemDecision(existing domain.ExistingItem, opts Options) ([]string, bool) {
	if opts.ResumeIdentifier != "" && existing.Identifier == opts.ResumeIdentifier {
		return append([]string(nil), existing.Files...), false
	}
	return nil, existing.HasMedia || !opts.FillIncomplete
}

// checkPolicy applies the archiving rules that depend on the video's state.
func checkPolicy(info domain.Info, opts Options) error {
	switch info.LiveStatus {
	case "is_live", "is_upcoming", "post_live":
		return fmt.Errorf("%w (%s)", ErrLiveNotFinished, info.LiveStatus)
	}
	return checkAccessPolicy(info, opts)
}

func checkAccessPolicy(info domain.Info, opts Options) error {
	switch info.Availability {
	case "private", "needs_auth":
		return domain.ErrAccessUnverified
	case "subscriber_only", "premium_only":
		if opts.RequirePublicAvailability || !opts.IncludeMembersOnly {
			return fmt.Errorf("%w (%s)", domain.ErrMembersOnly, info.Availability)
		}
	case "public":
	default:
		if opts.RequirePublicAvailability {
			return domain.ErrAccessUnverified
		}
	}
	if info.AgeLimit >= 18 && opts.Fetch.CookiesFile == "" {
		return domain.ErrAgeRestricted
	}
	return nil
}

// transfer downloads, scrubs, uploads, verifies and deletes one video.
func (a *Archiver) transfer(
	ctx context.Context,
	res *Result,
	opts Options,
	base string,
	existingFiles []string,
) Result {
	dir, err := createTransferDir(base)
	if err != nil {
		return res.fail(fmt.Errorf("create work directory: %w", err))
	}
	defer func() { _ = os.RemoveAll(dir) }()

	a.emit(opts, EventDownloading, res)
	dl, err := a.download(ctx, res.URL, dir, opts.Fetch)
	if err != nil {
		return res.fail(err)
	}
	if err := a.checkDownloadedPolicy(dl.Info, res.Identifier, opts); err != nil {
		return res.fail(fmt.Errorf("check downloaded metadata: %w", err))
	}
	if err := a.scrubInfoFiles(dir, dl.Files); err != nil {
		return res.fail(err)
	}
	item := domain.Item{Identifier: res.Identifier, Metadata: a.Items.Metadata(dl.Info, opts.Collection, opts.Meta), Files: dl.Files}
	res.Metadata = item.Metadata

	uploadItem := item
	if len(existingFiles) > 0 {
		uploaded := make(map[string]bool, len(existingFiles))
		for _, name := range existingFiles {
			uploaded[name] = true
		}
		uploadItem.Files = make([]domain.File, 0, len(item.Files))
		for _, file := range item.Files {
			if !uploaded[file.Name] {
				uploadItem.Files = append(uploadItem.Files, file)
			}
		}
	}
	release, err := a.acquireUpload(ctx)
	if err != nil {
		return res.fail(err)
	}
	// Reserve the full upload charge before sending bytes, including on failure.
	uploadBytes, measureErr := filesSize(uploadItem.Files)
	if measureErr != nil {
		measureErr = fmt.Errorf("measure upload data: %w", measureErr)
	}
	if err := a.charge(ctx, uploadBytes, false, measureErr); err != nil {
		release()
		return res.fail(err)
	}
	a.emit(opts, EventUploading, res)
	if len(uploadItem.Files) > 0 {
		err = a.upload(ctx, uploadItem)
	} else {
		err = nil
	}
	release()
	if err != nil {
		return res.fail(fmt.Errorf("upload: %w", err))
	}
	a.emit(opts, EventVerifying, res)
	if err := a.Store.Verify(ctx, item); err != nil {
		return res.fail(fmt.Errorf("verify upload: %w", err))
	}
	res.Status = StatusDone
	res.ItemURL = itemURL(res.Identifier)
	a.emit(opts, EventDone, res)
	return *res
}

func (a *Archiver) upload(ctx context.Context, item domain.Item) error {
	if a.Budget == nil {
		return a.Store.Upload(ctx, item)
	}
	store, ok := a.Store.(ports.RetryAccountingArchive)
	if !ok {
		return errors.New("archive store does not support upload retry accounting")
	}
	return store.UploadWithRetryCharge(ctx, item, func(ctx context.Context, n int64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return a.charge(ctx, n, false, nil)
	})
}

func createTransferDir(base string) (string, error) {
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(base, "yt2aorg-")
}

func (a *Archiver) download(ctx context.Context, url, dir string, fetch domain.FetchOptions) (ports.Download, error) {
	dl, downloadErr := a.Downloader.Download(ctx, url, dir, fetch)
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

func (a *Archiver) checkDownloadedPolicy(info domain.Info, identifier string, opts Options) error {
	if !opts.RequirePublicAvailability {
		return nil
	}
	if a.Items.Identifier(info) != identifier {
		return fmt.Errorf("%w: downloaded metadata identity changed", domain.ErrAccessUnverified)
	}
	return checkPolicy(info, opts)
}

// acquireUpload waits for an upload slot (threads.uploads) and returns the
// function that frees it.
func (a *Archiver) acquireUpload(ctx context.Context) (func(), error) {
	a.uploadOnce.Do(func() {
		if a.Uploads > 0 {
			a.uploadSem = make(chan struct{}, a.Uploads)
		}
	})
	if a.uploadSem == nil {
		return func() {}, nil
	}
	select {
	case a.uploadSem <- struct{}{}:
		return func() { <-a.uploadSem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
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

// charge records downloaded bytes even after another worker's failure, but
// refuses new uploads once accounting is known to be incomplete.
func (a *Archiver) charge(ctx context.Context, n int64, transferred bool, measureErr error) error {
	if a.Budget == nil {
		return nil
	}
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.budgetErr != nil && !transferred {
		return c.budgetErr
	}
	if measureErr != nil {
		c.budgetErr = errors.Join(c.budgetErr, measureErr)
		if !transferred {
			return c.budgetErr
		}
	}
	if n > 0 {
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), budgetRecordTimeout)
		var err error
		if transferred {
			err = a.Budget.Record(recordCtx, n)
		} else {
			err = a.reserveUploadBudget(recordCtx, n)
		}
		cancel()
		if err != nil {
			var capErr *dataCapRetryError
			if !transferred && errors.As(err, &capErr) {
				return err
			}
			c.budgetErr = errors.Join(c.budgetErr, fmt.Errorf("record data cap usage: %w", err))
		}
	}
	return c.budgetErr
}

func (a *Archiver) reserveUploadBudget(ctx context.Context, n int64) error {
	var retryAt time.Time
	budget, canRetry := a.Budget.(interface{ ResetAt() time.Time })
	if canRetry {
		retryAt = budget.ResetAt()
	}
	allowed, err := a.Budget.RecordIfAvailable(ctx, n)
	if err != nil {
		return err
	}
	if allowed {
		return nil
	}
	message := fmt.Sprintf("%s: upload needs %d bytes", domain.ErrDataCap, n)
	return &dataCapRetryError{retryAt: retryAt, message: message}
}

// filesSize returns the total size of files.
func filesSize(files []domain.File) (int64, error) {
	var total int64
	for _, f := range files {
		if f.Size < 0 || f.Size > math.MaxInt64-total {
			return total, errors.New("upload file sizes exceed supported range")
		}
		total += f.Size
	}
	return total, nil
}

// dirSize returns the total size of the regular files under dir.
func dirSize(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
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

// emit sends an event when a handler is set.
func (a *Archiver) emit(opts Options, kind EventKind, res *Result) {
	handler := opts.OnEvent
	if handler == nil {
		handler = a.OnEvent
	}
	if handler != nil {
		a.eventMu.Lock()
		defer a.eventMu.Unlock()
		handler(Event{Kind: kind, URL: res.URL, Identifier: res.Identifier, Title: res.Title})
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
