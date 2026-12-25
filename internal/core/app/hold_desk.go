package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// lowHoldTime and lowHoldRoom are when the owner is warned that the room for
	// recordings runs out: early enough to sleep before doing something about it.
	lowHoldTime = 12 * time.Hour
	lowHoldRoom = 10_000_000_000
	// holdLook is how often the watch looks.
	holdLook = time.Minute
)

// UploadHoldState is what the owner has to know while uploads are held. The zero value
// means that they are open.
type UploadHoldState struct {
	domain.UploadHold
	// Streams, Segments and Bytes are the footage that waits on the disk.
	Streams, Segments int
	Bytes             int64
	// Room is how much more fits, and Lasts how long that is enough at the present rate,
	// or 0 when nobody can tell.
	RoomKnown bool
	Room      int64
	Lasts     time.Duration
	// Low says that the room runs out, and Full that it has.
	Low, Full bool
}

// HoldFacts is the part of the job store that a HoldDesk needs.
type HoldFacts interface {
	ports.UploadHolds
	UnsentFootage(ctx context.Context) ([]domain.UnsentFootage, error)
}

// HoldDesk describes a hold of the uploads for every interface.
type HoldDesk struct {
	Store   HoldFacts
	Disk    ports.DiskSpace
	WorkDir string
	// ReserveBytes and MaxWorkBytes are those of the Archiver.
	ReserveBytes, MaxWorkBytes uint64
}

// State returns the present hold, or the zero value.
func (d *HoldDesk) State(ctx context.Context) (UploadHoldState, error) {
	hold, err := d.Store.UploadHold(ctx)
	if err != nil || hold.Open() {
		return UploadHoldState{}, err
	}
	footage, err := d.Store.UnsentFootage(ctx)
	if err != nil {
		return UploadHoldState{}, err
	}
	state := UploadHoldState{UploadHold: hold, Streams: len(footage)}
	var perSecond float64
	for _, stream := range footage {
		state.Segments += stream.Segments
		state.Bytes += stream.Bytes
		if stream.Recording && stream.Length > 0 {
			perSecond += float64(stream.Bytes) / stream.Length.Seconds()
		}
	}
	free, err := d.free()
	if err != nil {
		return state, nil //nolint:nilerr // the hold itself matters more than the room
	}
	room := less(free, d.ReserveBytes)
	if d.MaxWorkBytes > 0 {
		room = min(room, less(d.MaxWorkBytes, uint64(max(state.Bytes, 0)))) // #nosec G115 -- not negative
	}
	state.Room, state.RoomKnown = clampSize(room), true
	if perSecond > 0 {
		state.Lasts = time.Duration(float64(state.Room)/perSecond) * time.Second
	}
	state.Full = state.Room == 0
	state.Low = state.Room < lowHoldRoom || state.Lasts > 0 && state.Lasts < lowHoldTime
	return state, nil
}

// free returns the free space for the work directory, also before the first job has made it.
func (d *HoldDesk) free() (uint64, error) {
	for dir := d.WorkDir; ; dir = filepath.Dir(dir) {
		free, err := d.Disk.Free(dir)
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(dir) == dir {
			return free, err
		}
	}
}

// HoldNews is a change that the owner is told.
type HoldNews string

// The changes of a hold.
const (
	HoldBegan HoldNews = "began"
	// HoldLow means that the room for recordings runs out, HoldFull that it has, and
	// HoldRoom that there is enough again.
	HoldLow   HoldNews = "low"
	HoldFull  HoldNews = "full"
	HoldRoom  HoldNews = "room"
	HoldEnded HoldNews = "ended"
)

// HoldWatch tells the owner about a hold of the uploads and warns before the disk is full.
type HoldWatch struct {
	Desk *HoldDesk
	// Tell, when set, sends the news to the administrators.
	Tell func(ctx context.Context, news HoldNews, state UploadHoldState) error
	// OnChange, when set, is called after every change.
	OnChange func()
	Logger   *slog.Logger

	looked bool
	last   UploadHoldState
	room   HoldNews // the last news about the room, "" when there is enough
}

// Run looks until ctx ends.
func (w *HoldWatch) Run(ctx context.Context) error {
	ticker := time.NewTicker(holdLook)
	defer ticker.Stop()
	for {
		w.look(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (w *HoldWatch) look(ctx context.Context) {
	state, err := w.Desk.State(ctx)
	if err != nil {
		if ctx.Err() == nil && w.Logger != nil {
			w.Logger.Warn("nobody can tell whether uploads are held", "error", err)
		}
		return
	}
	before, first := w.last, !w.looked
	w.last, w.looked = state, true
	switch {
	case state.Open() && before.Open():
		return
	case state.Open():
		w.room = ""
		w.tell(ctx, HoldEnded, before)
		return
	case before.Open() && first:
		w.log("uploads to archive.org are held", state) // the owner was told before the restart
	case before.Open(), before.Item != state.Item:
		w.tell(ctx, HoldBegan, state)
	}
	w.watchRoom(ctx, state)
}

// watchRoom tells when the room gets less than enough, is used up, or is back.
func (w *HoldWatch) watchRoom(ctx context.Context, state UploadHoldState) {
	var news HoldNews
	switch {
	case !state.RoomKnown:
		return
	case state.Full:
		news = HoldFull
	case state.Low:
		news = HoldLow
	}
	if news == w.room {
		return
	}
	was := w.room
	w.room = news
	switch {
	case news == "":
		w.tell(ctx, HoldRoom, state)
	case news == HoldLow && was == HoldFull:
		w.changed() // a little room is no news; it can be used up again in a minute
	default:
		w.tell(ctx, news, state)
	}
}

func (w *HoldWatch) tell(ctx context.Context, news HoldNews, state UploadHoldState) {
	if news == HoldEnded {
		w.log("uploads to archive.org go on", state)
	} else {
		w.log("uploads to archive.org are held: "+string(news), state)
	}
	w.changed()
	if w.Tell == nil {
		return
	}
	if err := w.Tell(ctx, news, state); err != nil && ctx.Err() == nil && w.Logger != nil {
		w.Logger.Warn("the administrators were not told about the hold of the uploads", "error_type", fmt.Sprintf("%T", err))
	}
}

func (w *HoldWatch) changed() {
	if w.OnChange != nil {
		w.OnChange()
	}
}

func (w *HoldWatch) log(message string, state UploadHoldState) {
	if w.Logger != nil {
		w.Logger.Warn(message, "refused", state.Name(), "streams", state.Streams, "segments", state.Segments,
			"bytes", state.Bytes, "room", state.Room, "room_lasts", state.Lasts.Round(time.Minute).String(),
			"decide_with", "yt2aorg jobs retry or cancel "+state.Name())
	}
}

// HoldLines explains a hold with the texts of t: what happened, what waits, how much room
// there is, and what to do.
func HoldLines(t func(key string, args map[string]string) string, size func(int64) string, state UploadHoldState) []string {
	args := map[string]string{
		"name": state.Name(), "streams": strconv.Itoa(state.Streams), "segments": strconv.Itoa(state.Segments),
		"size": size(state.Bytes), "room": size(state.Room), "hours": strconv.Itoa(int(state.Lasts.Hours())),
	}
	keys := []string{"hold.begin"}
	if state.Message != "" {
		keys, args["answer"] = append(keys, "hold.answer"), state.Message
	}
	keys = append(keys, "hold.waiting")
	switch {
	case !state.RoomKnown:
	case state.Full:
		keys = append(keys, "hold.full")
	case state.Low:
		keys = append(keys, "hold.low")
	case state.Lasts == 0:
		keys = append(keys, "hold.room")
	}
	if state.RoomKnown && state.Lasts > 0 {
		keys = append(keys, "hold.room_time")
	}
	keys = append(keys, "hold.decide")
	lines := make([]string, len(keys))
	for i, key := range keys {
		lines[i] = t(key, args)
	}
	return lines
}
