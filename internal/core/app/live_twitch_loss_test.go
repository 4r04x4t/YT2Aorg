package app

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// These tests are about streams of which nobody could fetch later what is lost.

const (
	mega = uint64(1_000_000)
	giga = 1000 * mega
)

// A past broadcast that does not fit is no better copy than the recording, which
// is on the disk already.
func TestTwitchRecordingStaysWhenTheVideoDoesNotFit(t *testing.T) {
	for name, tc := range map[string]struct {
		free, limit uint64
		stays       bool
	}{
		"room for it":     {free: 100 * giga},
		"small disk":      {free: 30 * giga, stays: true},
		"small max_work":  {free: 100 * giga, limit: 30 * giga, stays: true},
		"large max_work":  {free: 100 * giga, limit: 90 * giga},
		"less than twice": {free: 45 * giga, stays: true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newTwitchBench(t)
			archiver, _ := liveDisk(tc.free, giga, tc.limit)
			archiver.WorkDir = b.work
			b.limit(archiver)
			// 8 Mbit/s: 43 GB in the 12 hours that a running broadcast has to fit.
			b.kept = []keptAnswer{{}, {address: twitchKeptURL, rate: 8000}}
			b.recorder.plays(segments("one", "two"))
			result := b.run(Options{})
			if !tc.stays {
				b.wantHandedOver(result)
				return
			}
			b.want(result, StatusDone, nil)
			b.wantItem("one", "two")
			if len(b.handed) > 0 || len(b.warnings) == 0 || !errors.Is(b.warnings[0], domain.ErrNeedsSpace) {
				t.Errorf("handed over %v, warnings %v", b.handed, b.warnings)
			}
			if notes := strings.Join(result.Metadata["notes"], " "); !strings.Contains(notes, "too large for the computer") {
				t.Errorf("notes %q", notes)
			}
		})
	}
}

// What a downloaded broadcast needs is known when it is over, and yt-dlp needs
// twice the size of what comes in pieces.
func TestRoomForAFinishedBroadcast(t *testing.T) {
	const hour = 8_000_000 / 8 * 3600 // bytes at 8 Mbit/s
	finished := domain.Info{Tbr: 8000, Duration: 3600, LiveStatus: "was_live", Raw: []byte(`{"protocol":"m3u8_native"}`)}
	running := finished
	running.LiveStatus, running.Filesize = "is_live", hour
	running.RequestedFormats = []domain.Format{{Tbr: 8000, Filesize: hour}}
	for name, tc := range map[string]struct {
		info domain.Info
		free uint64
		fits bool
	}{
		"over":                 {finished, 2*hour + giga, true},
		"over, a little less":  {finished, 2*hour + giga - 1, false},
		"running":              {running, 24*hour + giga, true},
		"running, long enough": {running, 23 * hour, false},
	} {
		archiver, _ := liveDisk(tc.free, giga, 0)
		archiver.WorkDir = t.TempDir()
		if err := archiver.LiveDisk().holds(tc.info, domain.StreamsMux); (err == nil) != tc.fits {
			t.Errorf("%s: %v", name, err)
		}
	}
	// What is there now goes away.
	archiver, _ := liveDisk(giga, giga, 0)
	archiver.WorkDir = t.TempDir()
	setSize(t, archiver.WorkDir+"/other.mp4", 2*hour)
	if err := archiver.LiveDisk().holds(finished, domain.StreamsMux); err != nil {
		t.Errorf("the room of another video: %v", err)
	}
	if err := (*LiveDisk)(nil).holds(finished, domain.StreamsMux); err != nil {
		t.Errorf("without limits: %v", err)
	}
}

// A slow connection fills the disk. One uploaded segment makes room to go on: what
// is not recorded while all of them are uploaded is lost.
func TestFullDiskHoldsUpADirectStreamOnlyForOneUpload(t *testing.T) {
	b := newTwitchBench(t)
	b.tries = 1
	stopped, broken := errors.New("connection reset"), errors.New("HTTP 503 SlowDown")
	b.archive.fail("present", broken, broken, broken, broken, broken, broken)
	b.recorder.plays(interrupted(stopped, "one", "two", "three"), segments("four"))
	b.want(b.run(Options{}), StatusFailed, stopped)
	if waiting := len(b.localFiles()); waiting != 3 {
		t.Fatalf("%d segments wait", waiting)
	}
	b.archive.fail("present")
	archiver, disk := liveDisk(1_100, 1_000, 0)
	b.limit(archiver)
	result := b.run(Options{})
	b.want(result, StatusFailed, domain.ErrNeedsSpace)
	if waiting := len(b.localFiles()); waiting != 2 || !result.MadeProgress {
		t.Errorf("%d segments wait, progress %v; want the job to go on after one", waiting, result.MadeProgress)
	}
	disk.free.Store(1 << 40)
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantItem("one", "two", "three", "four")
}

// Twitch refuses single requests now and then. A stream that it does not keep is
// lost while nobody records it, so neither the job nor the site rests.
func TestTwitchRefusesOneQuestion(t *testing.T) {
	busy := refused(fmt.Errorf("yt-dlp: %w: HTTP Error 429", domain.ErrBotCheck))
	t.Run("before the recording", func(t *testing.T) {
		b := newTwitchBench(t)
		b.site.answers = []siteAnswer{busy, busy, runningTwitch()}
		b.recorder.plays(segments("one"))
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantItem("one")
		if len(b.waits) < 2 || b.waits[0] != liveBackoffBase {
			t.Errorf("waited %v", b.waits)
		}
	})
	t.Run("at a segment", func(t *testing.T) {
		b := newTwitchBench(t)
		b.tries = 1
		b.site.answers = []siteAnswer{runningTwitch(), busy, runningTwitch()}
		b.recorder.plays(segments("one", "two"))
		b.want(b.run(Options{}), StatusDone, nil)
		b.wantItem("one", "two")
	})
	t.Run("for longer than the recorder waits", func(t *testing.T) {
		b := newTwitchBench(t)
		b.recorder.plays(func(*recording) (ports.LiveRecordResult, error) {
			return ports.LiveRecordResult{}, fmt.Errorf("ask: %w", domain.ErrBotCheck)
		})
		result := b.run(Options{})
		if result.Status != StatusFailed || errors.Is(result.Err, domain.ErrBotCheck) || jobErrorKind(result.Err) != "rate_limited" {
			t.Errorf("result %s, %v, kind %q", result.Status, result.Err, jobErrorKind(result.Err))
		}
	})
	t.Run("on other sites", func(t *testing.T) {
		b := newTwitchBench(t)
		b.job.URL, b.site.answers = liveURL, []siteAnswer{busy}
		if result := b.run(Options{}); result.Status != StatusBlocked || !errors.Is(result.Err, domain.ErrBotCheck) || len(b.waits) > 0 {
			t.Errorf("result %s, %v, waited %v", result.Status, result.Err, b.waits)
		}
	})
}

func TestTwitchRestsForMinutes(t *testing.T) {
	now := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
	d := &Dispatcher{Now: func() time.Time { return now }, Jitter: func(time.Duration) time.Duration { return 0 }}
	for address, want := range map[string]time.Duration{
		"https://www.twitch.tv/videos/2966000003": 5 * time.Minute, "https://clips.twitch.tv/Name": 5 * time.Minute,
		"https://www.youtube.com/watch?v=x": time.Hour, "https://nottwitch.tv/x": time.Hour,
	} {
		if got := d.botCheckRetryAt(address, 1).Sub(now); got != want {
			t.Errorf("%s rests for %s, want %s", address, got, want)
		}
	}
	if got := d.botCheckRetryAt("https://www.twitch.tv/x", 3).Sub(now); got != 20*time.Minute {
		t.Errorf("the third time in a row: %s", got)
	}
}

// The job says that the end of the stream is missing, although it is done.
func TestRecordingWithoutItsEnd(t *testing.T) {
	for end, want := range map[string]string{"missing": RecordingIncompleteKind, "recorded": "", "unknown": ""} {
		b := newTwitchBench(t)
		b.recorder.plays(withReport(`{"gaps":[],"end":"`+end+`"}`, "one"))
		result := b.run(Options{})
		b.want(result, StatusDone, nil)
		job := b.job
		(&Dispatcher{}).noteExtras(&job, result)
		if job.ErrorKind != want {
			t.Errorf("%s: kind %q, message %q", end, job.ErrorKind, job.ErrorMessage)
		}
	}
	if endMissed([]domain.File{{Name: "x.recording.json", Path: "/does/not/exist"}}) {
		t.Error("a report that cannot be read says nothing")
	}
}

// Whoever reads the item must know that its chat is not simply forgotten.
func TestRecordedStreamSaysThatItHasNoChat(t *testing.T) {
	for chat, want := range map[domain.ChatMode]bool{domain.ChatMessages: true, domain.ChatOff: false} {
		b := newTwitchBench(t)
		b.chat = chat
		b.recorder.plays(segments("one"))
		notes := strings.Join(b.run(Options{}).Metadata["notes"], " ")
		if strings.Contains(notes, "There is no chat") != want {
			t.Errorf("chat %q: notes %q", chat, notes)
		}
	}
}
