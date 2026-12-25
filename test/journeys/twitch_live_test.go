//go:build journeys && linux

package journeys

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestTwitchStreamThatIsKept queues a running stream that Twitch keeps. The job
// waits for the end and archives the whole past broadcast.
func TestTwitchStreamThatIsKept(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(append(quickServer(), "chat: messages")...)
		live := w.goLiveOnTwitch(twitchBroadcast{
			id: 2966646927, stream: "316341660369", started: time.Now().Add(-3 * time.Hour), shows: span{5, 17}, messages: 5,
		}, 4)
		w.standStill(live)
		server := w.startServer()
		w.expect("jobs add", w.must(0, "jobs", "add", twitchAddress), "waits for the end and then archives all of "+twitchVideoURL(2966646927))
		w.eventually(time.Minute, "a job that waits", func() error {
			return contains(w.must(0, "jobs", "show", w.jobs()[0].id), "State: queued", "live_not_finished")
		})
		if stored := w.archive.identifiers(); len(stored) > 0 {
			t.Errorf("published %v while the stream runs", stored)
		}
		w.endOnTwitch(live)
		server.stop()
		time.Sleep(twitchStoredAfter + time.Second)
		w.passTime()
		again := w.startServer()
		w.finished(2*time.Minute, twitchVideoURL(2966646927))
		w.checkOrder([]*twitchBroadcast{live.broadcast})
		if stored := w.archive.identifiers(); len(stored) != 1 {
			t.Errorf("items %v, want one", stored)
		}
		again.stop()
	})
}

// finished waits for the end of a job and fails the journey unless it is done.
func (w *world) finished(limit time.Duration, address string) {
	w.t.Helper()
	state := ""
	w.eventually(limit, "the end of the job", func() error {
		if state = w.jobsByAddress()[address].state; !slices.Contains([]string{"done", "blocked", "failed", "skipped"}, state) {
			return fmt.Errorf("the job of %s is %q", address, state)
		}
		return nil
	})
	if state != "done" {
		w.t.Fatalf("the job is %s:\n%s", state, w.showJob(address))
	}
}

// recordKept starts the server with `twitch.live: record` and queues a stream that
// began a moment ago. When it returns, the server is recording and the stream
// stands still. Its preview picture never appears, so yt-dlp always says that it
// runs.
func (w *world) recordKept() (*process, *twitchLive) {
	w.t.Helper()
	const ready = 6
	w.saveKeys(secretKey)
	w.writeConfig(append(quickServer(), "chat: messages", "twitch: {live: record}")...)
	server := w.startServer()
	live := w.goLiveOnTwitch(twitchBroadcast{
		id: 2966646927, stream: "316341660369", started: time.Now().Add(-ready * twitchPiece * time.Second), shows: span{4, 26}, messages: 90, late: true,
	}, ready)
	w.standStill(live)
	w.expect("jobs add", w.must(0, "jobs", "add", twitchAddress+"/live"), "Live stream: job", twitchVideoURL(live.broadcast.id))
	w.eventually(2*time.Minute, "a recording", func() error {
		if w.twitch.asked("GET piece4.ts of "+live.broadcast.name()) == 0 {
			return fmt.Errorf("nothing was fetched:\n%s", w.showJob(twitchVideoURL(live.broadcast.id)))
		}
		return nil
	})
	return server, live
}

// keptIsArchived fails the journey unless the recorded broadcast is archived from
// its first second to its last, with its chat, and only once.
func (w *world) keptIsArchived(live *twitchLive) {
	w.t.Helper()
	address := twitchVideoURL(live.broadcast.id)
	w.finished(8*time.Minute, address)
	w.checkBroadcast(live.broadcast)
	w.t.Logf("the item has %v", w.archive.stored("twitch-vod-"+live.broadcast.name()))
	if left := w.leftovers(); len(left) > 0 {
		w.t.Errorf("files stay on the disk: %v", left)
	}
	w.expect("the same video again", w.must(0, "archive", address), "already archived")
	if stored := w.archive.identifiers(); len(stored) != 1 {
		w.t.Errorf("items %v, want one", stored)
	}
}

// TestTwitchRecordedFromTheBeginning records a running stream through its past
// broadcast, from its first second to its last.
func TestTwitchRecordedFromTheBeginning(t *testing.T) {
	journey(t, 10*time.Minute, func(w *world) {
		server, live := w.recordKept()
		w.goOn(live)
		w.keptIsArchived(live)
		if pieces := live.broadcast.shows.to - live.broadcast.shows.from; w.twitch.asked("GET piece") != pieces {
			t.Errorf("%d requests for %d pieces: the broadcast was fetched again", w.twitch.asked("GET piece"), pieces)
		}
		described := strings.Join(w.archive.metadata("twitch-vod-"+live.broadcast.name(), "description"), " ")
		if strings.Contains(described, "Length") || !strings.Contains(described, "Recorded while it was live") {
			t.Errorf("the description names a length that was right only at the beginning: %q", described)
		}
		server.stop()
	})
}

// TestTwitchRecordedAfterRestart restarts the server in the middle of such a
// recording.
func TestTwitchRecordedAfterRestart(t *testing.T) {
	journey(t, 10*time.Minute, func(w *world) { interruptKept(w, syscall.SIGTERM) })
}

// TestTwitchRecordedAfterPowerLoss is a power failure at the same moment.
func TestTwitchRecordedAfterPowerLoss(t *testing.T) {
	journey(t, 10*time.Minute, func(w *world) { interruptKept(w, syscall.SIGKILL) })
}

func interruptKept(w *world, sig syscall.Signal) {
	server, live := w.recordKept()
	w.goOn(live)
	w.eventually(time.Minute, "half of the recording", func() error {
		if w.twitch.asked("GET piece14.ts") == 0 {
			return fmt.Errorf("%d pieces were fetched", w.twitch.asked("GET piece"))
		}
		return nil
	})
	server.signal(sig)
	if code := server.wait(time.Minute); sig == syscall.SIGTERM && code != 0 {
		w.t.Errorf("exit code %d after %s:\n%s", code, sig, server.out)
	}
	again := w.startServer()
	w.keptIsArchived(live)
	again.stop()
}

// beingRecorded returns nil when at least so many pieces of the direct stream were
// fetched.
func (w *world) beingRecorded(least int) error {
	if pieces, _ := w.twitch.fetched(0); len(pieces) < least {
		return fmt.Errorf("%d pieces of the stream were fetched", len(pieces))
	}
	return nil
}

// recordDirect starts the server and queues a stream of which Twitch keeps
// nothing. When it returns, the server is recording and the stream stands still.
func (w *world) recordDirect(shows span, ready int, breaks ...span) (*process, *twitchLive) {
	w.t.Helper()
	const stream = "321767233244"
	w.saveKeys(secretKey)
	w.writeConfig(quickServer()...)
	live := w.goLiveOnTwitch(twitchBroadcast{
		id: 2966999999, stream: stream, started: time.Now().Add(-3 * time.Hour), shows: shows, hidden: true,
	}, ready, breaks...)
	w.standStill(live)
	server := w.startServer()
	w.expect("jobs add", w.must(0, "jobs", "add", twitchAddress+"/live"), "from now on", "What was before is missing", "?stream="+stream)
	w.eventually(2*time.Minute, "a recording", func() error { return w.beingRecorded(1) })
	return server, live
}

// TestTwitchStreamThatIsNotKept records a stream of which Twitch keeps nothing,
// from now on to its end. Advertising in the middle is left out. The item says what
// is missing.
func TestTwitchStreamThatIsNotKept(t *testing.T) {
	journey(t, 14*time.Minute, func(w *world) {
		server, live := w.recordDirect(span{10, 35}, twitchWindow+2, span{23, 26})
		w.goOn(live)
		w.finished(12*time.Minute, twitchAddress+"?stream="+live.broadcast.stream)
		w.checkDirect(live.broadcast, 0.3, span{12, 23}, span{26, 35})
		if _, ads := w.twitch.fetched(0); len(ads) > 0 {
			t.Errorf("advertising was fetched: %v", ads)
		}
		server.stop()
	})
}

// TestTwitchDirectAfterRestart restarts the server while it records such a stream.
// Meanwhile the stream goes on for longer than its playlist reaches back. The
// recording goes on in the same item, which says what is missing.
func TestTwitchDirectAfterRestart(t *testing.T) {
	journey(t, 14*time.Minute, func(w *world) {
		server, live := w.recordDirect(span{0, 50}, twitchWindow)
		w.goOn(live)
		w.eventually(2*time.Minute, "a part of the recording", func() error { return w.beingRecorded(twitchWindow + 6) })
		server.stop()
		before, _ := w.twitch.fetched(0)
		seen := len(w.twitch.history())
		time.Sleep((twitchWindow + 1) * twitchPiece * time.Second)
		again := w.startServer()
		w.finished(12*time.Minute, twitchAddress+"?stream="+live.broadcast.stream)
		after, _ := w.twitch.fetched(seen)
		w.t.Logf("fetched %v before and %v after the restart", before, after)
		if len(after) == 0 || after[0] <= before[len(before)-1] {
			t.Fatalf("fetched %v before and %v after the restart, want a gap", before, after)
		}
		w.checkDirect(live.broadcast, 0.5, span{0, before[len(before)-1] + 1}, span{after[0], 50})
		if stored := w.archive.identifiers(); len(stored) != 1 {
			t.Errorf("items %v, want one", stored)
		}
		again.stop()
	})
}

// TestTwitchDirectAfterQuickRestart restarts the server so quickly that the playlist
// still shows everything that was missed. Then nothing is missing.
func TestTwitchDirectAfterQuickRestart(t *testing.T) {
	journey(t, 14*time.Minute, func(w *world) { interruptDirect(w, syscall.SIGTERM) })
}

// TestTwitchDirectAfterPowerLoss is a short power failure at the same moment.
func TestTwitchDirectAfterPowerLoss(t *testing.T) {
	journey(t, 14*time.Minute, func(w *world) { interruptDirect(w, syscall.SIGKILL) })
}

func interruptDirect(w *world, sig syscall.Signal) {
	server, live := w.recordDirect(span{0, 35}, twitchWindow)
	w.goOn(live)
	w.eventually(2*time.Minute, "a part of the recording", func() error { return w.beingRecorded(twitchWindow + 6) })
	server.signal(sig)
	server.wait(time.Minute)
	w.twitch.change(func() { live.ready++ }) // one more has appeared meanwhile
	w.standStill(live)
	seen := w.twitch.asked("GET live playlist")
	again := w.startServer()
	w.eventually(2*time.Minute, "a recording after the restart", func() error {
		if w.twitch.asked("GET live playlist") == seen {
			return errors.New("nobody has asked for the playlist")
		}
		return nil
	})
	w.goOn(live)
	w.finished(12*time.Minute, twitchAddress+"?stream="+live.broadcast.stream)
	w.checkDirect(live.broadcast, 0.5, span{0, 35})
	if stored := w.archive.identifiers(); len(stored) != 1 {
		w.t.Errorf("items %v, want one", stored)
	}
	again.stop()
}

// TestTwitchVideoFoundLater records a stream whose past broadcast Twitch shows only
// after the recording has begun. A video job archives that one, and nothing of the
// recording is published.
func TestTwitchVideoFoundLater(t *testing.T) {
	journey(t, 14*time.Minute, func(w *world) {
		server, live := w.recordDirect(span{3, 20}, twitchWindow+4)
		w.twitch.change(func() { live.broadcast.hidden = false })
		w.goOn(live)
		direct, kept := twitchAddress+"?stream="+live.broadcast.stream, twitchVideoURL(live.broadcast.id)
		w.eventually(8*time.Minute, "a video job", func() error {
			if jobs := w.jobsByAddress(); jobs[direct].state != "skipped" || jobs[kept].id == "" {
				return fmt.Errorf("jobs %v", jobs)
			}
			return nil
		})
		w.expect("the job of the recording", w.showJob(direct), "another job archives all of it")
		if left := w.leftovers(); slices.ContainsFunc(left, func(name string) bool { return strings.HasSuffix(name, ".mkv") }) {
			t.Errorf("the recording stays on the disk: %v", left)
		}
		server.stop()
		time.Sleep(twitchStoredAfter + time.Second)
		w.passTime()
		again := w.startServer()
		w.finished(2*time.Minute, kept)
		w.checkBroadcast(live.broadcast)
		if stored := w.archive.identifiers(); len(stored) != 1 {
			t.Errorf("items %v, want one", stored)
		}
		again.stop()
	})
}
