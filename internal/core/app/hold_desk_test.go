package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type holdFacts struct {
	hold    domain.UploadHold
	footage []domain.UnsentFootage
	err     error
}

func (f *holdFacts) UploadHold(context.Context) (domain.UploadHold, error) { return f.hold, f.err }
func (f *holdFacts) UnsentFootage(context.Context) ([]domain.UnsentFootage, error) {
	return f.footage, f.err
}

const gigabyte = 1_000_000_000

func holdDesk(free, maxWork uint64) (*HoldDesk, *holdFacts, *changingDisk) {
	facts := &holdFacts{hold: domain.UploadHold{Item: otherItem}, footage: []domain.UnsentFootage{
		{Job: "a", Recording: true, Segments: 2, Bytes: 2 * gigabyte, Length: time.Hour},
		{Job: "b", Segments: 1, Bytes: gigabyte, Length: time.Hour},
	}}
	disk := &changingDisk{}
	disk.free.Store(free)
	return &HoldDesk{Store: facts, Disk: disk, WorkDir: "work", ReserveBytes: 10 * gigabyte, MaxWorkBytes: maxWork}, facts, disk
}

// The owner sees what waits, how much room there is, and how long that lasts at the rate of
// the streams that are recorded now.
func TestTheStateOfAHold(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		free, maxWork uint64
		room          int64
		lasts         time.Duration
		low, full     bool
	}{
		"much room":          {110 * gigabyte, 0, 100 * gigabyte, 50 * time.Hour, false, false},
		"some hours":         {30 * gigabyte, 0, 20 * gigabyte, 10 * time.Hour, true, false},
		"the reserve":        {9 * gigabyte, 0, 0, 0, true, true},
		"the storage cap":    {110 * gigabyte, 7 * gigabyte, 4 * gigabyte, 2 * time.Hour, true, false},
		"the cap is reached": {110 * gigabyte, 3 * gigabyte, 0, 0, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			desk, _, _ := holdDesk(tt.free, tt.maxWork)
			state, err := desk.State(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			want := UploadHoldState{UploadHold: domain.UploadHold{Item: otherItem}, Streams: 2, Segments: 3, Bytes: 3 * gigabyte,
				RoomKnown: true, Room: tt.room, Lasts: tt.lasts, Low: tt.low, Full: tt.full}
			if state != want {
				t.Errorf("state = %+v\nwant    %+v", state, want)
			}
		})
	}
	desk, facts, _ := holdDesk(9*gigabyte, 0)
	facts.hold = domain.UploadHold{}
	if state, err := desk.State(t.Context()); err != nil || !state.Open() || state.Low {
		t.Errorf("without a hold: %+v, %v", state, err)
	}
	facts.err = errors.New("locked")
	if _, err := desk.State(t.Context()); err == nil {
		t.Error("no error")
	}
}

// A stream that begins during a hold has no rate yet. Little room is reported all the same.
func TestLittleRoomWithoutARate(t *testing.T) {
	t.Parallel()
	desk, facts, _ := holdDesk(17*gigabyte, 0)
	facts.footage = nil
	if state, err := desk.State(t.Context()); err != nil || !state.Low || state.Lasts != 0 {
		t.Errorf("state = %+v, %v", state, err)
	}
}

// Every change is told once: the hold, that the room runs out, that it is used up, and the
// end. A server that is started again does not repeat the first, but the warnings.
func TestTheOwnerIsToldAboutAHold(t *testing.T) {
	t.Parallel()
	desk, facts, disk := holdDesk(110*gigabyte, 0)
	held := facts.hold
	facts.hold = domain.UploadHold{}
	var told []string
	newWatch := func() *HoldWatch {
		return &HoldWatch{Desk: desk, Tell: func(_ context.Context, news HoldNews, state UploadHoldState) error {
			told = append(told, string(news)+" "+state.Name())
			return errors.New("telegram is away")
		}}
	}
	watch := newWatch()
	expect := func(want ...string) {
		t.Helper()
		for range 2 {
			watch.look(t.Context())
		}
		if !slices.Equal(told, want) {
			t.Fatalf("told %q, want %q", told, want)
		}
		told = nil
	}
	expect()
	facts.hold = held
	expect("began " + otherItem)
	disk.free.Store(20 * gigabyte)
	expect("low " + otherItem)
	watch = newWatch()
	expect("low " + otherItem)
	disk.free.Store(gigabyte)
	expect("full " + otherItem)
	disk.free.Store(110 * gigabyte)
	expect("room " + otherItem)
	disk.free.Store(20 * gigabyte)
	expect("low " + otherItem)
	facts.hold.Item = "youtube-second" // the first one was decided
	expect("began youtube-second")
	facts.hold.Job = "its-job"
	expect()
	facts.err = errors.New("locked")
	expect()
	facts.err, facts.hold = nil, domain.UploadHold{}
	expect("ended its-job")
}

func TestHoldLinesNameWhatMatters(t *testing.T) {
	t.Parallel()
	desk, _, disk := holdDesk(110*gigabyte, 0)
	text := func() string {
		state, err := desk.State(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(HoldLines(func(key string, args map[string]string) string {
			return strings.TrimPrefix(key, "hold.") + " " + map[string]string{"hold.begin": args["name"], "hold.waiting": args["segments"],
				"hold.room_time": args["hours"], "hold.decide": args["name"]}[key]
		}, func(int64) string { return "" }, state), "|")
	}
	if got := text(); got != "begin youtube-other|waiting 3|room_time 50|decide youtube-other" {
		t.Error(got)
	}
	disk.free.Store(20 * gigabyte)
	if got := text(); got != "begin youtube-other|waiting 3|low |room_time 5|decide youtube-other" {
		t.Error(got)
	}
	disk.free.Store(0)
	if got := text(); got != "begin youtube-other|waiting 3|full |decide youtube-other" {
		t.Error(got)
	}
}
