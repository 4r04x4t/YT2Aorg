package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// DefaultUnknownSize is assumed for a video whose size yt-dlp cannot tell in
// advance, so caps and free-space checks stay conservative.
const DefaultUnknownSize int64 = 2_000_000_000

// claims tracks disk space and data budget promised to videos in progress,
// so parallel workers never overbook the disk, the storage cap or the data
// cap. A video that would fit once other downloads finish waits for them.
type claims struct {
	mu        sync.Mutex
	disk      map[string]uint64 // bytes claimed per directory
	total     uint64            // bytes claimed in all directories (storage cap)
	data      int64             // data-cap bytes claimed
	changed   chan struct{}     // closed and replaced on every release
	budgetErr error             // an unrecorded transfer makes later estimates unsafe
}

// claim is what one video holds while it is transferred.
type claim struct {
	dir  string
	disk uint64
	data int64
	// maxFilesize limits a download whose size was unknown (0 = no limit).
	maxFilesize int64
}

// need describes the room one video requires.
type need struct {
	// disk is the working space: merging keeps the separate streams and the
	// merged file on disk at the same time, so it is twice the media size.
	disk uint64
	// data is the traffic: downloaded once and uploaded once.
	data int64
	// known reports whether yt-dlp told the size.
	known bool
	// maxFilesize limits the download when the size is not known.
	maxFilesize int64
}

// errWait means the claim fits only after other claims are released.
var errWait = errors.New("wait for other downloads")

type dataCapRetryError struct {
	retryAt time.Time
	message string
}

func (e *dataCapRetryError) Error() string { return e.message }
func (e *dataCapRetryError) Unwrap() error { return domain.ErrDataCap }

// needFor computes the room info needs in the given stream mode.
func (a *Archiver) needFor(info domain.Info, mode domain.StreamMode) (need, error) {
	size, err := info.EstimatedSize()
	if err != nil {
		return need{}, err
	}
	known := true
	var maxFile int64
	if size <= 0 {
		known = false
		size = a.UnknownSize
		if size <= 0 {
			size = DefaultUnknownSize
		}
		if a.MaxWorkBytes > 0 && uint64(size) > a.MaxWorkBytes {
			size = int64(min(a.MaxWorkBytes, 1<<62)) // #nosec G115 -- capped below MaxInt64
		}
		maxFile = size
	}
	if size > math.MaxInt64/2 {
		return need{}, fmt.Errorf("estimated transfer for %d bytes exceeds supported range", size)
	}
	work := uint64(size) // #nosec G115 -- size is positive
	if mode == domain.StreamsMux && info.Streams() > 1 {
		work *= 2
	}
	if !known && mode == domain.StreamsMux && a.MaxWorkBytes > 0 {
		work = uint64(size) // #nosec G115 -- the cap bounds the merged output
		maxFile = size / 2
	}
	return need{disk: work, data: 2 * size, known: known, maxFilesize: maxFile}, nil
}

// claim reserves room for info's download, waiting while other downloads
// hold it. Release it with a.release.
func (a *Archiver) claim(ctx context.Context, info domain.Info, mode domain.StreamMode) (claim, error) {
	n, err := a.needFor(info, mode)
	if err != nil {
		return claim{}, err
	}
	for {
		cl, wait, err := a.tryClaim(ctx, n)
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
func (a *Archiver) tryClaim(ctx context.Context, n need) (claim, <-chan struct{}, error) {
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.disk == nil {
		c.disk = map[string]uint64{}
		c.changed = make(chan struct{})
	}
	err := a.checkStorageCap(n.disk, c.total)
	if err == nil {
		err = a.checkBudget(ctx, n.data, c.data)
	}
	if err == nil && (n.disk > math.MaxUint64-c.total || n.data > math.MaxInt64-c.data) {
		return claim{}, c.changed, errWait
	}
	var dir string
	if err == nil {
		dir, err = a.chooseDir(n, c.disk)
	}
	if errors.Is(err, errWait) {
		return claim{}, c.changed, err
	}
	if err != nil {
		return claim{}, nil, err
	}
	if n.disk > math.MaxUint64-c.disk[dir] {
		return claim{}, c.changed, errWait
	}
	c.disk[dir] += n.disk
	c.total += n.disk
	c.data += n.data
	return claim{dir: dir, disk: n.disk, data: n.data, maxFilesize: n.maxFilesize}, nil, nil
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
	if a.MaxWorkBytes == 0 || size <= a.MaxWorkBytes && inUse <= a.MaxWorkBytes-size {
		return nil
	}
	if size <= a.MaxWorkBytes && inUse > 0 {
		return errWait
	}
	return fmt.Errorf("%w: video needs %d bytes of working space, storage cap is %d", domain.ErrNeedsSpace, size, a.MaxWorkBytes)
}

// chooseDir returns RAMDir when the video's known size fits there, otherwise
// WorkDir when it fits, errWait while other downloads use the room it needs,
// otherwise ErrNeedsSpace. Free space already shrinks while other downloads
// write, so any claim in progress means "wait", never "fail".
func (a *Archiver) chooseDir(n need, claimed map[string]uint64) (string, error) {
	if a.ReserveBytes > math.MaxUint64-n.disk {
		return "", fmt.Errorf("%w: working space and reserve exceed supported range", domain.ErrNeedsSpace)
	}
	want := a.ReserveBytes + n.disk
	if a.RAMDir != "" && n.known {
		if free, err := a.Disk.Free(a.RAMDir); err == nil && fitsDiskClaim(free, want, claimed[a.RAMDir]) {
			return a.RAMDir, nil
		}
	}
	free, err := a.Disk.Free(a.WorkDir)
	if err != nil {
		return "", fmt.Errorf("check free space: %w", err)
	}
	switch {
	case fitsDiskClaim(free, want, claimed[a.WorkDir]):
		return a.WorkDir, nil
	case claimed[a.WorkDir] > 0:
		return "", errWait
	}
	return "", fmt.Errorf("%w: need %d bytes, %d free", domain.ErrNeedsSpace, want, free)
}

func fitsDiskClaim(free, want, claimed uint64) bool {
	return free >= want && free-want >= claimed
}

// checkBudget fails when the data cap cannot cover need bytes; it returns
// errWait when other downloads' pending claims are what is in the way.
func (a *Archiver) checkBudget(ctx context.Context, need, pending int64) error {
	if a.Budget == nil {
		return nil
	}
	if a.claims.budgetErr != nil {
		return a.claims.budgetErr
	}
	// Capture the boundary before reading usage so a rollover cannot defer
	// an exhausted old period until the end of the new one.
	var retryAt time.Time
	budget, canRetry := a.Budget.(interface{ ResetAt() time.Time })
	if canRetry {
		retryAt = budget.ResetAt()
	}
	remaining, limited, err := a.Budget.Remaining(ctx)
	if err != nil {
		return fmt.Errorf("check data cap: %w", err)
	}
	switch {
	case !limited || remaining-pending >= need:
		return nil
	case pending > 0:
		return errWait
	}
	message := fmt.Sprintf("%s: need %d bytes, %d left", domain.ErrDataCap, need, remaining)
	if canRetry {
		return &dataCapRetryError{retryAt: retryAt, message: message}
	}
	return fmt.Errorf("%w: need %d bytes, %d left", domain.ErrDataCap, need, remaining)
}
