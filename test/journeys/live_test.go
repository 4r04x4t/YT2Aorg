//go:build journeys && linux

package journeys

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestLiveStream queues a stream that has been running for a while. The whole
// stream must be on archive.org soon after it ended.
func TestLiveStream(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		const id = "liveVideo_1"
		server, stream := w.recordStream(id)
		// The streamer finds a better title while the stream runs.
		w.site.rename(id, "The whole evening")
		stream.resume()
		w.streamArchived(id)
		server.stop()
	})
}

// TestLiveStreamAfterRestart restarts the server while it records. The stream
// goes on after the restart.
func TestLiveStreamAfterRestart(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		const id = "liveVideo_2"
		server, stream := w.recordStream(id)
		server.stop()
		before := w.site.count("/live/" + id + "/")
		restarted := w.startServer()
		w.eventually(time.Minute, "a recording after the restart", func() error {
			if w.site.count("/live/"+id+"/") == before {
				return fmt.Errorf("still %d requests", before)
			}
			return nil
		})
		stream.resume()
		w.streamArchived(id)
		restarted.stop()
	})
}

// TestLiveStreamOverAfterRestart is like TestLiveStreamAfterRestart, but the
// stream ends while the server is off. The site then has the finished video.
func TestLiveStreamOverAfterRestart(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		const id = "liveVideo_3"
		server, stream := w.recordStream(id)
		server.stop()
		stream.end()
		restarted := w.startServer()
		w.streamArchived(id)
		restarted.stop()
	})
}

// recordStream starts the server and queues a stream. When it returns, the
// server is recording and the stream pauses after about a third.
func (w *world) recordStream(id string) (*process, *liveStream) {
	w.t.Helper()
	w.saveKeys(secretKey)
	w.writeConfig(quickServer()...)
	server := w.startServer()
	stream := w.site.goLive(id, "Live now")
	stream.pause()
	w.expect("jobs add", w.must(0, "jobs", "add", watchURL(id)), "Live stream: job")
	w.eventually(time.Minute, "a recording", func() error {
		if err := contains(joinLines(w.site.history()), "/live/"+id+"/"); err != nil {
			return fmt.Errorf("%w\n%s", err, w.must(0, "jobs", "show", w.jobs()[0].id))
		}
		return nil
	})
	time.Sleep(3 * time.Second)
	return server, stream
}

// streamArchived waits until the only job has ended, and fails when anything of
// the stream is missing.
func (w *world) streamArchived(id string) {
	w.t.Helper()
	settled := w.waitForJob(4*time.Minute, "done", "blocked", "failed", "skipped")
	show := w.must(0, "jobs", "show", settled.id)
	w.t.Logf("%s\nitem has %v", show, w.archive.stored("youtube-"+id))
	if err := w.archived(settled, func() error { return w.recordingError("youtube-" + id) }); err != nil {
		w.t.Errorf("%v: %s", err, line(show, "Error: "))
	}
}

func joinLines(lines []string) string { return strings.Join(lines, "\n") }
