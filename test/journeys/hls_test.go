//go:build journeys && linux

package journeys

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestVideoWithHole archives an HLS video from a site that yt-dlp has no
// extractor for. A segment is gone for good, so the video would have a hole
// and must not be published. Once the segment is back, it is archived.
func TestVideoWithHole(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		const link = "https://" + siteHost + "/show/" + playlist
		w.site.offerStream("stream3.ts")

		broken := w.must(3, "archive", link)
		w.expect("the video with a hole", broken, "1 failed", "incomplete")
		if got := w.archive.identifiers(); len(got) > 0 {
			t.Errorf("published %v although a part is missing", got)
		}
		if left := w.leftovers(); len(left) > 0 {
			t.Errorf("files stay on the disk: %v", left)
		}
		t.Log(broken)
		// yt-dlp reports this in several lines.
		if strings.Contains(broken, "retriesfragment") || !strings.Contains(broken, "retries fragment") {
			t.Errorf("the lines of the error run together: %s", line(broken, "failed "))
		}

		w.site.offerStream("")
		w.expect("the whole video", w.must(0, "archive", link), "1 done")
		checkVideo(w, "generic-stream", "stream.mp4")
	})
}

// offerStream publishes the HLS video on videos.example without the segment
// called missing.
func (s *site) offerStream(missing string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	files, _ := filepath.Glob(filepath.Join(s.media, "stream*"))
	for _, file := range files {
		name := filepath.Base(file)
		s.pages["/show/"+name] = func(w http.ResponseWriter, r *http.Request) {
			if name == missing {
				http.NotFound(w, r)
				return
			}
			if filepath.Ext(name) == ".m3u8" {
				w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			}
			http.ServeFile(w, r, file)
		}
	}
}
