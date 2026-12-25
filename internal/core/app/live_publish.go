package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// onSegment takes over one closed segment from the recorder. The recorder may
// call it from another goroutine, but never concurrently.
func (r *liveRun) onSegment(ctx context.Context, segment domain.LiveSegment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failure != nil {
		return r.failure
	}
	err := r.accept(ctx, segment)
	if err != nil && ctx.Err() == nil {
		r.failure = err
	}
	return err
}

func (r *liveRun) accept(ctx context.Context, segment domain.LiveSegment) error {
	defer r.limitTime()()
	var known bool
	err := r.retry(ctx, fmt.Sprintf("save live segment %d", segment.Sequence), func() (err error) {
		segment, known, err = r.checkpoint(ctx, segment)
		return err
	})
	if err != nil || known {
		return err
	}
	// The site is asked about every segment, also while uploads fail: nobody
	// can tell later whether the stream was public now.
	refused := r.judge(ctx, segment, r.writtenAt(segment.Path))
	if errors.Is(refused, domain.ErrBotCheck) {
		return refused // the queue must pause the site now
	}
	failed := r.publishAllowed(ctx)
	if refused == nil {
		r.keepThumbnail(ctx)
	}
	var final *liveStop
	switch {
	case errors.As(failed, &final) || failed != nil && ctx.Err() != nil:
		return failed
	case refused != nil && !errors.Is(refused, errLiveUndecided):
		return refused
	}
	saved, err := r.Segments.GetLiveSegment(ctx, segment.JobID, segment.Sequence)
	switch {
	case err != nil:
		return err
	case !saved.UploadedAt.IsZero():
		r.emit(EventDownloading, r.result)
		return nil
	}
	// The recording is healthy, so it goes on. The segment is tried again with
	// the next one and after the stream; the disk limits end this.
	r.warn(fmt.Errorf("live segment %d waits on disk: %w", segment.Sequence, errors.Join(refused, failed)))
	if err := r.hold(ctx, segment); err != nil {
		return err
	}
	if holdsBack(failed) {
		r.progressed(ctx)
	}
	return nil
}

// checkpoint enters a closed segment in the ledger before anything else
// happens to it. known is true when the archive already holds the segment.
func (r *liveRun) checkpoint(
	ctx context.Context,
	segment domain.LiveSegment,
) (saved domain.LiveSegment, known bool, err error) {
	path, err := r.privatePath(segment.Path)
	if err != nil {
		return segment, false, &liveStop{err}
	}
	info, err := os.Stat(path)
	if err != nil {
		return segment, false, fmt.Errorf("stat live segment: %w", err)
	}
	segment.Path, segment.Size = path, info.Size()
	previous, err := r.Segments.GetLiveSegment(ctx, segment.JobID, segment.Sequence)
	switch {
	case errors.Is(err, domain.ErrLiveSegmentNotFound):
	case err != nil:
		return segment, false, err
	case !previous.UploadedAt.IsZero():
		return segment, true, r.dropDuplicate(ctx, previous, segment)
	case previous.Name != segment.Name, previous.Path != path && fileExists(previous.Path):
		return segment, false, repeatedSegment(segment, previous)
	}
	if err := r.Segments.SaveLiveSegment(ctx, segment); err != nil {
		return segment, false, err
	}
	r.state.Coverage.add(r.last == 0, segment.CoverageKnown, segment.LiveFromStart, segment.CapturedAt)
	r.last = max(r.last, segment.Sequence)
	if err := r.saveState(); err != nil {
		return segment, false, err
	}
	return segment, false, nil
}

// dropDuplicate deletes a segment that was delivered again after its upload,
// which happens when a run ends between the checkpoint and the deletion. The
// file goes only when it is the archived one, never because its number is.
func (r *liveRun) dropDuplicate(ctx context.Context, uploaded, segment domain.LiveSegment) error {
	if uploaded.Name != segment.Name || uploaded.Size != segment.Size {
		return repeatedSegment(segment, uploaded)
	}
	present, err := r.Archive.Present(ctx, r.segmentItem(segment))
	switch {
	case errors.Is(err, domain.ErrRemoteFileDiffers), err == nil && !present:
		return repeatedSegment(segment, uploaded)
	case err != nil:
		return fmt.Errorf("check live segment %d: %w", segment.Sequence, err)
	}
	r.discard(segment.Path)
	return nil
}

func repeatedSegment(segment, previous domain.LiveSegment) error {
	return &liveStop{fmt.Errorf("live segment %d was recorded twice: %s (%d bytes) is kept, %s (%d bytes) has the same number",
		segment.Sequence, segment.Name, segment.Size, previous.Name, previous.Size)}
}

// segmentItem describes segments as files of the job's item.
func (r *liveRun) segmentItem(segments ...domain.LiveSegment) domain.Item {
	item := domain.Item{Identifier: r.result.Identifier, Metadata: r.describeItem()}
	for _, segment := range segments {
		item.Files = append(item.Files, domain.File{Name: segment.Name, Path: segment.Path, Size: segment.Size})
	}
	return item
}

// hold keeps a segment that cannot be published yet. Its file leaves the
// recorder's directory, so the recorder goes on as after an upload.
func (r *liveRun) hold(ctx context.Context, segment domain.LiveSegment) error {
	dir := filepath.Join(r.absoluteDir(), liveHeldDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("hold live segment: %w", err)
	}
	path := filepath.Join(dir, filepath.Base(segment.Path))
	if err := os.Rename(segment.Path, path); err != nil {
		return fmt.Errorf("hold live segment: %w", err)
	}
	segment.Path = path
	return r.Segments.SaveLiveSegment(ctx, segment)
}

// locate finds the file of a segment that is not uploaded yet. The saved path
// is outdated when the work directory has moved, or when a run ended while
// the segment was being held.
func (r *liveRun) locate(segment domain.LiveSegment) (string, os.FileInfo, error) {
	name := filepath.Base(segment.Name)
	for _, candidate := range []string{
		segment.Path, filepath.Join(r.dir, name), filepath.Join(r.dir, liveHeldDir, name),
	} {
		path, err := r.privatePath(candidate)
		if err != nil {
			continue
		}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, info, nil
		}
	}
	return "", nil, fmt.Errorf("live segment %d (%s) is missing from its private work directory", segment.Sequence, segment.Name)
}

// discard deletes a file the archive holds. A file that cannot be deleted now
// is removed with the work directory.
func (r *liveRun) discard(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		r.warn(fmt.Errorf("delete live segment: %w", err))
	}
}
