package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// DefaultUnknownSize is the first share of the room for a video whose size
// yt-dlp cannot tell in advance, while several videos run at once.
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
	owed      int64             // transferred bytes that the next charge has to record, see chargeExtra
	exclusive int               // videos that wait for, or take, all the room
	// recordings are the directories of the streams that are being recorded.
	recordings map[string]bool
}

// claim is what one video holds while it is transferred.
type claim struct {
	dir  string
	disk uint64
	data int64
	// maxFilesize limits a download whose size was unknown (0 = no limit).
	maxFilesize int64
	// short says, for an unknown size, what kept the room from being larger;
	// whole that it is all the room there is.
	short error
	whole bool
}

// need describes the room one video requires.
type need struct {
	// disk is the working space: merging keeps the separate streams and the
	// merged file on disk at the same time, and so does rewriting (see
	// rewritten), so it is twice the media size then.
	disk uint64
	// data is the traffic: downloaded once and uploaded once.
	data int64
	// known reports whether yt-dlp told the size.
	known bool
	// maxFilesize limits the download when the size is not known.
	maxFilesize int64
	// media is the size of the finished video, and copies how often it is on
	// disk at the same time.
	media  int64
	copies uint64
	// lasting means that the download has to survive a restart of the computer.
	lasting bool
}

// errWait means the claim fits only after other claims are released.
var errWait = errors.New("wait for other downloads")

type dataCapRetryError struct {
	retryAt time.Time
	message string
}

func (e *dataCapRetryError) Error() string { return e.message }
func (e *dataCapRetryError) Unwrap() error { return domain.ErrDataCap }

// needFor computes the room info needs in the given stream mode. For an
// unknown size it is the first share of the room, see claimUnknown.
func (a *Archiver) needFor(info domain.Info, mode domain.StreamMode) (need, error) {
	size, err := info.EstimatedSize()
	if err != nil {
		return need{}, err
	}
	n := need{known: size > 0, copies: 1, lasting: expires(info)}
	if mode == domain.StreamsMux && info.Streams() > 1 || rewritten(info) {
		n.copies = 2
	}
	if !n.known {
		size = a.UnknownSize
		if size <= 0 {
			size = DefaultUnknownSize
		}
		if a.MaxWorkBytes > 0 {
			size = min(size, clampSize(a.MaxWorkBytes/n.copies))
		}
	}
	return n.sized(size)
}

// rewritten reports whether yt-dlp may write the finished video a second
// time. It does so to repair streams that arrive in fragments (HLS and
// similar), but not files that come over plain HTTP.
func rewritten(info domain.Info) bool {
	var raw struct {
		Protocol string `json:"protocol"`
	}
	if len(info.Raw) == 0 || json.Unmarshal(info.Raw, &raw) != nil {
		return false
	}
	// Two formats that are merged have both protocols: "https+m3u8_native".
	return raw.Protocol != "" && slices.ContainsFunc(strings.Split(raw.Protocol, "+"),
		func(protocol string) bool { return protocol != "http" && protocol != "https" })
}

// sized returns n for a video of media bytes.
func (n need) sized(media int64) (need, error) {
	if media > math.MaxInt64/2 {
		return need{}, fmt.Errorf("estimated transfer for %d bytes exceeds supported range", media)
	}
	n.media = media
	n.disk = uint64(media) * n.copies // #nosec G115 -- media is not negative
	n.data = 2 * media
	if !n.known {
		n.maxFilesize = media
	}
	return n, nil
}

// clampSize converts a byte count to the largest size that sized accepts.
func clampSize(n uint64) int64 {
	return int64(min(n, math.MaxInt64/2)) // #nosec G115 -- capped below MaxInt64
}

// claim reserves room for info's download, waiting while other downloads
// hold it. Release it with a.release.
func (a *Archiver) claim(ctx context.Context, info domain.Info, mode domain.StreamMode) (claim, error) {
	n, err := a.needFor(info, mode)
	if err != nil {
		return claim{}, err
	}
	switch {
	case n.known:
		return waitClaim(ctx, func() (claim, <-chan struct{}, error) { return a.tryClaim(ctx, n) })
	case a.Workers <= 1:
		return a.claimWhole(ctx, info, mode)
	}
	return waitClaim(ctx, func() (claim, <-chan struct{}, error) { return a.tryClaimUnknown(ctx, n, false) })
}

// claimWhole reserves all the room there is for a video of unknown size. It
// waits until no other video holds any, and new ones wait for it meanwhile.
func (a *Archiver) claimWhole(ctx context.Context, info domain.Info, mode domain.StreamMode) (claim, error) {
	n, err := a.needFor(info, mode)
	if err != nil {
		return claim{}, err
	}
	a.addExclusive(1)
	defer a.addExclusive(-1)
	return waitClaim(ctx, func() (claim, <-chan struct{}, error) { return a.tryClaimUnknown(ctx, n, true) })
}

// addExclusive changes the number of videos that want all the room and lets
// the waiting ones look again.
func (a *Archiver) addExclusive(n int) {
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	c.init()
	c.exclusive += n
	c.wake()
}

// waitClaim repeats try until it does not have to wait for other videos.
func waitClaim(ctx context.Context, try func() (claim, <-chan struct{}, error)) (claim, error) {
	for {
		cl, wait, err := try()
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

// init prepares the zero value; c.mu must be held, as for wake and add.
func (c *claims) init() {
	if c.disk == nil {
		c.disk = map[string]uint64{}
		c.changed = make(chan struct{})
		c.recordings = map[string]bool{}
	}
}

// wake lets waiting videos try again.
func (c *claims) wake() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// add books n in dir.
func (c *claims) add(dir string, n need) claim {
	c.disk[dir] += n.disk
	c.total += n.disk
	c.data += n.data
	return claim{dir: dir, disk: n.disk, data: n.data, maxFilesize: n.maxFilesize}
}

// tryClaim makes one attempt. It returns errWait with a channel that closes on
// the next release when the video fits only after other claims are released.
func (a *Archiver) tryClaim(ctx context.Context, n need) (claim, <-chan struct{}, error) {
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	c.init()
	if c.exclusive > 0 {
		return claim{}, c.changed, errWait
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
	return c.add(dir, n), nil, nil
}

// tryClaimUnknown makes one attempt for a video of unknown size: n is its
// first share of the room, whole asks for all of it instead. The claim is
// smaller than the share when there is less room and nobody else holds any.
func (a *Archiver) tryClaimUnknown(ctx context.Context, n need, whole bool) (claim, <-chan struct{}, error) {
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	c.init()
	if whole && c.total > 0 || !whole && c.exclusive > 0 {
		return claim{}, c.changed, errWait
	}
	room, err := a.roomFor(ctx, n.copies)
	if err != nil {
		return claim{}, nil, err
	}
	switch {
	case room.media < n.media && c.total > 0:
		return claim{}, c.changed, errWait
	case room.media <= 0:
		return claim{}, nil, room.short
	case whole || room.media < n.media:
		whole = true
		if n, err = n.sized(room.media); err != nil {
			return claim{}, nil, err
		}
	}
	cl := c.add(a.WorkDir, n)
	cl.short, cl.whole = room.short, whole
	return cl, nil, nil
}

// roomLeft is how large a video can be right now and what keeps it from being
// larger.
type roomLeft struct {
	media int64
	short error
}

// roomFor computes the room in WorkDir from the free space, the reserve, the
// storage cap and the data cap, less what other videos hold.
func (a *Archiver) roomFor(ctx context.Context, copies uint64) (roomLeft, error) {
	c := &a.claims
	free, err := a.Disk.Free(a.WorkDir)
	if err != nil {
		return roomLeft{}, fmt.Errorf("check free space: %w", err)
	}
	space := less(less(free, a.ReserveBytes), c.disk[a.WorkDir])
	short := fmt.Errorf("%w: %d bytes free, of which %d stay in reserve", domain.ErrNeedsSpace, free, a.ReserveBytes)
	if free <= a.ReserveBytes {
		short = a.diskFull(free)
	}
	if a.MaxWorkBytes > 0 && less(a.MaxWorkBytes, c.total) < space {
		space = less(a.MaxWorkBytes, c.total)
		short = fmt.Errorf("%w: storage cap is %d", domain.ErrNeedsSpace, a.MaxWorkBytes)
	}
	out := roomLeft{media: clampSize(space / copies), short: short}
	left, err := a.dataLeft(ctx)
	if err != nil {
		return roomLeft{}, err
	}
	// Every byte is downloaded and uploaded.
	if left.limited && (left.bytes-c.data)/2 < out.media {
		out.media = (left.bytes - c.data) / 2
		out.short = left.refuse(fmt.Sprintf("%s: the video's size is unknown, %d bytes left", domain.ErrDataCap, left.bytes))
	}
	return out, nil
}

// less returns a-b, or 0 when b is larger.
func less(a, b uint64) uint64 {
	return a - min(a, b)
}

// release returns a claim's reservations and wakes waiting workers.
func (a *Archiver) release(cl claim) {
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	c.disk[cl.dir] -= cl.disk
	c.total -= cl.disk
	c.data -= cl.data
	c.wake()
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
	if a.RAMDir != "" && n.known && !n.lasting {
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
	case free <= a.ReserveBytes:
		return "", a.diskFull(free)
	}
	err = fmt.Errorf("%w: "+spaceNeedFormat, domain.ErrNeedsSpace, want, free)
	if free+keptBytes(a.WorkDir) >= want {
		return "", &roomTakenError{err}
	}
	return "", err
}

// spaceNeedFormat is stored with a job, and SpaceNeed reads the numbers back.
const spaceNeedFormat = "need %d bytes, %d free"

// SpaceNeed returns the numbers in the message of a video that does not fit the free
// disk space.
func SpaceNeed(message string) (need, free uint64, ok bool) {
	_, text, _ := strings.Cut(message, domain.ErrNeedsSpace.Error()+": ")
	_, err := fmt.Sscanf(text, spaceNeedFormat, &need, &free)
	return need, free, err == nil
}

func (a *Archiver) diskFull(free uint64) error {
	return fmt.Errorf("%w: %d bytes free, of which %d stay in reserve", domain.ErrDiskFull, free, a.ReserveBytes)
}

// checkDisk fails when the disk is so full that no video fits, whatever its size.
// It comes before the site of a video is asked. Videos in progress give room back,
// so while there are any, the next one waits for them instead.
func (a *Archiver) checkDisk() error {
	c := &a.claims
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, claimed := range c.disk {
		if claimed > 0 {
			return nil
		}
	}
	var most uint64
	for _, dir := range []string{a.RAMDir, a.WorkDir} {
		if dir == "" {
			continue
		}
		free, err := a.Disk.Free(dir)
		if err != nil || free > a.ReserveBytes {
			return nil
		}
		most = max(most, free)
	}
	return a.diskFull(most)
}

func fitsDiskClaim(free, want, claimed uint64) bool {
	return free >= want && free-want >= claimed
}

// checkBudget fails when the data cap cannot cover need bytes; it returns
// errWait when other downloads' pending claims are what is in the way.
func (a *Archiver) checkBudget(ctx context.Context, need, pending int64) error {
	left, err := a.dataLeft(ctx)
	switch {
	case err != nil:
		return err
	case !left.limited || left.bytes-pending >= need:
		return nil
	case pending > 0:
		return errWait
	}
	return left.refuse(fmt.Sprintf("%s: need %d bytes, %d left", domain.ErrDataCap, need, left.bytes))
}

// budgetLeft is what the data cap allows in the current period.
type budgetLeft struct {
	bytes   int64
	limited bool
	// retryAt is when the next period starts; zero when unknown.
	retryAt time.Time
}

// dataLeft reads the data cap.
func (a *Archiver) dataLeft(ctx context.Context) (budgetLeft, error) {
	var left budgetLeft
	if a.Budget == nil {
		return left, nil
	}
	if a.claims.budgetErr != nil {
		return left, a.claims.budgetErr
	}
	// Capture the boundary before reading usage so a rollover cannot defer
	// an exhausted old period until the end of the new one.
	if budget, ok := a.Budget.(interface{ ResetAt() time.Time }); ok {
		left.retryAt = budget.ResetAt()
	}
	var err error
	if left.bytes, left.limited, err = a.Budget.Remaining(ctx); err != nil {
		return left, fmt.Errorf("check data cap: %w", err)
	}
	left.bytes -= a.claims.owed
	return left, nil
}

// refuse returns the ErrDataCap that defers the video to the next period.
func (b budgetLeft) refuse(message string) error {
	return &dataCapRetryError{retryAt: b.retryAt, message: message}
}
