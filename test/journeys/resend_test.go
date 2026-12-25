//go:build journeys && linux

package journeys

import (
	"fmt"
	"slices"
	"syscall"
	"testing"
	"time"
)

// uploadsOf counts how often archive.org took a file of a video.
func (a *archive) uploadsOf(id string) int { return a.count("PUT youtube-" + id + "/") }

// TestServerKilledBeforeTheAnswer loses power when archive.org has the whole video and
// has not said so yet. The video must not be sent a second time.
func TestServerKilledBeforeTheAnswer(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		const id = "answerVid_1"
		w.site.publish(video{id: id, title: "No answer"})
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		held := w.archive.holdAnswer()
		w.archive.listDelay = 20 * time.Second
		server := w.startServer()
		w.must(0, "jobs", "add", watchURL(id))
		w.awaitUpload(held, server)
		server.signal(syscall.SIGKILL)
		server.wait(30 * time.Second)

		restarted := w.startServer()
		settled := w.waitForJob(3*time.Minute, "done", "blocked", "failed", "skipped")
		if err := w.archived(settled, func() error { return w.itemError("youtube-"+id, id) }); err != nil {
			t.Error(err)
		}
		if n := w.archive.count(id + ".mp4 -> 200"); n != 1 {
			t.Errorf("the video was sent %d times", n)
		}
		restarted.stop()
	})
}

// TestArchiveAgainBeforeTheListing ends `yt2aorg archive` while archive.org has not
// listed the upload yet, which can take hours, and runs it again. It must say so and
// send nothing, and so must a job for the same video, until the user wants it.
func TestArchiveAgainBeforeTheListing(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		const id, item = "unlistVid_1", "youtube-unlistVid_1"
		w.site.publish(video{id: id, title: "Not listed"})
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		w.archive.listDelay, w.archive.searchDelay = time.Hour, time.Hour
		program := w.start(nil, "archive", watchURL(id))
		w.eventually(2*time.Minute, "the upload", func() error {
			if w.archive.count(id+".mp4 -> 200") == 0 {
				return fmt.Errorf("the video is not on archive.org yet: %s", program.out)
			}
			return nil
		})
		program.signal(syscall.SIGKILL)
		program.wait(30 * time.Second)
		sent := w.archive.uploadsOf(id)

		for _, args := range [][]string{{"archive", watchURL(id)}, {"archive", "--fill-incomplete", watchURL(id)}} {
			again := w.run(args...)
			if n := w.archive.uploadsOf(id) - sent; n != 0 || again.code != 3 {
				t.Fatalf("%v: exit code %d, %d files sent again\n%s", args, again.code, n, again.output)
			}
			w.expect("what it says", again.output, "1 blocked", "does not list it yet", "yt2aorg jobs retry "+item)
		}

		server := w.startServer()
		w.must(0, "jobs", "add", watchURL(id))
		w.eventually(time.Minute, "the job waits", func() error {
			return contains(w.must(0, "jobs", "show", w.jobs()[0].id), "State: queued", "upload_pending")
		})
		w.must(0, "jobs", "cancel", w.jobs()[0].id)
		server.stop()
		if n := w.archive.uploadsOf(id) - sent; n != 0 {
			t.Fatalf("the server sent %d files again", n)
		}

		// The upload is lost, and the user wants it sent.
		w.archive.mu.Lock()
		delete(w.archive.items, item)
		w.archive.listDelay = 0
		w.archive.mu.Unlock()
		w.expect("the retry", w.must(0, "jobs", "retry", item), item)
		w.expect("archive", w.must(0, "archive", watchURL(id)), "1 done")
		checkItem(w, item, id)
		if left := w.leftovers(); !slices.Equal(left, nil) {
			t.Errorf("left on the disk: %v", left)
		}
	})
}
