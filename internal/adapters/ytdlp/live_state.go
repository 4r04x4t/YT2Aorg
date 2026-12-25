package ytdlp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	liveStateName    = "live-state.json"
	liveStateVersion = 1
	liveStateLimit   = 16 << 20
)

// livePart is one complete segment file that the caller has not taken yet.
// Times are seconds on the recording's media clock.
type livePart struct {
	Sequence int     `json:"sequence"`
	Name     string  `json:"name"`
	Start    float64 `json:"start"`
	End      float64 `json:"end"`
	liveStreams
	// Alone means that one of two separate streams had really ended before the
	// other: the segment may lack it.
	Alone bool `json:"alone,omitempty"`
	// Known and Reached are End and Reached of the state before this segment,
	// or 0. They are only set for the first segment of a round.
	Known   float64 `json:"known,omitempty"`
	Reached float64 `json:"reached,omitempty"`
	// Rest is Uneven of the state before this segment.
	Rest bool `json:"rest,omitempty"`
	// Last marks the segments written while a round ended, where one stream
	// may reach further than the other.
	Last bool `json:"last,omitempty"`
	// Checked means the packets of the file were already looked at.
	Checked bool `json:"checked,omitempty"`
}

// known is the media time up to which the recording is complete without this
// segment. The first segment of a round begins a little earlier.
func (p livePart) known() float64 { return max(p.Start, p.Known) }

// liveStreams says which streams the site announced.
type liveStreams struct {
	Video bool `json:"video,omitempty"`
	Audio bool `json:"audio,omitempty"`
	// Separate means both were downloaded by their own process.
	Separate bool `json:"separate,omitempty"`
}

// liveState is what the recorder remembers between runs. It lives next to the
// segments, so that a restart never depends on the caller's database.
type liveState struct {
	Version int    `json:"version"`
	VideoID string `json:"video_id"`
	// Delivered is the highest sequence number the caller has taken.
	Delivered int `json:"delivered"`
	// Next is the sequence number of the next new segment.
	Next    int        `json:"next"`
	Pending []livePart `json:"pending,omitempty"`
	// Dropped is the highest number of the files that do not count and have to
	// be deleted, from Next on, or 0.
	Dropped int `json:"dropped,omitempty"`
	// Streams, Open and Started describe the segment that is being written:
	// it starts at media time Open.
	Streams liveStreams `json:"streams"`
	Open    float64     `json:"open"`
	// Base and End are the media times of the first and the last recorded
	// media; both are only meaningful when Started is set.
	Base    float64 `json:"base"`
	End     float64 `json:"end"`
	Started bool    `json:"started"`
	// Reached is End, or later when one of two streams was recorded a little
	// further than the other.
	Reached float64 `json:"reached,omitempty"`
	// Uneven means that one stream of the last segment ended much earlier than
	// the other, so that something between them is still missing.
	Uneven bool `json:"uneven,omitempty"`
	// Origin is the wall-clock time of Base, and CapturedAt the same time when
	// it is known well enough to be published.
	Origin     time.Time `json:"origin"`
	CapturedAt time.Time `json:"captured_at"`
	// Dated means that Origin is the date which the playlist of a direct Twitch
	// stream gave, so that other dates in it can be compared with it.
	Dated bool `json:"dated,omitempty"`
	// FromNow means that the first media came from a source that could not be
	// rewound. Its clock is the wall clock, which fits no other source.
	FromNow bool `json:"from_now,omitempty"`
	// FromStart says whether Base is the beginning of the stream. Known is
	// false once anything may be missing. The overlap that every resume repeats
	// on purpose does not count.
	FromStart bool `json:"from_start"`
	Known     bool `json:"known"`
	// Gaps are the missing parts of a direct Twitch stream. AdsRemoved and
	// AdsUnknown say how the parts of the recording were made: without its
	// advertising, or in a way that may include it.
	Gaps       []recordingGap `json:"gaps,omitempty"`
	AdsRemoved bool           `json:"ads_removed,omitempty"`
	AdsUnknown bool           `json:"ads_unknown,omitempty"`
	// SawEnd means that a direct Twitch stream was recorded up to the end of its
	// playlist, and MissedEnd that it ended while nobody recorded it.
	SawEnd    bool `json:"saw_end,omitempty"`
	MissedEnd bool `json:"missed_end,omitempty"`
	// Ended means everything the site had was recorded.
	Ended bool `json:"ended"`
}

// at converts a media time to wall-clock time.
func (s liveState) at(media float64) time.Time {
	return s.Origin.Add(time.Duration((media - s.Base) * float64(time.Second))).UTC()
}

// liveLedger is the state file with the lock and the wake-up signal that the
// recorder's goroutines share.
type liveLedger struct {
	dir string

	mu      sync.Mutex
	state   liveState
	changed chan struct{} // closed and replaced on every change
}

// openLiveLedger reads the state of an earlier run. found is false when there
// is none that can be used; the reason of a damaged file is returned in warning.
func openLiveLedger(dir, videoID string) (ledger *liveLedger, found bool, warning error) {
	ledger = &liveLedger{
		dir: dir, changed: make(chan struct{}),
		state: liveState{Version: liveStateVersion, VideoID: videoID, Next: 1},
	}
	state, err := readLiveState(filepath.Join(dir, liveStateName))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return ledger, false, nil
	case err != nil:
		return ledger, false, err
	case state.Version != liveStateVersion || state.VideoID != videoID:
		return ledger, false, fmt.Errorf("live state is for video %q, version %d", state.VideoID, state.Version)
	}
	ledger.state = state
	return ledger, true, nil
}

func readLiveState(path string) (liveState, error) {
	file, err := os.Open(path) //nolint:gosec // G304: fixed name in the job's private directory
	if err != nil {
		return liveState{}, fmt.Errorf("open live state: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(file, liveStateLimit))
	if err := errors.Join(err, file.Close()); err != nil {
		return liveState{}, fmt.Errorf("read live state: %w", err)
	}
	var state liveState
	if err := json.Unmarshal(data, &state); err != nil {
		return liveState{}, fmt.Errorf("parse live state: %w", err)
	}
	if state.Next < 1 || state.Delivered < 0 || state.Delivered >= state.Next {
		return liveState{}, errors.New("live state has impossible sequence numbers")
	}
	for _, part := range state.Pending {
		if part.Name != liveSegmentName(state.VideoID, part.Sequence) || part.Sequence >= state.Next {
			return liveState{}, errors.New("live state names a file that is not one of its segments")
		}
	}
	return state, nil
}

// snapshot returns a copy of the state.
func (l *liveLedger) snapshot() liveState {
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.state
	state.Pending = append([]livePart(nil), l.state.Pending...)
	return state
}

// update changes the state, saves it and wakes everybody who waits for a change.
func (l *liveLedger) update(change func(*liveState)) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	change(&l.state)
	l.signal()
	return writeLiveState(l.dir, l.state)
}

// wake tells everybody who watches the ledger to look again.
func (l *liveLedger) wake() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.signal()
}

func (l *liveLedger) signal() {
	close(l.changed)
	l.changed = make(chan struct{})
}

// waiting is the number of complete segments the caller has not taken yet.
func (l *liveLedger) waiting() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.state.Pending)
}

// watch returns a channel that is closed at the next change. Take it before
// looking at the state, so that no change is missed.
func (l *liveLedger) watch() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.changed
}

// writeLiveState replaces the state file in one step. os.CreateTemp makes the
// file readable by its owner only.
func writeLiveState(dir string, state liveState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode live state: %w", err)
	}
	file, err := os.CreateTemp(dir, ".live-state-*")
	if err != nil {
		return fmt.Errorf("create live state: %w", err)
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err == nil {
		err = moveFile(file.Name(), filepath.Join(dir, liveStateName))
	}
	if err != nil {
		return errors.Join(fmt.Errorf("write live state: %w", err), removeIfExists(file.Name()))
	}
	return nil
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", filepath.Base(path), err)
	}
	return nil
}
