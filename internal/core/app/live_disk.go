package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	defaultLiveDiskInterval = 10 * time.Second
	// liveDiskSlack is growth that does not count as footage, such as state
	// files.
	liveDiskSlack = 1 << 20
)

// LiveDisk applies the free-space reserve and the storage cap of an Archiver
// to live recordings. A recording claims its room next to the ordinary
// downloads and waits for it like they do. While it runs, its real size is
// checked, because nobody knows the size of a stream in advance. A nil
// LiveDisk sets no limits.
type LiveDisk struct {
	archiver *Archiver
	interval time.Duration
}

// LiveDisk returns the disk limits for live recordings in a's work directory.
func (a *Archiver) LiveDisk() *LiveDisk {
	return &LiveDisk{archiver: a, interval: defaultLiveDiskInterval}
}

// liveClaim is the room held for one recording. nil holds nothing.
type liveClaim struct {
	disk *LiveDisk
	dir  string
	size uint64
	// low is the smallest size seen. Well above it the recorder is adding
	// footage; otherwise files of an earlier run are only being uploaded and
	// deleted, which must go on when the disk is full.
	low uint64
}

// claim reserves room for two segments: one that is being uploaded and one
// that is being recorded.
func (d *LiveDisk) claim(
	ctx context.Context,
	dir string,
	info domain.Info,
	segment time.Duration,
) (*liveClaim, error) {
	if d == nil {
		return nil, nil
	}
	c := &liveClaim{disk: d, dir: dir, low: math.MaxUint64}
	size := d.estimate(info, segment)
	for {
		wait, err := d.archiver.tryLiveClaim(size)
		switch {
		case err == nil:
			c.size = size
			return c, nil
		case errors.Is(err, domain.ErrNeedsSpace) && len(leftoverSegments(dir)) > 0:
			// Uploading what an earlier run left behind frees the room.
			return c, nil
		case !errors.Is(err, errWait):
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait:
		}
	}
}

// estimate returns the size of two segments at the stream's bitrate.
func (d *LiveDisk) estimate(info domain.Info, segment time.Duration) uint64 {
	rates := domain.Info{Tbr: info.Tbr, Duration: segment.Seconds()}
	for _, format := range info.RequestedFormats {
		rates.RequestedFormats = append(rates.RequestedFormats, domain.Format{Tbr: format.Tbr})
	}
	size, err := rates.EstimatedSize()
	if err != nil || size <= 0 {
		size = d.archiver.UnknownSize
	}
	if size <= 0 {
		size = DefaultUnknownSize
	}
	room := 2 * uint64(size) // #nosec G115 -- size is positive
	if limit := d.archiver.MaxWorkBytes; limit > 0 {
		room = min(room, limit)
	}
	return room
}

// watch calls stop with ErrNeedsSpace as soon as the recording breaks a limit.
// The returned channel closes when it no longer looks.
func (c *liveClaim) watch(ctx context.Context, stop context.CancelCauseFunc) <-chan struct{} {
	done := make(chan struct{})
	if c == nil {
		close(done)
		return done
	}
	go func() {
		defer close(done)
		ticker := time.NewTicker(c.disk.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := c.check(); err != nil {
					stop(err)
					return
				}
			}
		}
	}()
	return done
}

// check compares the recording with the limits. A size or free space that
// cannot be read once, for example because a segment is deleted meanwhile, is
// read again at the next check.
func (c *liveClaim) check() error {
	size, err := dirSize(c.dir)
	if err != nil {
		return nil
	}
	used := uint64(size) // #nosec G115 -- dirSize is never negative
	c.low = min(c.low, used)
	if used-c.low <= liveDiskSlack {
		return nil
	}
	a := c.disk.archiver
	if free, err := a.Disk.Free(a.WorkDir); err == nil && free < a.ReserveBytes {
		return fmt.Errorf("%w: live recording stopped with %d bytes free, %d must stay free",
			domain.ErrNeedsSpace, free, a.ReserveBytes)
	}
	if a.MaxWorkBytes == 0 || used <= c.size {
		return nil
	}
	if !a.growLiveClaim(used - c.size) {
		return fmt.Errorf("%w: live recording stopped with %d bytes waiting for upload, storage cap is %d",
			domain.ErrNeedsSpace, used, a.MaxWorkBytes)
	}
	c.size = used
	return nil
}

func (c *liveClaim) release() {
	if c == nil || c.size == 0 {
		return
	}
	a := c.disk.archiver
	a.claims.mu.Lock()
	defer a.claims.mu.Unlock()
	a.claims.disk[a.WorkDir] -= c.size
	if a.MaxWorkBytes > 0 {
		a.claims.total -= c.size
	}
	close(a.claims.changed)
	a.claims.changed = make(chan struct{})
}

// tryLiveClaim claims size bytes in WorkDir next to the ordinary downloads. It
// returns errWait with a channel that closes on the next release when the
// room is taken by others.
func (a *Archiver) tryLiveClaim(size uint64) (<-chan struct{}, error) {
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.disk == nil {
		c.disk = map[string]uint64{}
		c.changed = make(chan struct{})
	}
	if err := a.checkStorageCap(size, c.total); err != nil {
		return c.changed, err
	}
	if _, err := a.chooseDir(need{disk: size}, c.disk); err != nil {
		return c.changed, err
	}
	if size > math.MaxUint64-c.total || size > math.MaxUint64-c.disk[a.WorkDir] {
		return c.changed, errWait
	}
	a.addLiveClaim(size)
	return nil, nil
}

// growLiveClaim adds size bytes that are already written to a claim, unless
// that breaks the storage cap.
func (a *Archiver) growLiveClaim(size uint64) bool {
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	if a.checkStorageCap(size, c.total) != nil {
		return false
	}
	a.addLiveClaim(size)
	return true
}

// addLiveClaim books size bytes; claims.mu must be held. They count for the
// total only when there is a storage cap, which is all the total is needed
// for. A download of unknown size waits until the total is zero, and a stream
// may run for days.
func (a *Archiver) addLiveClaim(size uint64) {
	a.claims.disk[a.WorkDir] += size
	if a.MaxWorkBytes > 0 {
		a.claims.total += size
	}
}
