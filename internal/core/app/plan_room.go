package app

import (
	"context"
	"errors"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// checkRoom fails when a planned video is too large for the disk or the storage
// cap. Videos of unknown size are not judged, and neither is the data cap,
// because a new period may have begun when the plan is carried out.
func (a *Archiver) checkRoom(ctx context.Context, info domain.Info, opts Options) error {
	n, err := a.needFor(info, opts.Fetch.Mode())
	if err != nil || !n.known || a.Disk == nil {
		return nil // the download reports a size that makes no sense
	}
	n.data = 0
	room, _, err := a.tryClaim(ctx, n)
	switch {
	case err == nil:
		a.release(room)
	case errors.Is(err, domain.ErrNeedsSpace):
		return err
	}
	return nil // other videos hold the room now, or the disk does not tell
}
