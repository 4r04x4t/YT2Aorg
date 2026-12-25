package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Recording while uploads are held (ADR-0013)
//
// After a spam verdict nothing is sent to archive.org until the owner has decided about
// the refused upload. A stream does not wait for that. It is recorded as always, and its
// segments stay on the disk. archive.org is not even asked anything meanwhile. After the
// hold a recording that still runs uploads them with its next segment, and the job of one
// that is over is started again.
//
// The refused upload may be a segment of this very stream. Then the recording goes on just
// the same, and the job ends as blocked with the verdict.

// errHeldNoRoom ends a recording for which there is no room, because nothing may be
// uploaded that would make some.
var errHeldNoRoom = fmt.Errorf("the recording waits for room: %w", domain.ErrUploadsHeld)

// heldNoRoomPause is short: what is not recorded in the meantime is lost.
const heldNoRoomPause = time.Minute

// sendable returns why nothing may be sent to archive.org now, or nil. When nobody can
// tell, nothing is sent either.
func (r *liveRun) sendable(ctx context.Context) error {
	if r.Holds == nil || r.recording != nil {
		return nil
	}
	hold, err := r.Holds.UploadHold(ctx)
	if err != nil {
		return fmt.Errorf("look whether uploads are held: %w", err)
	}
	if hold.Open() {
		if r.held {
			// The owner has decided. If that was not about this item, the archive's
			// client still knows the refusal.
			r.held, r.refused = false, nil
		}
		return nil
	}
	r.held = true
	switch {
	case hold.Item == "" || hold.Item != r.result.Identifier:
		return hold.Err()
	case r.refused != nil:
		return r.refused
	}
	return fmt.Errorf("%w: it was refused before, so it is not sent again: %s", domain.ErrArchiveSpam, hold.Message)
}

// holdsBack reports an error that keeps footage on the disk until the owner decides.
func holdsBack(err error) bool {
	return errors.Is(err, domain.ErrUploadsHeld) || errors.Is(err, domain.ErrArchiveRefused)
}

// keepForLater prepares a recorded stream for the time after a hold, and returns the
// error with which its run ends because of err.
func (r *liveRun) keepForLater(ctx context.Context, err error) error {
	if !holdsBack(err) {
		return err
	}
	// The site may have deleted the video by then.
	if readyErr := errors.Join(r.readySideFiles(ctx), r.readyDetails(ctx)); readyErr != nil {
		r.warn(fmt.Errorf("prepare the files that belong to the recording: %w", readyErr))
	}
	if errors.Is(err, domain.ErrArchiveSpam) && r.Holds != nil && r.sendable(ctx) == nil {
		// The owner has let the uploads go on without this item. A job that ends with a
		// spam verdict would hold them again.
		return fmt.Errorf("%w: %v", domain.ErrArchiveRefused, err)
	}
	return err
}

// progressed notes that footage was kept which may not be uploaded now. Otherwise a long
// hold would use up the attempts of the job, and the rest of the stream would be lost.
func (r *liveRun) progressed(ctx context.Context) {
	r.result.MadeProgress = true
	if err := r.Segments.LiveJobProgressed(ctx, r.Job.ID); err != nil {
		r.warn(err)
	}
}

// noRoomDuringHold ends a run before the site is asked when uploads are held and the disk
// has no room at all. Such a job is started every minute.
func (r *liveRun) noRoomDuringHold(ctx context.Context) error {
	full := r.Disk.full()
	if full == nil || r.options.DryRun || r.recording != nil || !holdsBack(r.sendable(ctx)) {
		return nil
	}
	return fmt.Errorf("%w: %w", errHeldNoRoom, full)
}
