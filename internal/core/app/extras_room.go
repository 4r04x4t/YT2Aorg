package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// errTooLarge reports an extra that outgrew the most YT2Aorg keeps of it,
// although there was room for more.
var errTooLarge = errors.New("too large")

// roomWanted describes the room one extra needs. The sizes are for what is
// fetched and everything made of it.
type roomWanted struct {
	// first is claimed before the extra is fetched and grows with it up to most.
	// With less than least, it is not fetched at all.
	first, most, least int64
	// copies says how much of that the fetched file itself may take: one part.
	copies int64
	// other is room for something else.
	other int64
}

// sideRoom is the room that a video holds for one extra next to the files it
// already has. It comes out of what neither this video nor another one needs,
// and nobody ever waits for it.
type sideRoom struct {
	a     *Archiver
	claim *claim
	// video is the directory of the video, and used what it held before the extra.
	video string
	used  int64
	// charged is how much of the extra the data cap already counts.
	charged int64
	// bytes is what the extra may add to the disk and to the transfer.
	bytes int64
	// short says why the room is smaller than asked for, nil when it is not.
	short error
}

// extraRoom claims want bytes of disk space and transfer for an extra, or what
// there is of it. With less than least, the error says what is short.
func (a *Archiver) extraRoom(ctx context.Context, cl *claim, video string, want, least int64) (*sideRoom, error) {
	used, err := dirSize(video)
	if err != nil {
		return nil, fmt.Errorf("measure work directory: %w", err)
	}
	room := &sideRoom{a: a, claim: cl, video: video, used: used}
	if err := room.resize(ctx, want); err != nil {
		return nil, err
	}
	if room.bytes < min(want, least) {
		short := room.short
		return nil, errors.Join(short, room.resize(ctx, 0))
	}
	return room, nil
}

// resize makes the room want bytes, or as large as it can be. It does not take
// away what the extra already has, except when want is less.
func (s *sideRoom) resize(ctx context.Context, want int64) error {
	c := &s.a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	c.init()
	possible, short, err := s.possible(ctx)
	if err != nil {
		return err
	}
	s.bytes, s.short = max(min(want, possible), min(want, s.bytes)), nil
	if s.bytes < want {
		s.short = short
	}
	disk := uint64(s.used + s.bytes)     // #nosec G115 -- sizes are not negative
	data := s.used + s.bytes - s.charged // the upload of the video is still to come
	freed := disk < s.claim.disk || data < s.claim.data
	c.disk[s.claim.dir] += disk - s.claim.disk // unsigned, so that a decrease wraps around to the right sum
	c.total += disk - s.claim.disk
	c.data += data - s.claim.data
	s.claim.disk, s.claim.data = disk, data
	if freed {
		c.wake()
	}
	return nil
}

// possible returns how many bytes the extra could have at most, and what keeps
// it from more. The lock of the claims must be held.
func (s *sideRoom) possible(ctx context.Context) (room int64, short error, err error) {
	a, c := s.a, &s.a.claims
	free, err := a.Disk.Free(s.claim.dir)
	if err != nil {
		return 0, nil, fmt.Errorf("check free space: %w", err)
	}
	now, err := dirSize(s.video)
	if err != nil {
		return 0, nil, fmt.Errorf("measure work directory: %w", err)
	}
	written := uint64(max(now-s.used, 0)) // #nosec G115 -- not negative
	// The other videos may still write everything they claimed.
	disk := less(less(free+written, a.ReserveBytes), c.disk[s.claim.dir]-s.claim.disk)
	short = fmt.Errorf("%w: %d bytes free, of which %d stay in reserve", domain.ErrNeedsSpace, free, a.ReserveBytes)
	others := c.total - s.claim.disk + uint64(s.used) // #nosec G115 -- a size is not negative
	if a.MaxWorkBytes > 0 && less(a.MaxWorkBytes, others) < disk {
		disk = less(a.MaxWorkBytes, others)
		short = fmt.Errorf("%w: storage cap is %d", domain.ErrNeedsSpace, a.MaxWorkBytes)
	}
	left, err := a.dataLeft(ctx)
	if err != nil {
		return 0, nil, err
	}
	room = clampSize(disk)
	if data := left.bytes + s.charged - (c.data - s.claim.data) - s.used; left.limited && data < room {
		room, short = max(data, 0), fmt.Errorf("%w: %d bytes left", domain.ErrDataCap, left.bytes)
	}
	return room, short, nil
}

// follow lets the room grow with the size of what is being fetched. Its error
// ends the fetching.
func (s *sideRoom) follow(ctx context.Context, size int64, want roomWanted) error {
	part := func() int64 { return (s.bytes - want.other) / want.copies }
	if size > part()/2 && s.bytes < want.most+want.other {
		// Room for twice as much, so that this is not needed all the time. Files
		// that come and go can make it fail, so the next look tries again.
		_ = s.resize(ctx, min(want.most, 2*want.copies*size)+want.other)
	}
	if size > part() {
		return fmt.Errorf("%w: stopped after %d bytes", s.reason(), size)
	}
	return nil
}

// fits makes sure that the room holds size bytes. The room is what the data cap
// and the disk can spare, so more could keep the video itself from being
// uploaded.
func (s *sideRoom) fits(ctx context.Context, size int64) error {
	if size > s.bytes {
		if err := s.resize(ctx, size); err != nil {
			return err
		}
	}
	if size > s.bytes {
		return fmt.Errorf("%w: %d bytes for files next to the video, %d left", s.reason(), size, s.bytes)
	}
	return nil
}

// reason says why there is not more room.
func (s *sideRoom) reason() error {
	if s.short == nil {
		return errTooLarge
	}
	return s.short
}

// chargeExtra counts n downloaded bytes of an extra towards the data cap. When
// that cannot be written down, the bytes are added to the next charge: trouble
// with an extra must not stop a finished video, whose own upload is charged
// before it starts.
func (a *Archiver) chargeExtra(ctx context.Context, n int64) {
	if a.Budget == nil || n <= 0 {
		return
	}
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	c.owed += n
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), budgetRecordTimeout)
	defer cancel()
	if a.Budget.Record(recordCtx, c.owed) == nil {
		c.owed = 0
	}
}

// withinSize runs fetch and stops it as soon as allow has an objection to the
// size of dir.
func withinSize(
	ctx context.Context, dir string, allow func(ctx context.Context, size int64) error, fetch func(context.Context) (string, error),
) (string, error) {
	watched, stop := context.WithCancelCause(ctx)
	ended, watcher := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watcher)
		ticker := time.NewTicker(watchInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ended:
				return
			case <-ticker.C:
			}
			// Files come and go meanwhile, so a failed measurement is repeated.
			size, err := dirSize(dir)
			if err != nil {
				continue
			}
			if err := allow(ctx, size); err != nil {
				stop(err)
				return
			}
		}
	}()
	path, err := fetch(watched)
	close(ended)
	<-watcher
	stop(nil)
	return path, err
}
