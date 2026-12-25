//go:build journeys && linux

package journeys

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// TestWrongKeys archives a list with keys that archive.org does not accept.
// Downloading videos that cannot be uploaded helps nobody.
func TestWrongKeys(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		ids := []string{"keysVideo_1", "keysVideo_2", "keysVideo_3"}
		args := []string{"archive", "--collection", collection}
		for _, id := range ids {
			w.site.publish(video{id: id, title: "Keys " + id})
			args = append(args, watchURL(id))
		}
		w.writeConfig(quickServer()...)
		w.saveKeys("wrong-secret-key")

		w.expect("check with wrong keys", w.must(3, "check"), "[FAIL] Internet Archive keys", "rejected", "yt2aorg setup")
		report := w.must(3, args...)
		w.expect("the report", report, "rejected", "keys", "3 blocked")
		if n := w.site.count("media"); n > 0 {
			t.Errorf("%d media requests for videos that cannot be uploaded", n)
		}
		t.Log(report)

		// archive.org may answer the check with an outage. Then the first
		// upload tells, and one download is the price.
		w.archive.mu.Lock()
		w.archive.authAnswer = `{"error":"internal error, please try again later"}`
		w.archive.mu.Unlock()
		report = w.must(3, args...)
		w.expect("the report without a key check", report, "rejected", "keys")
		if n := w.site.count("GET media keysVideo_2") + w.site.count("GET media keysVideo_3"); n > 0 {
			t.Errorf("%d more media requests after the keys were rejected", n)
		}
		if strings.Contains(report, "wrong-secret-key") {
			t.Error("the report shows the secret key")
		}
		t.Log(report)

		// The same through the queue. The job may wait or need a retry, but it
		// says why and downloads nothing.
		w.archive.mu.Lock()
		w.archive.authAnswer = ""
		w.archive.mu.Unlock()
		downloads := w.site.count("GET media")
		server := w.startServer()
		w.must(0, "jobs", "add", watchURL(ids[0]))
		stopped, show := w.jobStoppedByKeys()
		time.Sleep(3 * time.Second)
		if w.site.count("GET media") != downloads {
			t.Error("the queue downloaded a video that cannot be uploaded")
		}
		w.expect("jobs show", show, "Error kind: archive_keys", "yt2aorg setup")
		w.saveKeys(secretKey)
		server.stop()
		server = w.startServer()
		if stopped.state == "blocked" {
			w.must(0, "jobs", "retry", stopped.id)
		}
		w.waitForJob(time.Minute, "done")
		checkItem(w, "youtube-"+ids[0], ids[0])
		server.stop()
	})
}

// jobStoppedByKeys waits until the only job says that the keys were rejected.
func (w *world) jobStoppedByKeys() (stopped job, show string) {
	w.t.Helper()
	w.eventually(time.Minute, "a job that tells about the keys", func() error {
		stopped = w.waitForJob(time.Minute, "queued", "leased", "blocked")
		show = w.must(0, "jobs", "show", stopped.id)
		if text := line(show, "Error:"); !strings.Contains(text, "keys") || stopped.state == "leased" {
			return errors.New(show)
		}
		return nil
	})
	return stopped, show
}
