package app

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// claims tracks disk space and data budget promised to videos in progress,
// so parallel workers never overbook the disk, the storage cap or the data
// cap. A video that would fit once other downloads finish waits for them.
type claims struct {
	mu      sync.Mutex
	disk    map[string]uint64 // bytes claimed per directory
	total   uint64            // bytes claimed in all directories (storage cap)
	data    int64             // data-cap bytes claimed
	changed chan struct{}     // closed and replaced on every release
}

// claim is what one video holds while it is transferred.
type claim struct {
	dir  string
	disk uint64
	data int64
}

// errWait means the claim fits only after other claims are released.
var errWait = errors.New("wait for other downloads")

// claim chooses the directory for info's download and reserves its estimated
// size there and against the caps, waiting while other downloads hold the
// needed room. Release it with a.release.
func (a *Archiver) claim(ctx context.Context, info domain.Info) (claim, error) {
	size := max(info.EstimatedSize(), 0)
	for {
		cl, wait, err := a.tryClaim(ctx, size)
		if !errors.Is(err, errWait) {
			return cl, err
		}
		select {
		case <-ctx.Done():
			return claim{}, ctx.Err()
		case <-wait:
		}
	}
}

// tryClaim makes one attempt. It returns errWait with a channel that closes on
// the next release when the video fits only after other claims are released.
func (a *Archiver) tryClaim(ctx context.Context, estimate int64) (claim, <-chan struct{}, error) {
	size := uint64(estimate) // #nosec G115 -- estimate is never negative
	data := 2 * estimate     // downloaded once, uploaded once
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.disk == nil {
		c.disk = map[string]uint64{}
		c.changed = make(chan struct{})
	}
	err := a.checkStorageCap(size, c.total)
	if err == nil {
		err = a.checkBudget(ctx, data, c.data)
	}
	var dir string
	if err == nil {
		dir, err = a.chooseDir(size, c.disk)
	}
	if errors.Is(err, errWait) {
		return claim{}, c.changed, err
	}
	if err != nil {
		return claim{}, nil, err
	}
	c.disk[dir] += size
	c.total += size
	c.data += data
	return claim{dir: dir, disk: size, data: data}, nil, nil
}

// release returns a claim's reservations and wakes waiting workers.
func (a *Archiver) release(cl claim) {
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	c.disk[cl.dir] -= cl.disk
	c.total -= cl.disk
	c.data -= cl.data
	close(c.changed)
	c.changed = make(chan struct{})
}

// checkStorageCap enforces MaxWorkBytes over all videos in progress.
func (a *Archiver) checkStorageCap(size, inUse uint64) error {
	if a.MaxWorkBytes == 0 || inUse+size <= a.MaxWorkBytes {
		return nil
	}
	if size <= a.MaxWorkBytes {
		return errWait
	}
	return fmt.Errorf("%w: video needs %d bytes, storage cap is %d", domain.ErrNeedsSpace, size, a.MaxWorkBytes)
}

// chooseDir returns RAMDir when the video's known size fits there, otherwise
// WorkDir when it fits, errWait when it fits after other downloads finish,
// otherwise ErrNeedsSpace.
func (a *Archiver) chooseDir(size uint64, claimed map[string]uint64) (string, error) {
	need := a.ReserveBytes + size
	if a.RAMDir != "" && size > 0 {
		if free, err := a.Disk.Free(a.RAMDir); err == nil && free >= need+claimed[a.RAMDir] {
			return a.RAMDir, nil
		}
	}
	free, err := a.Disk.Free(a.WorkDir)
	if err != nil {
		return "", fmt.Errorf("check free space: %w", err)
	}
	switch {
	case free >= need+claimed[a.WorkDir]:
		return a.WorkDir, nil
	case free >= need:
		return "", errWait
	}
	return "", fmt.Errorf("%w: need %d bytes, %d free", domain.ErrNeedsSpace, need, free)
}

// checkBudget fails when the data cap cannot cover need bytes; it returns
// errWait when other downloads' pending claims are what is in the way.
func (a *Archiver) checkBudget(ctx context.Context, need, pending int64) error {
	if a.Budget == nil {
		return nil
	}
	remaining, limited, err := a.Budget.Remaining(ctx)
	if err != nil {
		return fmt.Errorf("check data cap: %w", err)
	}
	switch {
	case !limited || remaining-pending >= need:
		return nil
	case remaining >= need:
		return errWait
	}
	return fmt.Errorf("%w: need %d bytes, %d left", domain.ErrDataCap, need, remaining)
}
