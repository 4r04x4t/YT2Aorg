//go:build journeys && linux

package journeys

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestServerStoppedDuringUpload is a computer that shuts down, or a service
// that is updated, while a video is on its way to archive.org.
func TestServerStoppedDuringUpload(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) { interruptServer(w, "stopVideo_1", syscall.SIGTERM) })
}

// TestServerKilledDuringUpload is a power failure at the same moment.
func TestServerKilledDuringUpload(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) { interruptServer(w, "killVideo_1", syscall.SIGKILL) })
}

// interruptServer ends the server while the video file is half uploaded and
// starts it again. The user wants the video archived without doing anything.
func interruptServer(w *world, id string, sig syscall.Signal) {
	w.site.publish(video{id: id, title: "Interrupted", files: []string{bigVideo}})
	w.saveKeys(secretKey)
	w.writeConfig(quickServer()...)
	held := w.archive.holdUpload()
	server := w.startServer()
	w.must(0, "jobs", "add", watchURL(id))
	w.awaitUpload(held, server)

	server.signal(sig)
	code := server.wait(30 * time.Second)
	if sig == syscall.SIGTERM && code != 0 {
		w.t.Errorf("exit code %d after SIGTERM", code)
	}
	w.t.Logf("after %s: exit code %d, jobs %+v, item has %v, disk has %v", sig, code, w.jobs(),
		w.archive.stored("youtube-"+id), w.leftovers())
	if slices.Contains(w.archive.stored("youtube-"+id), id+".mp4") {
		w.t.Fatal("the upload was not interrupted")
	}

	restarted := w.startServer()
	settled := w.waitForJob(2*time.Minute, "done", "blocked", "failed", "skipped")
	details := w.must(0, "jobs", "show", settled.id)
	w.t.Logf("after the restart: %s\nitem has %v, disk has %v", details, w.archive.stored("youtube-"+id), w.leftovers())
	complete := func() error { return w.itemError("youtube-"+id, id) }
	missing := w.archived(settled, complete)
	if missing != nil {
		w.t.Errorf("the server did not finish the interrupted upload by itself: %v", missing)
	}
	// Whoever does not trust that and retries the finished job breaks nothing.
	uploads := w.archive.count("PUT")
	w.must(0, "jobs", "retry", settled.id)
	if err := w.archived(w.waitForJob(2*time.Minute, "done", "blocked", "failed", "skipped"), complete); err != nil {
		w.t.Errorf("after `jobs retry`: %v", err)
	}
	if again := w.archive.count("PUT") - uploads; again != 0 {
		w.t.Errorf("`jobs retry` of a finished job sent %d files again", again)
	}
	if sig == syscall.SIGKILL {
		w.cleanedUp(restarted.out.String())
	}
	restarted.stop()
}

// cleanedUp checks that a new run removed what a killed one had left, and that
// it said so.
func (w *world) cleanedUp(printed string) {
	w.t.Helper()
	if left := w.leftovers(); len(left) > 0 {
		w.t.Errorf("the files of a run that was killed stay on the disk: %s", strings.Join(left, ", "))
	}
	w.expect("what the next run says about them", printed, "removed", filepath.Join(w.workDir(), "yt2aorg-"))
}

// TestServerKilledDuringDownload loses power before anything was uploaded.
// Then the job simply starts again.
func TestServerKilledDuringDownload(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		const id = "killVideo_2"
		w.site.publish(video{id: id, title: "Interrupted download"})
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		started, proceed := make(chan struct{}, 10), make(chan struct{})
		w.site.mu.Lock()
		w.site.onMedia = func(string) {
			started <- struct{}{}
			<-proceed
		}
		w.site.mu.Unlock()
		server := w.startServer()
		w.must(0, "jobs", "add", watchURL(id))
		select {
		case <-started:
		case <-time.After(time.Minute):
			t.Fatalf("no download began:\n%s", server.out)
		}
		server.signal(syscall.SIGKILL)
		server.wait(30 * time.Second)
		close(proceed)

		restarted := w.startServer()
		w.waitForJob(2*time.Minute, "done")
		checkItem(w, "youtube-"+id, id)
		w.cleanedUp(restarted.out.String())
		restarted.stop()
	})
}

// TestArchiveBesideTheServer runs `yt2aorg archive` while the server uploads a
// video from the same work directory. The new run must not take the server's
// files for leftovers.
func TestArchiveBesideTheServer(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		const id, other = "besideVid_1", "besideVid_2"
		w.site.publish(video{id: id, title: "In the queue", files: []string{bigVideo}}, video{id: other, title: "By hand"})
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		held := w.archive.holdUpload()
		server := w.startServer()
		w.must(0, "jobs", "add", watchURL(id))
		w.awaitUpload(held, server)

		before := w.leftovers()
		w.expect("archive", w.must(0, "archive", watchURL(other)), "1 done")
		if after := w.leftovers(); !slices.Equal(before, after) {
			t.Errorf("the server's files were %v and are now %v", before, after)
		}
		close(held.release)
		w.waitForJob(2*time.Minute, "done")
		checkItem(w, "youtube-"+id, id)
		checkItem(w, "youtube-"+other, other)
		if downloads := w.site.count("GET media " + id); downloads != 1 {
			t.Errorf("the server downloaded its video %d times", downloads)
		}
		server.stop()
		if left := w.leftovers(); len(left) > 0 {
			t.Errorf("files stay on the disk: %v", left)
		}
	})
}

// awaitUpload waits until half of the video file is on archive.org.
func (w *world) awaitUpload(held *heldUpload, program *process) {
	w.t.Helper()
	select {
	case <-held.arrived:
	case <-program.ended:
		w.t.Fatalf("%s ended before the upload:\n%s", program.name, program.out)
	case <-time.After(2 * time.Minute):
		w.t.Fatalf("no upload began:\n%s", program.out)
	}
}

// TestServerStoppedDuringVerification restarts the server after the upload,
// while archive.org has not listed the files yet. That takes minutes in real
// life, so it is the most likely moment for a restart.
func TestServerStoppedDuringVerification(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		const id = "waitVideo_1"
		w.site.publish(video{id: id, title: "Uploaded, not listed"})
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		w.archive.listDelay, w.archive.searchDelay = 20*time.Second, time.Hour
		server := w.startServer()
		w.must(0, "jobs", "add", watchURL(id))
		w.waitForJob(time.Minute, "verifying")
		server.stop()

		restarted := w.startServer()
		settled := w.waitForJob(3*time.Minute, "done", "blocked", "failed", "skipped")
		uploads, downloads := w.archive.count(id+".mp4 -> 200"), w.site.count("GET media "+id+" "+videoOnly)
		missing := w.archived(settled, func() error { return w.itemError("youtube-"+id, id) })
		if missing != nil || uploads != 1 || downloads != 1 {
			t.Errorf("%d downloads and %d uploads, want one each; %v", downloads, uploads, missing)
		}
		restarted.stop()
	})
}

// TestArchiveInterrupted presses Ctrl+C, or loses power, during `yt2aorg
// archive` and follows the program's own advice afterwards.
func TestArchiveInterrupted(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig("rate_limit: {sleep_requests: 0s, sleep_min: 0s, sleep_max: 0s}")
		for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGKILL} {
			id := fmt.Sprintf("signalVid%02d", int(sig))
			w.site.publish(video{id: id, title: "Interrupted", files: []string{bigVideo}})
			held := w.archive.holdUpload()
			program := w.start(nil, "archive", watchURL(id))
			w.awaitUpload(held, program)
			program.signal(sig)
			code := program.wait(30 * time.Second)
			w.t.Logf("after %s: exit code %d, disk has %v\n%s", sig, code, w.leftovers(), program.out)
			if sig == syscall.SIGINT {
				checkCtrlC(w, program)
			}

			again := w.must(3, "archive", watchURL(id))
			if sig == syscall.SIGKILL {
				w.cleanedUp(again)
			}
			w.expect("the same command again", again, "1 blocked", "--fill-incomplete")
			w.expect("the advice", w.must(0, "archive", "--fill-incomplete", watchURL(id)), "1 done")
			checkItem(w, "youtube-"+id, id)
		}
	})
}

func checkCtrlC(w *world, program *process) {
	w.t.Helper()
	if left := w.leftovers(); len(left) > 0 {
		w.t.Errorf("files stay on the disk after Ctrl+C: %v", left)
	}
	text := program.out.String()
	w.expect("the last words after Ctrl+C", text, "stopped    youtube-signalVid", "does not hold the video yet",
		"https://archive.org/details/youtube-signalVid", "run the same command again with --fill-incomplete", "Stopped.")
	if strings.Contains(text, "context canceled") {
		w.t.Errorf("the program prints an internal error text:\n%s", text)
	}
}
