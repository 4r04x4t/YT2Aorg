//go:build journeys && linux

package journeys

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// refuse makes the spam check refuse the uploads to an item, or take them again.
func (a *archive) refuse(id string, refused bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.spam = map[string]bool{id: refused}
}

// jobOf returns the only job for a video.
func (w *world) jobOf(id string) string {
	w.t.Helper()
	found := jobLine.FindAllStringSubmatch(w.must(0, "jobs", "list", "--query", id), -1)
	if len(found) != 1 {
		w.t.Fatalf("%d jobs for %s", len(found), id)
	}
	return found[0][1]
}

// awaitJob waits until `jobs show` of the job for a video holds all parts.
func (w *world) awaitJob(limit time.Duration, id string, parts ...string) {
	w.t.Helper()
	job := w.jobOf(id)
	w.eventually(limit, "job for "+id, func() error { return contains(w.must(0, "jobs", "show", job), parts...) })
}

// footage counts the recorded files on the disk.
func (w *world) footage() (count int) {
	_ = filepath.WalkDir(w.workDir(), func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.HasSuffix(path, ".mkv") {
			count++
		}
		return nil
	})
	return count
}

// TestStreamsAreRecordedWhileUploadsAreHeld has archive.org take an upload for spam while
// one stream is recorded and before another one begins. Both are recorded to their end, also
// when the server is killed and started again, and nothing is sent. After the owner's retry
// both are complete on archive.org, and no file was sent twice.
func TestStreamsAreRecordedWhileUploadsAreHeld(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		const spam, first, second = "refusedVid1", "liveHeld_01", "liveHeld_02"
		w.archive.refuse("youtube-"+spam, true)
		w.site.publish(video{id: spam, title: "Taken for spam"})
		w.saveKeys(secretKey)
		w.writeConfig(append(quickServer(), "threads: {live: 2}")...)
		server := w.startServer()
		recorded := func(id string) *liveStream {
			stream := w.site.goLive(id, "Live now")
			stream.pause()
			w.must(0, "jobs", "add", watchURL(id))
			w.eventually(time.Minute, "a recording of "+id, func() error {
				return contains(joinLines(w.site.history()), "/live/"+id+"/")
			})
			return stream
		}
		streams := []*liveStream{recorded(first)}
		w.must(0, "jobs", "add", watchURL(spam))
		w.awaitJob(2*time.Minute, spam, "State: blocked", "archive_spam")
		streams = append(streams, recorded(second))
		w.expect("the list", w.must(0, "jobs", "list"), "Nothing is sent to archive.org now", "yt2aorg jobs retry "+w.jobOf(spam))
		time.Sleep(3 * time.Second)
		server.signal(syscall.SIGKILL)
		server.wait(30 * time.Second)

		server = w.startServer()
		for _, stream := range streams {
			stream.resume()
		}
		for _, id := range []string{first, second} {
			w.awaitJob(3*time.Minute, id, "State: queued", "uploads_held")
		}
		server.stop()
		server = w.startServer()
		time.Sleep(3 * time.Second)
		if n := w.archive.count("PUT "); n != 1 {
			t.Fatalf("%d uploads, want only the refused one:\n%s", n, joinLines(w.archive.history()))
		}
		files := w.footage()
		if files < 2 {
			t.Fatalf("%d recorded files on the disk", files)
		}
		w.expect("the list", w.must(0, "jobs", "list"), fmt.Sprintf("on the disk: %d,", files), "(streams: 2)")

		w.archive.refuse("youtube-"+spam, false)
		w.must(0, "jobs", "retry", w.jobOf(spam))
		for _, id := range []string{first, second, spam} {
			w.awaitJob(3*time.Minute, id, "State: done")
		}
		for _, id := range []string{first, second} {
			if err := w.recordingError("youtube-" + id); err != nil {
				t.Errorf("%s: %v", id, err)
			}
			w.sentOnce("youtube-" + id)
		}
		if n := w.footage(); n != 0 {
			t.Errorf("%d recorded files are left on the disk", n)
		}
		server.stop()
	})
}

// sentOnce fails when a file of the item was sent more than once.
func (w *world) sentOnce(item string) {
	w.t.Helper()
	for _, name := range w.archive.stored(item) {
		if n := w.archive.count("PUT " + item + "/" + name + " -> 200"); n > 1 {
			w.t.Errorf("%s was sent %d times", name, n)
		}
	}
}

// TestTheRefusedStreamKeepsItsRecording has archive.org take the recording itself for spam.
// It stays on the disk, a restart does not send it again, and the owner's retry does.
func TestTheRefusedStreamKeepsItsRecording(t *testing.T) {
	journey(t, 8*time.Minute, func(w *world) {
		const id = "liveSpam_01"
		w.archive.refuse("youtube-"+id, true)
		server, stream := w.recordStream(id)
		stream.resume()
		w.awaitJob(3*time.Minute, id, "State: blocked", "archive_spam", "appears to be spam")
		server.stop()
		server = w.startServer()
		time.Sleep(3 * time.Second)
		if n := w.archive.count("PUT "); n != 1 {
			t.Fatalf("%d uploads, want only the refused one:\n%s", n, joinLines(w.archive.history()))
		}
		if w.footage() == 0 {
			t.Fatal("the recording is gone")
		}
		w.archive.refuse("youtube-"+id, false)
		w.must(0, "jobs", "retry", w.jobOf(id))
		w.streamArchived(id)
		w.sentOnce("youtube-" + id)
		server.stop()
	})
}
