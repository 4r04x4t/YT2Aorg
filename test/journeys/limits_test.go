//go:build journeys && linux

package journeys

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func freeSpace(t *testing.T, dir string) int64 {
	t.Helper()
	var stat unix.Statfs_t
	if err := unix.Statfs(dir, &stat); err != nil {
		t.Fatal(err)
	}
	return int64(stat.Bavail) * stat.Bsize // #nosec G115 -- a small disk
}

// TestDiskTooSmall wants to archive a video that is larger than the free
// space, first with a size that the site announces and then without.
func TestDiskTooSmall(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		const known, unknown = "largeVideo1", "largeVideo2"
		w.site.publish(
			video{id: known, title: "Large", files: []string{bigVideo}, size: 3_000_000_000},
			video{id: unknown, title: "Large without a size", files: []string{bigVideo}, size: -1},
		)
		w.saveKeys(secretKey)
		w.resizeHome("1300m")
		w.writeConfig(quickServer()...)
		// 1 GB stays in reserve, so this file leaves room for 3 MB.
		ballast := filepath.Join(w.home, "holiday-pictures.zip")
		if err := os.WriteFile(ballast, make([]byte, freeSpace(t, w.home)-1_003_000_000), 0o600); err != nil {
			t.Fatal(err)
		}

		report := w.must(3, "archive", watchURL(known))
		w.expect("a large video", report, "not enough free disk space", "free up disk space")
		if w.site.count("media") > 0 {
			t.Error("the video was downloaded although it cannot fit")
		}
		t.Log(report)
		report = w.must(3, "archive", watchURL(unknown))
		w.expect("a large video of unknown size", report, "1 blocked", "free up disk space")
		t.Log(report)

		server := w.startServer()
		w.must(0, "jobs", "add", watchURL(unknown))
		blocked := w.waitForJob(time.Minute, "blocked", "failed", "done")
		show := w.must(0, "jobs", "show", blocked.id)
		w.expect("jobs show", show, "State: blocked", "needs_space")
		t.Log(show)
		if len(w.leftovers()) > 0 || len(w.archive.identifiers()) > 0 {
			t.Errorf("disk has %v, archive.org has %v", w.leftovers(), w.archive.identifiers())
		}

		if err := os.WriteFile(filepath.Join(w.home, "more-pictures.zip"), make([]byte, 5_000_000), 0o600); err != nil {
			t.Fatal(err)
		}
		check := w.must(3, "check")
		w.expect("check with too little space", check, "[FAIL] work directory", "free up space", "more than 1.0 GB is needed (reserve)")
		if err := os.Remove(ballast); err != nil {
			t.Fatal(err)
		}
		w.must(0, "jobs", "retry", blocked.id)
		w.waitForJob(time.Minute, "done")
		checkItem(w, "youtube-"+unknown, unknown)
		server.stop()
	})
}

// TestDataCap reaches the traffic limit of the month in the middle of a list.
func TestDataCap(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		const first, second = "capVideo__1", "capVideo__2"
		w.site.publish(
			video{id: first, title: "Fits", files: []string{bigVideo}},
			video{id: second, title: "Does not fit any more", files: []string{bigVideo}},
		)
		w.saveKeys(secretKey)
		size := fileSize(t, filepath.Join(w.kit, mediaDir, bigVideo))
		w.writeConfig(append(quickServer(), "data_cap: {limit: "+megabytes(3*size)+", period: month}")...)

		report := w.must(3, "archive", watchURL(first), watchURL(second))
		w.expect("the report", report, "1 done", "1 blocked", "data cap")
		checkItem(w, "youtube-"+first, first)
		if w.site.count("media "+second) > 0 {
			t.Error("the second video was downloaded although the cap is used up")
		}
		t.Log(report)
		check := w.run("check")
		w.expect("check", check.output, "data cap")
		t.Logf("exit code %d\n%s", check.code, check.output)

		server := w.startServer()
		w.must(0, "jobs", "add", watchURL(second))
		time.Sleep(5 * time.Second)
		waiting := w.waitForJob(time.Minute, "queued", "blocked", "failed", "done")
		show := w.must(0, "jobs", "show", waiting.id)
		w.expect("jobs show", show, "State: queued", "data_cap", "data cap")
		t.Log(show)
		w.expect("jobs show", show, "raise data_cap.limit in config.yaml and restart the server")
		t.Logf("jobs list:\n%s", w.must(0, "jobs", "list"))
		// Trying it again is allowed and changes nothing while the cap is the same.
		w.must(0, "jobs", "retry", waiting.id)
		w.eventually(time.Minute, "the job waits again", func() error {
			return contains(w.must(0, "jobs", "show", waiting.id), "State: queued", "Error kind: data_cap")
		})
		if w.site.count("media "+second) > 0 {
			t.Error("the second video was downloaded although the cap is used up")
		}
		server.stop()

		// The user raises the cap and has nothing else to do.
		w.writeConfig(append(quickServer(), "data_cap: {limit: 1GB, period: month}")...)
		server = w.startServer()
		w.waitForJob(time.Minute, "done")
		checkItem(w, "youtube-"+second, second)
		server.stop()
	})
}
