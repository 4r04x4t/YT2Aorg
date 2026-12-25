//go:build journeys && linux

package journeys

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestDownloadOfAnotherQueueIsLeftAlone: two job lists of one user keep their downloads on
// the same big disk. Twitch deletes the broadcast while the one is uploading it.
func TestDownloadOfAnotherQueueIsLeftAlone(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		big := filepath.Join(w.home, "bigdisk")
		settings := append(quickServer(), "work_dir: "+big)
		w.writeConfig(settings...)
		b := w.showBroadcasts(0, 50)[0]
		w.must(0, "jobs", "add", twitchVideoURL(b.id))
		held := w.archive.holdUpload()
		server := w.startServer()
		w.awaitUpload(held, server)

		other := filepath.Join(w.home, "other")
		if err := os.Mkdir(other, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(other, "config.yaml"), []byte(strings.Join(settings, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		w.site.publish(video{id: "otherVid001", title: "Another list"})
		if run := w.runWith([]string{"YT2AORG_HOME=" + other}, "jobs", "run", watchURL("otherVid001")); run.code != 0 {
			t.Errorf("the other list: %d, %s", run.code, run.output)
		}

		server.signal(syscall.SIGKILL)
		server.wait(20 * time.Second)
		w.twitch.change(func() { b.hidden = true })
		server = w.startServer()
		w.waitForJob(2*time.Minute, "done")
		server.stop()
		w.checkBroadcast(b)
	})
}

// TestDownloadSurvivesACrashLoop: the server dies again and again during the upload of a
// broadcast that Twitch does not have any more.
func TestDownloadSurvivesACrashLoop(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		b := w.showBroadcasts(0, 50)[0]
		w.must(0, "jobs", "add", twitchVideoURL(b.id))
		for range 5 {
			held := w.archive.holdUpload()
			server := w.startServer()
			w.awaitUpload(held, server)
			w.twitch.change(func() { b.hidden = true })
			server.signal(syscall.SIGKILL)
			server.wait(20 * time.Second)
		}
		w.expect("jobs show", w.must(0, "jobs", "show", w.jobs()[0].id), "The downloaded video is on this server", w.workDir())
		server := w.startServer()
		w.waitForJob(2*time.Minute, "done")
		w.eventually(time.Minute, "an empty work directory", func() error {
			if left := w.leftovers(); len(left) > 0 {
				return fmt.Errorf("still there: %q", left)
			}
			return nil
		})
		server.stop()
		w.checkBroadcast(b)
	})
}

// TestAdviceAfterABotCheck follows the last lines of a run that met a bot check: the links
// go to the server, which waits by itself. Nobody asks the site again before that.
func TestAdviceAfterABotCheck(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		const first, second, third = "botCheck__1", "botCheck__2", "botCheck__3"
		w.site.publish(video{id: first, title: "Before"}, video{id: second, title: "Checked", problem: robot}, video{id: third, title: "After"})
		w.saveKeys(secretKey)
		w.writeConfig(append(quickServer(), "telegram:", "  users:", "    - {id: 4001, role: admin}")...)
		addresses := []string{watchURL(first), watchURL(second), watchURL(third)}
		out := w.must(3, append([]string{"archive", "--collection", "journeys_collection"}, addresses...)...)
		w.expect("archive", out, "1 done", "yt2aorg jobs add", "yt2aorg serve")

		out = w.must(0, append([]string{"jobs", "add", "--collection", "journeys_collection"}, addresses...)...)
		w.expect("jobs add", out, "Queued 2 job(s).", "Already on archive.org", "Paused until", "all jobs of youtube.com",
			"yt2aorg sessions add cookies.txt --site youtube.com")

		server := w.startServer("YT2AORG_TELEGRAM_TOKEN=" + botToken)
		before := len(w.site.history())
		const fourth = "botCheck__4"
		w.site.publish(video{id: fourth, title: "Sent to the bot"})
		w.telegram.say(admin, watchURL(fourth))
		w.eventually(time.Minute, "the answer of the bot", func() error {
			_, err := w.telegram.find(admin, "youtube.com asked for a bot check")
			return err
		})
		preview, _ := w.telegram.find(admin, "youtube.com asked for a bot check")
		w.pressArchive(admin, preview)
		w.eventually(time.Minute, "the job of the bot", func() error { return contains(w.must(0, "jobs", "list"), watchURL(fourth)) })
		w.telegram.say(admin, "https://www.youtube.com/@somebody")
		w.eventually(time.Minute, "the refusal of a channel", func() error {
			_, err := w.telegram.find(admin, "A channel or list cannot be read until then")
			return err
		})
		if asked := w.site.history()[before:]; len(asked) > 0 {
			t.Errorf("the site was asked during the pause:\n%s", strings.Join(asked, "\n"))
		}
		server.stop()
		if stored := w.archive.identifiers(); !slices.Equal(stored, []string{"youtube-" + first}) {
			t.Errorf("archive.org has %q", stored)
		}
	})
}

// TestCollectionThatIsRefused watches nothing but a list with a mistyped collection. Only
// one video may be downloaded for nothing, and one command repairs all jobs.
func TestCollectionThatIsRefused(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		var addresses []string
		for _, id := range []string{"wrongColl_1", "wrongColl_2", "wrongColl_3"} {
			w.site.publish(video{id: id, title: "In the wrong place"})
			addresses = append(addresses, watchURL(id))
		}
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		w.must(0, append([]string{"jobs", "add", "--collection", "elirt_gyujtemeny"}, addresses...)...)
		server := w.startServer()
		const command = "yt2aorg jobs change-collection elirt_gyujtemeny opensource_movies"
		w.eventually(2*time.Minute, "one blocked job and two that wait", func() error {
			return contains(w.must(0, "jobs", "list"), "waiting: 2, blocked: 1", "are not downloaded", command)
		})
		if n := w.archive.count("AccessDenied"); n > 1 {
			t.Errorf("archive.org refused %d videos", n)
		}
		w.expect("the command", w.must(0, "jobs", "change-collection", "elirt_gyujtemeny", "journeys_collection"), "3 jobs now have the collection journeys_collection")
		w.eventually(3*time.Minute, "all of them", func() error { return contains(w.must(0, "jobs", "list"), "done: 3") })
		server.stop()
	})
}
