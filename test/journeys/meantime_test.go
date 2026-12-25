//go:build journeys && linux

package journeys

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestVideoClosedBeforeItsDownload publishes a video whose first media links do not
// work. When the program reads the page once more, the video is for members only. What
// is on archive.org cannot be taken back, so it must not get there.
func TestVideoClosedBeforeItsDownload(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		const byHand, queued = "closedVid_1", "closedVid_2"
		closing := map[string]*sync.Once{byHand: {}, queued: {}}
		for id := range closing {
			w.site.publish(video{id: id, title: "Public for now", files: []string{"gone.mp4"}})
		}
		w.site.mu.Lock()
		w.site.onMedia = func(id string) {
			closing[id].Do(func() {
				w.site.mu.Lock()
				defer w.site.mu.Unlock()
				w.site.videos[id].files, w.site.videos[id].availability = []string{videoOnly, audioOnly}, "subscriber_only"
			})
		}
		w.site.mu.Unlock()
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		w.expect("archive", w.must(0, "archive", watchURL(byHand)), "0 done", "1 skipped", "members-only")
		server := w.startServer()
		w.must(0, "jobs", "add", watchURL(queued))
		w.waitForJob(2*time.Minute, "skipped")
		server.stop()
		if stored := w.archive.identifiers(); len(stored) != 0 {
			t.Errorf("archive.org has %v", stored)
		}
	})
}

// TestSameVideoByHandAndByTheServer archives a video by hand. While its download takes
// long, the server gets the same video, and then the other way round. archive.org lists
// a new item late, so neither can see there what the other one sends.
func TestSameVideoByHandAndByTheServer(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		const byHand, byServer = "sameVideo_1", "sameVideo_2"
		w.site.publish(video{id: byHand, title: "Twice"}, video{id: byServer, title: "Twice as well"})
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		w.archive.listDelay = 6 * time.Second
		begun, proceed := make(chan struct{}, 9), make(chan struct{}, 9)
		var held atomic.Bool
		w.site.mu.Lock()
		w.site.onMedia = func(string) {
			if held.CompareAndSwap(false, true) {
				begun <- struct{}{}
				<-proceed
			}
		}
		w.site.mu.Unlock()
		hand := w.start(nil, "archive", watchURL(byHand))
		<-begun
		server := w.startServer()
		w.must(0, "jobs", "add", watchURL(byHand))
		w.eventually(time.Minute, "the job waits", func() error {
			return contains(w.must(0, "jobs", "show", w.jobs()[0].id), "another yt2aorg command", "State: queued")
		})
		proceed <- struct{}{}
		if code := hand.wait(2 * time.Minute); code != 0 {
			t.Errorf("archive ended with %d", code)
		}
		w.waitForJob(3*time.Minute, "skipped")

		held.Store(false)
		w.must(0, "jobs", "add", watchURL(byServer))
		<-begun
		w.expect("archive", w.must(0, "archive", watchURL(byServer)), "of the queue is archiving this video already", "1 skipped")
		proceed <- struct{}{}
		w.eventually(2*time.Minute, "both jobs", func() error { return contains(w.must(0, "jobs", "list"), "done: 1", "waiting: 0") })
		server.stop()
		for _, id := range []string{byHand, byServer} {
			checkItem(w, "youtube-"+id, id)
			if n := w.archive.count("PUT youtube-" + id + "/" + id + ".info.json"); n != 1 {
				t.Errorf("%s was sent %d times", id, n)
			}
		}
	})
}

// TestFullDiskHoldsTheQueue fills the disk with something else. No job may use up its
// attempts, the site is left alone, and everything goes on when there is room again.
func TestFullDiskHoldsTheQueue(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		ids := []string{"fullDisk__1", "fullDisk__2", "fullDisk__3"}
		for _, id := range ids {
			w.site.publish(video{id: id, title: "Waits for room"})
		}
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		w.resizeHome("1300m")
		ballast := filepath.Join(w.home, "holiday-pictures.zip")
		if err := os.WriteFile(ballast, make([]byte, freeSpace(t, w.home)-900_000_000), 0o600); err != nil {
			t.Fatal(err)
		}
		server := w.startServer() // the server says what is wrong instead of not starting
		w.expect("the start", server.out.String(), "WARNING work directory", "more than 1.0 GB is needed")
		w.must(0, "jobs", "add", watchURL(ids[0]), watchURL(ids[1]), watchURL(ids[2]))
		w.eventually(time.Minute, "a hold", func() error { return contains(w.must(0, "jobs", "list"), "The video queue is on hold") })
		pages := w.site.count("GET metadata")
		time.Sleep(65 * time.Second) // one more try
		w.expect("jobs list", w.must(0, "jobs", "list"), "waiting: 3, blocked: 0, done: 0, failed: 0", "free up disk space")
		if asked := w.site.count("GET metadata") - pages; asked != 0 {
			t.Errorf("the site was asked %d times although no video fits", asked)
		}
		if err := os.Remove(ballast); err != nil {
			t.Fatal(err)
		}
		w.eventually(3*time.Minute, "three finished jobs", func() error {
			return contains(w.must(0, "jobs", "list"), "waiting: 0, blocked: 0, done: 3")
		})
		for _, id := range ids {
			checkItem(w, "youtube-"+id, id)
		}
		server.stop()
	})
}

// TestCutOffRecordingIsNotArchived cancels a recording after its first part. The part
// must not count as the archived stream, and its job can complete it.
func TestCutOffRecordingIsNotArchived(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		const id = "partStream1"
		server, stream := w.recordStream(id)
		server.stop()                                            // hands over what was recorded so far
		w.writeConfig(append(quickServer(), "max_work: 1GB")...) // the disk of a journey is small
		server = w.startServer()
		w.eventually(time.Minute, "the first part", func() error {
			if len(w.archive.stored("youtube-"+id)) == 0 {
				return fmt.Errorf("nothing yet")
			}
			return nil
		})
		cut := w.jobs()[0]
		w.must(0, "jobs", "cancel", cut.id)
		w.waitForJob(time.Minute, "cancelled")
		stream.end()
		w.expect("jobs add", w.must(0, "jobs", "add", watchURL(id)), "only a part of", "yt2aorg jobs retry "+cut.id)
		w.expect("archive", w.must(3, "archive", watchURL(id)), "only a part of the video", "1 blocked")
		w.must(0, "jobs", "retry", cut.id)
		w.streamArchived(id)
		server.stop()
	})
}

// TestTelegramChannelThatIsTooLarge sends a channel with more videos than the bot takes
// from one link. The command in its answer must archive all of them, also those that
// are too old for the feed.
func TestTelegramChannelThatIsTooLarge(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		var ids []string
		for i := range 6 {
			id := fmt.Sprintf("largeChan_%d", i)
			ids = append(ids, id)
			w.site.publish(video{id: id, title: fmt.Sprintf("Video %d", i), published: time.Now().Add(-time.Duration(i+1) * 24 * time.Hour)})
		}
		w.site.openChannel("@journeys", ids...)
		w.saveKeys(secretKey)
		w.writeConfig(append(quickServer(), "telegram:", "  max_entries_per_link: 3", "  users:",
			fmt.Sprintf("    - {id: %d, role: admin}", admin))...)

		// The plan reads one page only.
		plan := w.must(0, "archive", "--dry-run", "@journeys")
		w.expect("the plan", plan, "6 planned", "largeChan_5  Video 5", "5 videos were planned from the listing", "--plan-details")
		if pages := w.site.count("GET metadata"); pages != 1 {
			t.Errorf("the plan read %d pages", pages)
		}

		server := w.startServer("YT2AORG_TELEGRAM_TOKEN=" + botToken)
		w.telegram.say(admin, "https://"+youtubeHost+"/@journeys")
		var command string
		w.eventually(time.Minute, "the refusal", func() error {
			answer, err := w.telegram.find(admin, "at most 3 are allowed")
			for line := range strings.Lines(answer.text) {
				if strings.HasPrefix(line, "/channels add ") {
					command = strings.TrimSpace(line)
				}
			}
			return err
		})
		w.telegram.say(admin, command)
		w.eventually(5*time.Minute, "all videos on archive.org", func() error {
			return contains(w.must(0, "jobs", "list"), "waiting: 0, blocked: 0, done: 6")
		})
		for _, id := range ids {
			checkItem(w, "youtube-"+id, id)
		}
		server.stop()
	})
}
