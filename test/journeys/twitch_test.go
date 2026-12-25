//go:build journeys && linux

package journeys

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const twitchDay = 24 * time.Hour

// TestTwitchPastBroadcast archives a past broadcast with its chat.
func TestTwitchPastBroadcast(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const id = 2960555530
		w.saveKeys(secretKey)
		w.writeConfig("chat: messages", "comments: top", "rate_limit: {sleep_requests: 0s, sleep_min: 0s, sleep_max: 0s}")
		broadcast := w.twitch.show(twitchBroadcast{
			id: id, stream: "318735712228", started: time.Now().Add(-3 * twitchDay), shows: span{8, 22}, messages: 100,
		})

		link := fmt.Sprintf("https://m.twitch.tv/%s/v/%d?t=1h2m", twitchName, id)
		planned := w.must(0, "archive", "--dry-run", link)
		w.expect("the dry run", planned, "twitch-vod-v2960555530", "Twitch deletes this video between about "+
			broadcast.started.Add(7*twitchDay).UTC().Format(time.DateOnly))
		warned := w.must(0, "archive", "--dry-run", "--collection", "test_collection", link)
		w.expect("the warning", warned, "archive.org deletes what is in test_collection")

		w.expect("archive", w.must(0, "archive", link), "1 done", "https://archive.org/details/twitch-vod-v2960555530")
		w.checkBroadcast(broadcast)
		if with := w.twitch.asked("with a login"); with > 0 {
			t.Errorf("%d requests carried a login", with)
		}
		before := w.twitch.asked("GET piece")
		w.expect("the same video again", w.must(0, "archive", twitchVideoURL(id)), "already archived")
		if again := w.twitch.asked("GET piece") - before; again > 0 {
			t.Errorf("%d pieces of an archived video were downloaded again", again)
		}
	})
}

// TestTwitchChannelByBot sends the link of a channel's past broadcasts to the bot.
// One tap archives all of them, the oldest first.
func TestTwitchChannelByBot(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(append(quickServer(), "chat: messages", "telegram:", "  users:", fmt.Sprintf("    - {id: %d, role: admin}", admin))...)
		broadcasts := w.showBroadcasts(3, 50, 30, 2)
		server := w.startServer("YT2AORG_TELEGRAM_TOKEN=" + botToken)
		w.telegram.say(admin, twitchAddress+"/videos?filter=archives&sort=time")
		var preview message
		w.eventually(time.Minute, "a preview", func() (err error) {
			if preview, err = w.telegram.find(admin, "Videos: 3"); err == nil {
				_, err = preview.archiveButton()
			}
			return err
		})
		w.expect("the preview", preview.text, "deleted on about "+broadcasts[0].started.Add(60*twitchDay).UTC().Format(time.DateOnly))
		w.pressArchive(admin, preview)
		w.eventually(3*time.Minute, "three finished jobs", func() error {
			list := w.must(0, "jobs", "list")
			if strings.Count(list, "\tdone\t") != len(broadcasts) {
				return errors.New(list)
			}
			return nil
		})
		w.checkOrder(broadcasts)
		server.stop()
	})
}

// showBroadcasts fills the channel with past broadcasts that began so many days
// ago. Each shows another part of the film.
func (w *world) showBroadcasts(messages int, days ...int) []*twitchBroadcast {
	var all []*twitchBroadcast
	next := 0
	for i, age := range days {
		pieces := span{next, next + 3 + i}
		next = pieces.to
		all = append(all, w.twitch.show(twitchBroadcast{
			id: 2900000000 + i, stream: fmt.Sprintf("31870000000%d", i), started: time.Now().Add(-time.Duration(age) * twitchDay),
			shows: pieces, messages: messages,
		}))
	}
	return all
}

// checkOrder fails the journey unless the broadcasts are archived in this order.
// Videos of YouTube may follow.
func (w *world) checkOrder(broadcasts []*twitchBroadcast, others ...string) {
	w.t.Helper()
	var order []string
	for _, b := range broadcasts {
		w.checkBroadcast(b)
		order = append(order, b.name()+".mp4")
	}
	for _, id := range others {
		order = append(order, id+".mp4")
	}
	if got := w.uploadOrder(".mp4"); !slices.Equal(got, order) {
		w.t.Errorf("archived in the order %v, want %v", got, order)
	}
}

// TestTwitchQueueOldestFirst queues the past broadcasts of a channel behind a
// video that already waits. One of them is archived already. The server restarts
// in the middle of a download.
func TestTwitchQueueOldestFirst(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		const other = "waitsLonger"
		w.saveKeys(secretKey)
		w.writeConfig(append(quickServer(), "chat: messages")...)
		broadcasts := w.showBroadcasts(50, 50, 40, 30, 2)
		archived := broadcasts[1]
		w.must(0, "archive", twitchVideoURL(archived.id))
		w.checkBroadcast(archived)
		pieces := w.twitch.asked("GET piece")

		w.site.publish(video{id: other, title: "Queued before"})
		w.must(0, "jobs", "add", watchURL(other))
		w.expect("jobs add", w.must(0, "jobs", "add", twitchAddress+"/videos?filter=archives&sort=time"),
			"Queued 3 job(s).", "Already on archive.org, so it needs no job: one video", twitchVideoURL(archived.id))

		begun, release := w.holdDownload(broadcasts[2])
		server := w.startServer()
		await(t, begun, server, "the download of the third broadcast")
		w.waitForStates(time.Minute, map[string]string{twitchVideoURL(broadcasts[0].id): "done", watchURL(other): "queued"})
		server.stop()
		close(release)
		again := w.startServer()
		want := map[string]string{watchURL(other): "done"}
		for _, b := range []*twitchBroadcast{broadcasts[0], broadcasts[2], broadcasts[3]} {
			want[twitchVideoURL(b.id)] = "done"
		}
		w.waitForStates(3*time.Minute, want)
		w.checkOrder([]*twitchBroadcast{archived, broadcasts[0], broadcasts[2], broadcasts[3]}, other)
		checkItem(w, "youtube-"+other, other)
		if n := w.twitch.asked(".ts of " + archived.name()); n != pieces {
			t.Errorf("%d pieces of the archived broadcast were fetched, want only the %d from before", n, pieces)
		}
		if left := w.leftovers(); len(left) > 0 {
			t.Errorf("files stay on the disk: %v", left)
		}
		again.stop()
	})
}

// holdDownload stops the first piece of a broadcast on its way. Receive from begun
// to wait for it, and close release to let everything pass.
func (w *world) holdDownload(b *twitchBroadcast) (begun, release chan struct{}) {
	begun, release = make(chan struct{}, 1), make(chan struct{})
	w.twitch.change(func() {
		w.twitch.hold = func(asked *twitchBroadcast, _ string) {
			if asked != b {
				return
			}
			select {
			case begun <- struct{}{}:
			default:
			}
			<-release
		}
	})
	return begun, release
}

// await waits until something has begun.
func await(t *testing.T, begun <-chan struct{}, server *process, what string) {
	t.Helper()
	select {
	case <-begun:
	case <-time.After(2 * time.Minute):
		t.Fatalf("%s has not begun:\n%s", what, server.out)
	}
}

// TestTwitchDeletedWhileWaiting deletes a past broadcast before its turn, and the
// past broadcast of a stream that still runs. Nothing half may be published, and
// the jobs say what happened.
func TestTwitchDeletedWhileWaiting(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		broadcasts := w.showBroadcasts(0, 20, 5)
		running := w.goLiveOnTwitch(twitchBroadcast{
			id: 2966646927, stream: "316341660369", started: time.Now().Add(-3 * time.Hour), shows: span{30, 40},
		}, 4)
		w.standStill(running)
		w.expect("jobs add", w.must(0, "jobs", "add", twitchAddress), "Queued 3 job(s).", "waits for the end")

		begun, release := w.holdDownload(broadcasts[0])
		server := w.startServer()
		await(t, begun, server, "the download of the first broadcast")
		w.twitch.change(func() { broadcasts[1].hidden = true })
		close(release)
		first, deleted, live := twitchVideoURL(broadcasts[0].id), twitchVideoURL(broadcasts[1].id), twitchVideoURL(running.broadcast.id)
		w.waitForStates(2*time.Minute, map[string]string{first: "done", deleted: "failed", live: "queued"})
		// Twitch also says so when it only has a short problem, so one answer is not enough.
		w.expect("the job of the deleted broadcast", w.showJob(deleted), "State: failed", "Error kind: unavailable", "Attempts: 5", "does not exist")
		w.expect("the job of the running stream", w.showJob(live), "live_not_finished")

		w.twitch.change(func() { running.broadcast.hidden = true })
		server.stop()
		w.passTime()
		again := w.startServer()
		w.waitForStates(2*time.Minute, map[string]string{live: "failed"})
		w.expect("the job of the stream", w.showJob(live), "Error kind: unavailable", "does not exist")
		w.checkBroadcast(broadcasts[0])
		if stored := w.archive.identifiers(); len(stored) != 1 {
			t.Errorf("items %v, want only that of the first broadcast", stored)
		}
		if left := w.leftovers(); len(left) > 0 {
			t.Errorf("files stay on the disk: %v", left)
		}
		again.stop()
	})
}

// TestTwitchWatchedChannel adds a channel. What it still has is archived, except
// for what archive.org has already. When the channel deletes the past broadcast of
// its running stream, the rest of the stream is recorded.
func TestTwitchWatchedChannel(t *testing.T) {
	journey(t, 14*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		broadcasts := w.showBroadcasts(0, 50, 5)
		w.must(0, "archive", twitchVideoURL(broadcasts[0].id))
		running := w.goLiveOnTwitch(twitchBroadcast{
			id: 2966646927, stream: "316341660369", started: time.Now().Add(-3 * time.Hour), shows: span{30, 55},
		}, twitchWindow+2)
		w.standStill(running)

		w.expect("channels add", w.must(0, "channels", "add", twitchAddress, "--collection", collection, "--interval", "5s"), "twitch-"+twitchLogin)
		server := w.startServer()
		second, kept := twitchVideoURL(broadcasts[1].id), twitchVideoURL(running.broadcast.id)
		w.waitForStates(3*time.Minute, map[string]string{second: "done", kept: "queued"})
		w.expect("channels list", w.must(0, "channels", "list"), "next deletion by Twitch: on about "+
			broadcasts[0].started.Add(60*twitchDay).UTC().Format(time.DateOnly))
		if jobs := w.jobsByAddress(); jobs[twitchVideoURL(broadcasts[0].id)].id != "" || len(jobs) != 2 {
			t.Errorf("jobs %v, want none for what is archived already", jobs)
		}

		w.twitch.change(func() { running.broadcast.hidden = true })
		w.eventually(2*time.Minute, "a recording of the running stream", func() error { return w.beingRecorded(1) })
		w.goOn(running)
		direct := twitchAddress + "?stream=" + running.broadcast.stream
		w.waitForStates(8*time.Minute, map[string]string{direct: "done"})
		w.checkOrder(broadcasts)
		w.checkDirect(running.broadcast, 0.3, span{32, 55})
		server.stop()
	})
}
