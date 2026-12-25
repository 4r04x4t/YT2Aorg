package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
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
	// booked is the part of size that is not written yet, for which the disk must have
	// room.
	booked uint64
	held   func() bool
}

// claim reserves room for two segments: one that is being uploaded and one
// that is being recorded. While uploads are held, nobody gives room back: then the
// recordings that wait on the disk count as well, and a stream that finds no room is
// told so instead of waiting for it. held tells whether that is so now; nil means never.
func (d *LiveDisk) claim(
	ctx context.Context,
	dir string,
	info domain.Info,
	segment time.Duration,
	held func() bool,
) (*liveClaim, error) {
	if d == nil {
		return nil, nil
	}
	c := &liveClaim{disk: d, dir: dir, low: math.MaxUint64, held: held}
	size := d.estimate(info, segment)
	for {
		holding := c.holding()
		wait, err := d.archiver.tryLiveClaim(size, dir, holding)
		switch {
		case err == nil:
			c.size, c.booked = size, size
			return c, nil
		case !holding && errors.Is(err, domain.ErrNeedsSpace) && len(leftoverSegments(dir)) > 0:
			// Uploading what an earlier run left behind frees the room.
			return c, nil
		case !errors.Is(err, errWait):
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait:
		case <-time.After(d.interval): // a hold may have begun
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
			domain.ErrDiskFull, free, a.ReserveBytes)
	}
	if a.MaxWorkBytes == 0 || used <= c.size {
		return nil
	}
	if !a.growLiveClaim(used-c.size, c.parked()) {
		return fmt.Errorf("%w: live recording stopped with %d bytes waiting for upload, storage cap is %d",
			domain.ErrNeedsSpace, used, a.MaxWorkBytes)
	}
	c.size = used
	return nil
}

// parked is what other recordings take that only wait for the end of a hold.
func (c *liveClaim) parked() uint64 {
	if !c.holding() {
		return 0
	}
	return c.disk.archiver.parkedFootage(c.dir)
}

func (c *liveClaim) holding() bool { return c.held != nil && c.held() }

func (c *liveClaim) release() {
	if c == nil || c.size == 0 {
		return
	}
	a := c.disk.archiver
	a.claims.mu.Lock()
	defer a.claims.mu.Unlock()
	a.claims.disk[a.WorkDir] -= c.booked
	if a.MaxWorkBytes > 0 {
		a.claims.total -= c.size
	}
	delete(a.claims.recordings, c.dir)
	a.claims.wake()
}

// tryLiveClaim claims size bytes in WorkDir next to the ordinary downloads. It
// returns errWait with a channel that closes on the next release when the
// room is taken by others. During a hold that is domain.ErrNeedsSpace.
func (a *Archiver) tryLiveClaim(size uint64, dir string, held bool) (<-chan struct{}, error) {
	var parked uint64
	if held {
		parked = a.parkedFootage("")
	}
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	c.init()
	err := a.checkStorageCap(size, c.total+parked)
	if err == nil {
		_, err = a.chooseDir(need{disk: size}, c.disk)
	}
	if err == nil && (size > math.MaxUint64-c.total || size > math.MaxUint64-c.disk[a.WorkDir]) {
		err = errWait
	}
	if held && errors.Is(err, errWait) {
		err = fmt.Errorf("%w: recordings that wait for their upload take the room", domain.ErrNeedsSpace)
	}
	if err != nil {
		return c.changed, err
	}
	a.claims.disk[a.WorkDir] += size
	a.addLiveTotal(size)
	c.recordings[dir] = true
	return nil, nil
}

// growLiveClaim adds size bytes that are already written to a claim, unless
// that breaks the storage cap. The disk has less free space already.
func (a *Archiver) growLiveClaim(size, parked uint64) bool {
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	if a.checkStorageCap(size, c.total+parked) != nil {
		return false
	}
	a.addLiveTotal(size)
	return true
}

// addLiveTotal books size bytes; claims.mu must be held. They count for the
// total only when there is a storage cap, which is all the total is needed
// for. A download of unknown size waits until the total is zero, and a stream
// may run for days.
func (a *Archiver) addLiveTotal(size uint64) {
	if a.MaxWorkBytes > 0 {
		a.claims.total += size
	}
}

// parkedFootage is the size of the recordings on the disk that nobody has claimed, because
// their streams are over or stopped. The recording in except does not count.
func (a *Archiver) parkedFootage(except string) uint64 {
	if a.MaxWorkBytes == 0 {
		return 0
	}
	entries, err := os.ReadDir(a.WorkDir)
	if err != nil {
		return 0 // nothing is recorded yet, or the recording finds out
	}
	var total uint64
	for _, entry := range entries {
		dir := filepath.Join(a.WorkDir, entry.Name())
		if dir == except || a.claims.records(dir) || !fileExists(filepath.Join(dir, liveStateFile)) {
			continue
		}
		if size, err := dirSize(dir); err == nil {
			total += uint64(size) // #nosec G115 -- not negative
		}
	}
	return total
}

// records reports a directory in which a recording has claimed its room.
func (c *claims) records(dir string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.recordings[dir]
}

// full returns why there is no room at all for more footage, or nil. It needs to know
// nothing about the stream.
func (d *LiveDisk) full() error {
	if d == nil {
		return nil
	}
	a := d.archiver
	if free, err := a.Disk.Free(a.WorkDir); err == nil && free <= a.ReserveBytes {
		return a.diskFull(free)
	}
	if parked := a.parkedFootage(""); a.MaxWorkBytes > 0 && parked >= a.MaxWorkBytes {
		return fmt.Errorf("%w: %d bytes wait for their upload, storage cap is %d", domain.ErrNeedsSpace, parked, a.MaxWorkBytes)
	}
	return nil
}
