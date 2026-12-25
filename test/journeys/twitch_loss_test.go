//go:build journeys && linux

package journeys

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// These journeys are about everything that would be lost for good: Twitch deletes
// its broadcasts, and an item that exists is never replaced.

func (a *archive) metadata(id, key string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if found := a.items[id]; found != nil {
		return slices.Clone(found.metadata[key])
	}
	return nil
}

// setFault lets a function answer requests instead of Twitch; nil ends that.
func (w *world) setFault(fault func(http.ResponseWriter, *http.Request, string) bool) {
	w.twitch.change(func() { w.twitch.fault = fault })
}

func isChatRequest(body string) bool { return strings.Contains(body, "VideoCommentsByOffsetOrCursor") }

// ended waits until the job of an address runs no more and returns its state.
func (w *world) ended(limit time.Duration, address string) string {
	w.t.Helper()
	state := ""
	w.eventually(limit, "the end of the job", func() error {
		if state = w.jobsByAddress()[address].state; !slices.Contains([]string{"done", "blocked", "failed", "skipped"}, state) {
			return fmt.Errorf("the job of %s is %q", address, state)
		}
		return nil
	})
	return state
}

// TestTwitchCutPlaylist asks for a broadcast of which Twitch's playlist shows only a
// part. That part must not count as the broadcast.
func TestTwitchCutPlaylist(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		b := w.twitch.show(twitchBroadcast{id: 2960555530, stream: "318735712228", started: time.Now().Add(-3 * twitchDay), shows: span{8, 22}, cut: 5})
		w.expect("archive", w.must(3, "archive", twitchVideoURL(b.id)), "the file holds 10s of a video of 28s", "1 failed")
		if stored := w.archive.identifiers(); len(stored) > 0 {
			t.Errorf("a part was archived: %v", stored)
		}
		w.twitch.change(func() { b.cut = 0 })
		w.must(0, "archive", twitchVideoURL(b.id))
		w.checkBroadcast(b)
	})
}

// TestTwitchStreamWithDropouts queues a stream that has lost its connection for a
// long time. By its length it ended hours ago, and it has a preview picture.
func TestTwitchStreamWithDropouts(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		live := w.goLiveOnTwitch(twitchBroadcast{
			id: 2966646927, stream: "316341660369", started: time.Now().Add(-3 * time.Hour), shows: span{5, 17}, early: true, dropouts: true,
		}, 4)
		w.standStill(live)
		address := twitchVideoURL(live.broadcast.id)
		w.must(0, "jobs", "add", twitchAddress)
		server := w.startServer()
		w.eventually(time.Minute, "a job that waits", func() error { return contains(w.showJob(address), "State: queued", "live_not_finished") })
		w.endOnTwitch(live)
		server.stop()
		w.passTime()
		again := w.startServer()
		w.finished(2*time.Minute, address)
		w.checkBroadcast(live.broadcast)
		again.stop()
	})
}

// TestTwitchWithoutPicture archives a broadcast of which Twitch never makes a
// preview picture. yt-dlp takes it for a running one for ever.
func TestTwitchWithoutPicture(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		for i, age := range []time.Duration{10 * twitchDay, 5 * time.Hour} {
			b := w.twitch.show(twitchBroadcast{id: 2960555530 + i, stream: fmt.Sprint(318735712228 + i), started: time.Now().Add(-age), shows: span{8 + 5*i, 12 + 5*i}, late: true})
			w.expect("archive", w.must(0, "archive", twitchVideoURL(b.id)), "1 done")
			w.checkBroadcast(b)
		}
	})
}

// TestTwitchVideoTooLarge records a stream whose past broadcast appears later but
// does not fit on this computer. The recording stays.
func TestTwitchVideoTooLarge(t *testing.T) {
	journey(t, 14*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(append(quickServer(), "max_work: 5MB")...)
		live := w.goLiveOnTwitch(twitchBroadcast{
			id: 2966999999, stream: "321767233244", started: time.Now().Add(-10 * time.Hour), shows: span{3, 20}, hidden: true,
		}, twitchWindow+4)
		w.standStill(live)
		server := w.startServer()
		w.must(0, "jobs", "add", twitchAddress+"/live")
		w.eventually(2*time.Minute, "a recording", func() error { return w.beingRecorded(1) })
		w.twitch.change(func() { live.broadcast.hidden = false })
		w.goOn(live)
		w.finished(12*time.Minute, twitchAddress+"?stream="+live.broadcast.stream)
		identifier := "twitch-stream-" + live.broadcast.stream
		if notes := strings.Join(w.archive.metadata(identifier, "notes"), " "); !strings.Contains(notes, "too large for the computer that recorded it") {
			t.Errorf("notes %q", notes)
		}
		if stored := w.archive.identifiers(); !slices.Equal(stored, []string{identifier}) || len(w.jobsByAddress()) != 1 {
			t.Errorf("items %v, jobs %v", stored, w.jobsByAddress())
		}
		server.stop()
	})
}

// TestTwitchEndMissed ends a stream while the server is off. The item is archived,
// and the job says that its end is missing.
func TestTwitchEndMissed(t *testing.T) {
	journey(t, 14*time.Minute, func(w *world) {
		server, live := w.recordDirect(span{0, 40}, twitchWindow)
		w.goOn(live)
		w.eventually(2*time.Minute, "a part of the recording", func() error { return w.beingRecorded(twitchWindow + 6) })
		server.stop()
		before, _ := w.twitch.fetched(0)
		w.endOnTwitch(live)
		again := w.startServer()
		address := twitchAddress + "?stream=" + live.broadcast.stream
		w.finished(12*time.Minute, address)
		w.expect("the job", w.showJob(address), "Error kind: recording_incomplete", "the end of the stream is missing")
		w.checkDirect(live.broadcast, 0.5, span{0, before[len(before)-1] + 1})
		again.stop()
	})
}

// TestTwitchRefusal refuses the playlist of a stream once and then every question
// for some seconds. Twitch keeps nothing of the stream, so the recording has to go
// on soon.
func TestTwitchRefusal(t *testing.T) {
	journey(t, 14*time.Minute, func(w *world) {
		server, live := w.recordDirect(span{0, 45}, twitchWindow)
		w.goOn(live)
		w.eventually(2*time.Minute, "a part of the recording", func() error { return w.beingRecorded(twitchWindow + 4) })
		var since time.Time
		questions := 0
		w.setFault(func(rw http.ResponseWriter, r *http.Request, _ string) bool {
			switch {
			case strings.HasSuffix(r.URL.Path, "index-dvr.m3u8") && since.IsZero():
				since = time.Now()
				http.Error(rw, "refused", http.StatusForbidden)
			case r.Host == gqlHost && !since.IsZero() && time.Since(since) < 8*time.Second:
				questions++
				http.Error(rw, "slow down", http.StatusTooManyRequests)
			default:
				return false
			}
			return true
		})
		address := twitchAddress + "?stream=" + live.broadcast.stream
		w.finished(12*time.Minute, address)
		pieces, _ := w.twitch.fetched(0)
		at := slices.IndexFunc(pieces[1:], func(piece int) bool { return !slices.Contains(pieces, piece-1) }) + 1
		if questions == 0 || at < 1 || pieces[len(pieces)-1] != 44 {
			t.Fatalf("%d refusals; fetched %v", questions, pieces)
		}
		// Half a minute until the next question, and what the playlist still shows.
		if missing := (pieces[at] - pieces[at-1] - 1) * twitchPiece; missing > 45 {
			t.Errorf("%d seconds are missing after one refusal", missing)
		}
		w.checkDirect(live.broadcast, 0.5, span{0, pieces[at-1] + 1}, span{pieces[at], 45})
		server.stop()
	})
}

// TestTwitchLostPiece asks for a broadcast of which Twitch does not hand out one
// piece. An item with a hole is never published. The pieces before it are fetched
// only once.
func TestTwitchLostPiece(t *testing.T) {
	journey(t, 14*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		b := w.twitch.show(twitchBroadcast{id: 2960555530, stream: "318735712228", started: time.Now().Add(-3 * twitchDay), shows: span{8, 22}})
		w.setFault(func(rw http.ResponseWriter, r *http.Request, _ string) bool {
			if !strings.HasSuffix(r.URL.Path, "/piece20.ts") {
				return false
			}
			http.Error(rw, "forbidden", http.StatusForbidden)
			return true
		})
		address := twitchVideoURL(b.id)
		server := w.startServer()
		w.must(0, "jobs", "add", address)
		if state := w.ended(10*time.Minute, address); state != "failed" {
			t.Errorf("the job is %s", state)
		}
		w.expect("the job", w.showJob(address), "Attempts: 5", "incomplete_download")
		if fetched := w.twitch.asked("GET piece"); fetched != 12 {
			t.Errorf("%d requests for the 12 pieces before the hole", fetched)
		}
		if left := w.leftovers(); len(left) > 0 || len(w.archive.identifiers()) > 0 {
			t.Errorf("on the disk: %v, items %v", left, w.archive.identifiers())
		}
		// Twitch hands out the piece again.
		w.setFault(nil)
		w.must(0, "jobs", "retry", w.jobsByAddress()[address].id)
		w.finished(2*time.Minute, address)
		w.checkBroadcast(b)
		server.stop()
	})
}

// TestTwitchChatOutage stops the chat server in the middle of a chat. Nobody can
// fetch the rest of the chat after Twitch has deleted the broadcast.
func TestTwitchChatOutage(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(append(quickServer(), "chat: messages")...)
		b := w.twitch.show(twitchBroadcast{id: 2960555530, stream: "318735712228", started: time.Now().Add(-3 * twitchDay), shows: span{8, 22}, messages: 100})
		var since time.Time
		w.setFault(func(rw http.ResponseWriter, _ *http.Request, body string) bool {
			if !isChatRequest(body) || !strings.Contains(body, "cursor") {
				return false
			}
			if since.IsZero() {
				since = time.Now()
			}
			if time.Since(since) > 45*time.Second {
				return false
			}
			http.Error(rw, "busy", http.StatusServiceUnavailable)
			return true
		})
		server := w.startServer()
		w.must(0, "jobs", "add", twitchVideoURL(b.id))
		w.finished(4*time.Minute, twitchVideoURL(b.id))
		if since.IsZero() {
			t.Error("the chat was never out of order")
		}
		w.checkBroadcast(b)
		server.stop()
	})
}

// TestTwitchRestartAfterTheDownload restarts the server when a broadcast is
// downloaded but not archived. Twitch deletes the broadcast meanwhile.
func TestTwitchRestartAfterTheDownload(t *testing.T) {
	for name, stop := range map[string]func(w *world, start func() *process) *process{
		"while the chat is read": stopDuringChat, "during the upload": stopDuringUpload,
	} {
		t.Run(name, func(t *testing.T) {
			journey(t, 8*time.Minute, func(w *world) {
				w.saveKeys(secretKey)
				w.writeConfig(append(quickServer(), "chat: messages")...)
				b := w.twitch.show(twitchBroadcast{id: 2900000001, stream: "318700000001", started: time.Now().Add(-50 * twitchDay), shows: span{0, 20}, messages: 200})
				w.must(0, "jobs", "add", twitchVideoURL(b.id))
				server := stop(w, func() *process { return w.startServer() })
				if server.stop(); !slices.ContainsFunc(w.leftovers(), func(name string) bool { return strings.HasSuffix(name, "/"+b.name()+".mp4") }) {
					t.Fatalf("the video is not on the disk any more: %v", w.leftovers())
				}
				w.checkNoTicket()
				pieces := w.twitch.asked("GET piece")
				w.setFault(func(rw http.ResponseWriter, _ *http.Request, body string) bool {
					if isChatRequest(body) {
						return false // the chat is the only thing that is still needed
					}
					http.Error(rw, "gone", http.StatusNotFound)
					return true
				})
				again := w.startServer()
				w.finished(3*time.Minute, twitchVideoURL(b.id))
				w.checkBroadcast(b)
				if left := w.leftovers(); len(left) > 0 || w.twitch.asked("GET piece") != pieces {
					t.Errorf("on the disk: %v; %d new requests for pieces", left, w.twitch.asked("GET piece")-pieces)
				}
				again.stop()
			})
		})
	}
}

func stopDuringChat(w *world, start func() *process) *process {
	begun, release := make(chan struct{}, 1), make(chan struct{})
	w.t.Cleanup(func() { close(release) })
	first := true
	w.setFault(func(_ http.ResponseWriter, r *http.Request, body string) bool {
		if first && isChatRequest(body) && strings.Contains(body, "cursor") {
			first = false
			begun <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return true
		}
		return false
	})
	server := start()
	await(w.t, begun, server, "the chat")
	return server
}

func stopDuringUpload(w *world, start func() *process) *process {
	held := w.archive.holdUpload()
	server := start()
	w.awaitUpload(held, server)
	return server
}

// checkNoTicket fails the journey when a file that waits on the disk holds the
// ticket of a playlist, which belongs to the visitor.
func (w *world) checkNoTicket() {
	w.t.Helper()
	for _, name := range w.leftovers() {
		if filepath.Ext(name) != ".json" {
			continue
		}
		if content, err := os.ReadFile(filepath.Join(w.workDir(), name)); err != nil || strings.Contains(string(content), twitchTicket) { // #nosec G304 -- the test's own directory
			w.t.Errorf("%s holds the ticket of a playlist, or cannot be read: %v", name, err)
		}
	}
}

// TestTwitchChatLimit answers every request for a chat with "too many requests".
// The channel is still watched, so the stream that begins then is recorded.
func TestTwitchChatLimit(t *testing.T) {
	journey(t, 10*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(append(quickServer(), "chat: messages", "extras_timeout: 5s")...)
		b := w.showBroadcasts(50, 20)[0]
		w.setFault(func(rw http.ResponseWriter, _ *http.Request, body string) bool {
			if !isChatRequest(body) {
				return false
			}
			rw.Header().Set("Retry-After", "2")
			http.Error(rw, "slow down", http.StatusTooManyRequests)
			return true
		})
		w.must(0, "channels", "add", twitchAddress, "--collection", collection, "--interval", "5s")
		server := w.startServer()
		w.finished(3*time.Minute, twitchVideoURL(b.id))
		w.expect("the job", w.showJob(twitchVideoURL(b.id)), "extras_incomplete", "Twitch wanted no more requests for the chat")
		live := w.goLiveOnTwitch(twitchBroadcast{
			id: 2966999999, stream: "321767233244", started: time.Now().Add(-time.Minute), shows: span{10, 40}, hidden: true,
		}, twitchWindow)
		w.standStill(live)
		w.eventually(90*time.Second, "a recording of the new stream", func() error { return w.beingRecorded(1) })
		server.stop()
	})
}

// TestTwitchUnknownChannel adds a channel that does not exist, and watches one that
// is renamed. Nobody would notice otherwise that nothing is archived.
func TestTwitchUnknownChannel(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(append(quickServer(), "telegram:", "  users:", fmt.Sprintf("    - {id: %d, role: admin}", admin))...)
		unknown := func(rw http.ResponseWriter, _ *http.Request, body string) bool {
			if !strings.Contains(body, "FilterableVideoTower_Videos") {
				return false
			}
			_, _ = fmt.Fprint(rw, `[{"data":{"user":{"id":"","videos":null}}}]`) // yt-dlp issue 15450
			return true
		}
		w.setFault(unknown)
		w.expect("channels add", w.must(1, "channels", "add", twitchAddress, "--collection", collection), "Twitch knows no channel with the name in "+twitchAddress)
		w.setFault(nil)
		server := w.startServer("YT2AORG_TELEGRAM_TOKEN=" + botToken)
		w.telegram.say(admin, "/channels add "+twitchAddress+" "+collection+" interval=5s")
		w.eventually(time.Minute, "an answer", func() error {
			_, err := w.telegram.find(admin, "Watching channel twitch-"+twitchLogin)
			return err
		})
		w.setFault(unknown)
		w.eventually(3*time.Minute, "a message about the channel", func() error {
			_, err := w.telegram.find(admin, "Twitch knows no channel with this name. Failed checks in a row: 3")
			return err
		})
		w.expect("channels list", w.must(0, "channels", "list"), "PROBLEM: Twitch knows no channel with this name")
		server.stop()
	})
}
