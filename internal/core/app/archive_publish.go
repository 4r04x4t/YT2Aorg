package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// journalingArchive is implemented by an archive that can tell which file it is
// about to send. Queued jobs need it to continue an interrupted upload.
type journalingArchive interface {
	// FindOwn looks only at the item that has the video's own identifier.
	FindOwn(ctx context.Context, info domain.Info) (domain.ExistingItem, bool, error)
	// Item returns the item with this identifier, whatever it holds.
	Item(ctx context.Context, identifier string) (domain.ExistingItem, bool, error)
	// UploadAnnounced uploads the files of item in order. It calls announce
	// before it sends a file and accepted as soon as the archive has confirmed
	// it, and stops when either fails. create sends the metadata for a new item;
	// charge may be nil.
	UploadAnnounced(ctx context.Context, item domain.Item, create bool,
		announce func(context.Context, domain.SentFile) error, accepted func(context.Context) error,
		charge func(context.Context, int64) error) error
}

// sending is the plan of one upload.
type sending struct {
	files []domain.File
	// verify are the files the archive must list afterwards.
	verify []domain.File
	// create is false when the item exists and is this job's own.
	create bool
	// announce, when set, is told about every file before it is sent, and sent
	// is called after each one that the archive has confirmed.
	announce func(context.Context, domain.SentFile) error
	sent     func(context.Context) error
	// blind, when set, is called before files are sent that nobody announces.
	blind func(context.Context) error
}

// publish uploads what the item lacks of the downloaded files, and verifies it.
// info is the metadata of the download.
func (a *Archiver) publish(
	ctx context.Context,
	res *Result,
	opts Options,
	item domain.Item,
	existing existingState,
	info domain.Info,
) Result {
	item.Files = uploadOrder(item.Files)
	release, err := a.acquireUpload(ctx)
	if err != nil {
		return res.fail(err)
	}
	if cause := opts.refusedInRun(); cause != nil {
		release()
		res.Status, res.Err = StatusBlocked, notAttempted(res.URL, cause).Err
		return *res
	}
	plan, done := a.planUpload(ctx, res, opts, item.Files, existing, info)
	if done {
		release()
		return *res
	}
	// Reserve the full upload charge before sending bytes, including on failure.
	uploadBytes, measureErr := filesSize(plan.files)
	if measureErr != nil {
		measureErr = fmt.Errorf("measure upload data: %w", measureErr)
	}
	if err := a.charge(ctx, uploadBytes, false, measureErr); err != nil {
		release()
		return res.fail(err)
	}
	a.emit(opts, EventUploading, res)
	item.Files = plan.files
	plan.watch(res)
	if len(plan.files) > 0 {
		a.noteSending(opts)
		err = a.upload(ports.WithArchiveWait(ctx, func(wait time.Duration) { a.archiveBusy(opts, res, wait) }), item, plan)
		opts.noteRefusal(err) // before release, so that a waiting upload sees it
	}
	release()
	video := originOf(a.Items, info, opts)
	if err != nil {
		a.items.finished(res.Identifier, video, err)
		noteSent(opts, err)
		res.uploadFailed(err)
		return res.fail(fmt.Errorf("upload: %w", err))
	}
	a.emit(opts, EventVerifying, res)
	item.Files = plan.verify
	err = a.Store.Verify(ctx, item)
	a.items.finished(res.Identifier, video, err)
	noteSent(opts, err)
	if err != nil {
		if opts.Proof.sentTo(res.Identifier) {
			// The archive has accepted every file. What the next attempt would do
			// is done here, because this may have been the last attempt.
			if _, done := a.resume(ctx, res, res.Identifier, opts); done {
				return *res
			}
		}
		return res.fail(fmt.Errorf("verify upload: %w", err))
	}
	return a.finished(opts, res)
}

// resume asks the archive about the item that the evidence of the job is about.
// It asks nobody else: an upload that is complete, or that the archive is still
// processing, needs neither the video nor its site. done is true when res holds
// the outcome. Otherwise own is the unfinished item of the job, if there is one.
func (a *Archiver) resume(ctx context.Context, res *Result, identifier string, opts Options) (own *ownItem, done bool) {
	store, ok := a.Store.(journalingArchive)
	if !ok {
		return nil, false
	}
	res.Identifier = identifier
	existing, found, err := store.Item(ctx, identifier)
	if err != nil {
		res.fail(opts.Proof.unanswered(fmt.Errorf("check archive: %w", err)))
		return nil, true
	}
	item, done, _ := a.lookupOwn(ctx, res, identifier, existing, found, opts)
	return item.own, done
}

// finished records that the item is complete.
func (a *Archiver) finished(opts Options, res *Result) Result {
	res.Status = StatusDone
	res.ItemURL = itemURL(res.Identifier)
	a.emit(opts, EventDone, res)
	return *res
}

// planUpload decides which files to send. done is true when res already holds
// the outcome.
//
// The item is looked at once more, because the download may have taken hours:
// somebody else, such as the server of the same user, may have created the item
// since, or the archive may list by now what an earlier attempt sent.
func (a *Archiver) planUpload(
	ctx context.Context, res *Result, opts Options, files []domain.File, existing existingState, info domain.Info,
) (plan sending, done bool) {
	if _, ok := a.Store.(journalingArchive); !ok {
		plan = sending{files: withoutNames(files, existing.files), verify: files, create: true}
		if opts.Proof != nil {
			plan.blind = opts.Proof.sendWithoutProof
		}
		return plan, false
	}
	opts.again = true
	current, done := a.lookup(ctx, res, info, opts)
	if done {
		return sending{}, true
	}
	if opts.Proof == nil {
		return sending{files: withoutNames(files, current.files), verify: files, create: true}, false
	}
	if current.own != nil {
		var err error
		if files, err = current.own.lacks(files); err != nil {
			res.fail(err)
			return sending{}, true
		}
	}
	if err := opts.Proof.awaitMedia(files); err != nil {
		res.fail(err)
		return sending{}, true
	}
	if len(files) == 0 {
		a.finished(opts, res)
		return sending{}, true
	}
	plan = sending{files: files, verify: files, create: current.own == nil}
	plan.announce, plan.sent = opts.Proof.follow(res, current, files)
	return plan, false
}

// find asks the archive for the video.
func (a *Archiver) find(ctx context.Context, info domain.Info, opts Options) (domain.ExistingItem, bool, error) {
	if store, ok := a.Store.(journalingArchive); ok && opts.again {
		return store.FindOwn(ctx, info)
	}
	return a.Store.Find(ctx, info)
}

// uploadOrder puts the info.json first and the media last. The info.json is
// what proves that an interrupted upload is this job's. Media at the end means
// that an item with the video lacks nothing else, and that a file that is
// slow to upload does not hold up the proof.
func uploadOrder(files []domain.File) []domain.File {
	rank := func(file domain.File) int {
		switch {
		case provesOwner(file.Name):
			return 0
		case domain.IsMediaFile(file.Name):
			return 2
		}
		return 1
	}
	files = slices.Clone(files)
	slices.SortStableFunc(files, func(a, b domain.File) int { return rank(a) - rank(b) })
	return files
}

// withoutNames returns the files whose names are not in uploaded.
func withoutNames(files []domain.File, uploaded []string) []domain.File {
	left := make([]domain.File, 0, len(files))
	for _, file := range files {
		if !slices.Contains(uploaded, file.Name) {
			left = append(left, file)
		}
	}
	return left
}

// upload sends the files of item as plan says.
func (a *Archiver) upload(ctx context.Context, item domain.Item, plan sending) error {
	var charge func(context.Context, int64) error
	if a.Budget != nil {
		charge = func(ctx context.Context, n int64) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return a.charge(ctx, n, false, nil)
		}
	}
	if store, ok := a.Store.(journalingArchive); ok && plan.announce != nil {
		return store.UploadAnnounced(ctx, item, plan.create, plan.announce, plan.sent, charge)
	}
	if plan.blind != nil {
		if err := plan.blind(ctx); err != nil {
			return err
		}
	}
	if charge == nil {
		return a.Store.Upload(ctx, item)
	}
	store, ok := a.Store.(ports.RetryAccountingArchive)
	if !ok {
		return errors.New("archive store does not support upload retry accounting")
	}
	return store.UploadWithRetryCharge(ctx, item, charge)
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
