//go:build journeys && linux

package journeys

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestOtherSite archives a video from a site for which yt-dlp only knows the
// file and not who may see it, which is so for most sites: once directly, once
// through the queue, and once on a server that uses the login of its owner.
func TestOtherSite(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		for _, name := range []string{"lecture.mp4", "concert.mp4", "interview.mp4"} {
			w.site.pages["/files/"+name] = func(rw http.ResponseWriter, r *http.Request) {
				http.ServeFile(rw, r, filepath.Join(w.kit, mediaDir, bigVideo))
			}
		}
		direct := w.must(0, "archive", "https://"+siteHost+"/files/lecture.mp4")
		w.expect("archive", direct, "1 done", "https://archive.org/details/generic-lecture")
		checkVideo(w, "generic-lecture", "lecture.mp4")

		server := w.startServer()
		w.must(0, "jobs", "add", "https://"+siteHost+"/files/concert.mp4")
		settled := w.waitForJob(time.Minute, "done", "blocked", "failed", "skipped")
		if err := w.archived(settled, func() error { return w.videoError("generic-concert", "concert.mp4") }); err != nil {
			t.Errorf("%v: %s", err, line(w.must(0, "jobs", "show", settled.id), "Error: "))
		}
		server.stop()

		cookies := filepath.Join(w.home, "cookies.txt")
		content := "# Netscape HTTP Cookie File\n." + siteHost + "\tTRUE\t/\tTRUE\t0\tsession\tlogin-of-the-owner\n"
		if err := os.WriteFile(cookies, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		w.writeConfig(append(quickServer(), "cookies: "+cookies)...)
		server = w.startServer()
		w.must(0, "jobs", "add", "https://"+siteHost+"/files/interview.mp4")
		w.eventually(time.Minute, "the job with a login", func() error {
			if jobs := w.jobs(); len(jobs) != 2 || jobs[0].state != "done" {
				return fmt.Errorf("%+v", jobs)
			}
			return nil
		})
		checkVideo(w, "generic-interview", "interview.mp4")
		server.stop()
	})
}

// TestSignedLink archives a direct link that holds the user's address and a
// token, as copied from a browser's network tab. Neither may become public.
func TestSignedLink(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		w.saveKeys(secretKey)
		w.site.pages["/files/clip.mp4"] = func(rw http.ResponseWriter, r *http.Request) {
			http.ServeFile(rw, r, filepath.Join(w.kit, mediaDir, bigVideo))
		}
		link := "https://" + siteHost + "/files/clip.mp4?expire=1765000000&ip=" + visitorAddress + "&token=AJfQdSswRQIhAJ"
		refused := w.must(3, "archive", link)
		w.expect("the refusal", refused, "use the address of the page that shows the video")
		if published := w.archive.identifiers(); len(published) > 0 {
			t.Errorf("published %v", published)
		}
		if strings.Contains(refused, "downloading") {
			t.Errorf("the link was refused only after the download:\n%s", refused)
		}
	})
}

// line returns the rest of the line of text that starts with prefix.
func line(text, prefix string) string {
	for l := range strings.Lines(text) {
		if rest, ok := strings.CutPrefix(l, prefix); ok {
			return strings.TrimSpace(rest)
		}
	}
	return ""
}
