package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var (
	// ErrCollectionRequired reports more than one video without a collection.
	// Where many videos go is the user's decision: into an own collection, which
	// archive.org creates for users with at least 50 items, or into a public one.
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
	// JobList names the list with the jobs of Options.KeepAs. Several lists can share
	// a work directory.
	JobList string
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
	// limiting, D36), right before the second one's site is contacted. A video
	// that needs no contact, because it is archived already, has no pause. It
	// returns an error when ctx is cancelled while waiting.
	Pause func(ctx context.Context) error
	// Routes, when set, knows whether a site may be asked through another route after a
	// bot check.
	Routes SiteRoutes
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
	// Dirs makes the directory of each video in WorkDir or RAMDir. nil makes
	// ordinary ones, which stay for ever when the program is killed.
	Dirs ports.WorkDirs
	// Access decides which videos may be archived and finds login sessions; nil
	// means that there are no sessions and no choices.
	Access *access.Guard
	// Private is where videos go that are only kept on the server. nil means that
	// such videos are not archived.
	Private ports.PrivateStore
	// Extras fetches the comments and the chat replay when Options ask for them.
	// nil archives videos without them, with a warning.
	Extras *ExtrasPipeline
	// UnknownSize is the room a video of unknown size gets at first when
	// Workers is more than 1, so that other videos keep running; a larger one
	// is tried again with all the room. 0 means DefaultUnknownSize.
	UnknownSize int64

	// Claims lets the programs of this computer take turns with an item; nil means that
	// there is only this one.
	Claims ports.ItemClaims

	// Holds tells whether anything may be sent to the archive; nil means always.
	Holds ports.UploadHolds
	// Sent remembers what commands send, and tells what others have sent to the same
	// item; nil remembers nothing.
	Sent ports.SentMemory
	// Now returns the current time; nil means the clock.
	Now func() time.Time

	claims     claims
	keys       keyState
	items      itemLocks
	absent     absences
	eventMu    sync.Mutex
	uploadOnce sync.Once
	uploadSem  chan struct{}
}

// Options controls one archive run.
type Options struct {
	// Collection is the target collection. Required for links that expand
	// to more than one video, except for a dry run.
	Collection string
	// Fetch holds cookies, proxy and stream mode for yt-dlp.
	Fetch domain.FetchOptions
	// Comments and Chat select what is archived next to a video; the zero values
	// mean nothing.
	Comments domain.CommentOptions
	Chat     domain.ChatMode
	// DryRun resolves and plans items without downloading or uploading. Of more than a
	// few videos only the first page is read; the others are planned from their
	// listing. PlanDetails reads all pages, as archiving does.
	DryRun      bool
	PlanDetails bool
	// Limit is the most videos to archive or plan; 0 means no limit. Videos that
	// the archive has already do not count, so the same list goes on where the
	// last run ended. What lies behind the limit is not looked at.
	Limit int
	// Meta holds custom metadata that overrides the generated values.
	Meta map[string][]string
	// FillIncomplete uploads into an existing item that has no media file
	// (for example after an interrupted upload) instead of reporting it.
	// Only useful for items the account owns.
	FillIncomplete bool
	// Visit says on whose behalf the site is asked, and so whose login sessions
	// may be used. nil means nobody's.
	Visit *access.Visit
	// OnEvent, when set, receives progress for this run. It overrides
	// Archiver.OnEvent so a shared Archiver can serve concurrent jobs.
	OnEvent func(Event)
	// ResumeIdentifier is only for an item whose ownership has been verified.
	// It is runtime state and is never serialized into durable job options.
	ResumeIdentifier string
	// UnverifiedItemIdentifier is a previous attempt's identifier, not proof of ownership.
	UnverifiedItemIdentifier string
	// Proof is the evidence of a queued job for the item it creates. nil means
	// that an interrupted upload cannot be continued. It is runtime state and
	// describes one video, so runs with several videos ignore it.
	Proof *UploadProof
	// claimed is the item among the programs of this computer; see claimItem.
	claimed ports.ItemClaim
	// KeepAs is the ID of a queued job. What it has downloaded of a video that its
	// site deletes after some time is kept for its next attempt; "" keeps nothing.
	// LastAttempt, when set, tells at the end of a failed run that there will not be
	// one. Both are runtime state.
	KeepAs      string
	LastAttempt func() bool

	// position and of number the video in a run of several.
	position, of int
	// link stands for the video across attempts, see linkOf.
	link string
	// approach, when set, is called before the site of the video is contacted. Its
	// error ends the video.
	approach func(ctx context.Context) error
	// refusal, when set, holds the refusal of an upload that a video of the same
	// run met. No other video of the run sends anything after it.
	refusal *atomic.Pointer[error]
	// probed is the metadata of the video when it was read a moment ago.
	probed *probedInfo
	// again looks at the video's own item without searching for others.
	again bool
	// maxDownload stops a download of unknown size when its directory grows
	// beyond this many bytes; 0 means no limit.
	maxDownload uint64
	// claim is the room the video holds, see Archiver.extraRoom.
	claim *claim
	// lasting marks a video that its site deletes after some time, and kept is the
	// download that an earlier attempt has made of it, or nil.
	lasting bool
	kept    *keptDownload
	// closed says that the video is not for everybody. Only then may its login be
	// used for what belongs to it.
	closed bool
}

// Archive processes every video behind url and reports the outcome of each.
// It returns an error only when the link cannot be resolved, the options are
// invalid, or ctx is cancelled; per-video failures are in the report.
func (a *Archiver) Archive(ctx context.Context, url string, opts Options) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	opts.Visit = a.visit(opts)
	entries, login, err := a.list(ctx, url, opts)
	if err != nil {
		return Report{}, fmt.Errorf("resolve %s: %w", url, err)
	}
	if len(entries) > 1 && opts.Collection == "" && !opts.DryRun {
		return Report{}, ErrCollectionRequired
	}
	opts.Meta = normalizeMeta(opts.Meta)
	return a.runAll(ctx, url, entries, login, opts)
}

// ArchiveMany archives the videos behind every link as one run: the pause
// between videos, the worker pool and the bot-check stop span all links, and
// a video listed by several links is archived once. Every link is accounted
// for: one that cannot be resolved gets a failed (or blocked) result and the
// run goes on, and one that adds no video gets a result with the reason. After
// a bot check while resolving, the remaining links are not contacted. More
// than one video in total requires a collection, unless it is a dry run.
//
// With opts.Proof, the item of an interrupted upload is looked at before the
// link, see resume.
func (a *Archiver) ArchiveMany(ctx context.Context, urls []string, opts Options) (report Report, err error) {
	defer func() { a.dropKept(ctx, opts, report) }()
	opts.Visit = a.visit(opts)
	identifier := opts.Proof.item()
	if len(urls) != 1 || identifier == "" {
		return a.archiveLinks(ctx, urls, opts)
	}
	earlier := Result{URL: urls[0]}
	own, done := a.resume(ctx, &earlier, identifier, opts)
	if done {
		return Report{Results: []Result{earlier}}, ctx.Err()
	}
	delivered := slices.ContainsFunc(opts.Proof.Journal.Files, func(f domain.SentFile) bool {
		return domain.IsMediaFile(f.Name) && (f.Accepted || f.Listed)
	})
	report, err = a.archiveLinks(ctx, urls, opts)
	if len(report.Results) != 1 || !errors.Is(report.Results[0].Err, domain.ErrUnavailable) {
		return report, err
	}
	switch result := &report.Results[0]; {
	case own.playable():
		// The video is safe, and nobody can fetch its side files any more.
		*result = a.finished(opts, &earlier)
	case delivered:
		result.Err = fmt.Errorf("%w; now it cannot be sent again: %w", domain.ErrUploadLost, result.Err)
	}
	return report, err
}

// archiveLinks archives the videos behind the links.
func (a *Archiver) archiveLinks(ctx context.Context, urls []string, opts Options) (Report, error) {
	opts.Meta = normalizeMeta(opts.Meta)
	list, err := a.resolveAll(ctx, urls, opts)
	if err != nil {
		return Report{}, err
	}
	if list.videos > 1 && opts.Collection == "" && !opts.DryRun {
		return Report{}, ErrCollectionRequired
	}
	report, err := a.runJobs(ctx, list.jobs, list.blocked, opts)
	report.Unseen, report.Lists, report.Taken = list.unseen, list.lists, list.videos
	return report, err
}

// archiveOne runs the full pipeline for one video.
func (a *Archiver) archiveOne(ctx context.Context, entry ports.Entry, opts Options) Result {
	res := Result{URL: entry.URL, StartedAt: entry.StartedAt}
	a.emit(opts, EventChecking, &res)

	quick := quickInfo(entry)
	if err := checkName(a.Items, quick); err != nil {
		return res.fail(err)
	}
	first := firstLook{identifier: a.Items.Identifier(quick), stream: quick.StreamID, uploads: a.items.count()}
	var done bool
	if !a.absent.take(entry.URL, first.uploads) {
		first.item, done = a.lookup(ctx, &res, quick, opts)
	}
	// The listing may name another extractor than the video's metadata, so
	// only the full metadata settles whose identifier it is.
	first.conflict = done && needsPage(res.Err)
	if done && !first.conflict {
		return res
	}
	res = Result{URL: entry.URL, StartedAt: entry.StartedAt}
	if err := a.notElsewhere(entry, first.identifier, opts); err != nil {
		return res.fail(err)
	}
	opts.kept = a.downloaded(opts, entry.ID)
	if err := a.checkServer(ctx, opts); err != nil {
		return res.fail(err)
	}

	info, decision, err := a.describe(ctx, &res, &opts)
	if err != nil {
		return res.fail(err)
	}
	item, free, ok := a.takeItem(ctx, &res, info, &opts, first)
	if !ok {
		return res
	}
	defer free()
	if err := checkStream(info); err != nil {
		return res.fail(err)
	}
	if decision.Action == access.KeepPrivate {
		if kept, err := a.kept(ctx, &res); err != nil || kept {
			return res.fail(cmp.Or(err, domain.ErrKeptPrivate))
		}
	}
	if opts.DryRun {
		return a.plan(ctx, res, info, opts)
	}
	return a.send(ctx, res, info, opts, item)
}

// send transfers the video and learns from the answer whether the keys and the collection
// can be used.
func (a *Archiver) send(ctx context.Context, res Result, info domain.Info, opts Options, item existingState) Result {
	changes := a.keyChanges()
	out := a.transferInRoom(ctx, res, info, opts, item)
	if a.refusedOldKeys(changes, out.Err) {
		return out.fail(fmt.Errorf("%w: %v", errKeysReplaced, out.Err))
	}
	out.Err = a.noteRefusal(out.Err, !item.found)
	return out
}

// plan says what a run would archive.
func (a *Archiver) plan(ctx context.Context, res Result, info domain.Info, opts Options) Result {
	res.Status = StatusPlanned
	res.Metadata = a.Items.Metadata(info, opts.Collection, opts.Meta)
	res.Plan = PlanExtras(info, opts.Comments, opts.Chat)
	res.Duration = time.Duration(info.Duration * float64(time.Second))
	// A size that makes no sense is reported by the download.
	res.Size, _ = info.EstimatedSize()
	if err := a.checkRoom(ctx, info, opts); err != nil {
		return res.fail(err)
	}
	return res
}

// needsPage reports an answer of the archive that only the page of the video can
// settle.
func needsPage(err error) bool {
	return errors.Is(err, domain.ErrIdentifierTaken) || errors.Is(err, domain.ErrItemUncertain) || errors.Is(err, errOneStream)
}

// describe finds out what the video is and whether it may be archived. The site is
// asked, unless an earlier attempt of the job has downloaded the video: the site may
// have deleted it since.
func (a *Archiver) describe(ctx context.Context, res *Result, opts *Options) (domain.Info, access.Decision, error) {
	if opts.kept == nil {
		return a.look(ctx, res, opts)
	}
	return a.recall(ctx, res, opts)
}

// checkServer looks for problems that every video would meet, before the site of this
// one is asked. A video that is on the disk already needs no room there, and gives
// some back when it is done.
func (a *Archiver) checkServer(ctx context.Context, opts Options) error {
	if opts.DryRun {
		return nil
	}
	if err := a.held(ctx); err != nil {
		return err
	}
	if err := a.checkKeys(ctx); err != nil || opts.kept != nil {
		return err
	}
	return a.checkDisk()
}

// held returns domain.ErrUploadsHeld while nothing may be sent to the archive.
func (a *Archiver) held(ctx context.Context) error {
	if a.Holds == nil {
		return nil
	}
	hold, err := a.Holds.UploadHold(ctx)
	if err != nil {
		return fmt.Errorf("look whether uploads are held: %w", err)
	}
	return hold.Err()
}

// transfer downloads, scrubs, uploads, verifies and deletes one video with what
// belongs to it.
func (a *Archiver) transfer(
	ctx context.Context,
	res *Result,
	opts Options,
	base string,
	existing existingState,
) (out Result) {
	opts.Visit = a.visit(opts)
	dir, err := a.openTransferDir(base, opts)
	if err != nil {
		return res.fail(fmt.Errorf("create work directory: %w", err))
	}
	defer func() { dir.close(ctx, out, opts) }()
	dl, decision, err := a.capture(ctx, res, dir, opts)
	if err != nil {
		return res.fail(err)
	}
	opts.closed = decision.Audience.Restricted()
	if err := a.addExtras(ctx, res, &dl, dir.path, opts); err != nil {
		return res.fail(err)
	}
	item := domain.Item{Identifier: res.Identifier, Files: dl.Files,
		Metadata: withNotes(a.Items.Metadata(dl.Info, opts.Collection, opts.Meta), res.Extras, opts.Comments.Mode)}
	res.Metadata = item.Metadata
	if decision.Action != access.Publish {
		return a.keep(ctx, res, opts, item, dl.Info, decision)
	}
	return a.publish(ctx, res, opts, item, existing, dl.Info)
}

// capture downloads the video, decides about it with what the site said meanwhile and
// removes private data. What an earlier attempt has downloaded is judged again, too.
func (a *Archiver) capture(
	ctx context.Context, res *Result, dir transferDir, opts Options,
) (dl ports.Download, decision access.Decision, err error) {
	if opts.kept != nil {
		dl = opts.kept.files
	} else {
		a.emit(opts, EventDownloading, res)
		if dl, err = a.download(ctx, res.URL, dir.path, opts); err != nil {
			opts.Visit.Failed(ctx, res.URL, err)
			return dl, decision, err
		}
	}
	if decision, err = a.settle(ctx, res, opts, dl.Info); err != nil {
		return dl, decision, fmt.Errorf("check downloaded metadata: %w", err)
	}
	if opts.kept != nil {
		return dl, decision, nil // it was cleaned before it was kept
	}
	if err := a.scrubInfoFiles(dir.path, dl.Files); err != nil {
		return dl, decision, err
	}
	if dir.lasting {
		if err := noteDownload(dir.path, dl, decision.Audience); err != nil {
			a.Warn(fmt.Sprintf("the download is not kept for another attempt: %v", err))
		}
	}
	return dl, decision, nil
}

func (a *Archiver) createTransferDir(base string) (dir string, remove func() error, err error) {
	if a.Dirs != nil {
		return a.Dirs.Create(base)
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", nil, err
	}
	dir, err = os.MkdirTemp(base, "yt2aorg-")
	return dir, func() error { return os.RemoveAll(dir) }, err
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
		n += c.owed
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
		} else {
			c.owed = 0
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

// emit reports a step of one video.
func (a *Archiver) emit(opts Options, kind EventKind, res *Result) {
	a.announce(opts, Event{Kind: kind, URL: res.URL, Identifier: res.Identifier, Title: res.Title,
		Position: opts.position, Of: opts.of})
}

// announce sends an event when a handler is set.
func (a *Archiver) announce(opts Options, event Event) {
	handler := opts.OnEvent
	if handler == nil {
		handler = a.OnEvent
	}
	if handler != nil {
		a.eventMu.Lock()
		defer a.eventMu.Unlock()
		handler(event)
	}
}

// Warn reports what a tool left out of a run, through OnEvent.
func (a *Archiver) Warn(detail string) {
	if a.OnEvent == nil {
		return
	}
	a.eventMu.Lock()
	defer a.eventMu.Unlock()
	a.OnEvent(Event{Kind: EventWarning, Detail: detail})
}

// itemURL returns the public page of an item.
func itemURL(identifier string) string {
	return "https://archive.org/details/" + identifier
}
