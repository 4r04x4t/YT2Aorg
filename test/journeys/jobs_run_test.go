//go:build journeys && linux

package journeys

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestJobsRunMovesToAnotherComputer works on the queue without a server, with a login,
// and goes on with another computer from a copy of the queue. The login, the choice for
// videos that are not for everybody and the kept video stay behind: the copy lies in a
// cloud drive. The other computer must not publish such a video, also when it has a
// login of its own.
func TestJobsRunMovesToAnotherComputer(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const (
			secret  = "login-of-the-owner"
			members = "https://" + siteHost + "/files/members.mp4"
		)
		w.site.publish(video{id: "adultsOnly1", title: "Adults only", problem: "Sign in to confirm your age. This video may be inappropriate for some users."})
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		w.site.pages["/files/members.mp4"] = func(rw http.ResponseWriter, r *http.Request) {
			if sent, err := r.Cookie("session"); err != nil || sent.Value != secret {
				http.Error(rw, "members only", http.StatusForbidden)
				return
			}
			http.ServeFile(rw, r, filepath.Join(w.kit, mediaDir, bigVideo))
		}
		drive, cookies := filepath.Join(w.home, "drive"), filepath.Join(w.home, "cookies.txt")
		content := "# Netscape HTTP Cookie File\n." + siteHost + "\tTRUE\t/\tTRUE\t0\tsession\t" + secret + "\n"
		if err := os.WriteFile(cookies, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		w.must(0, "sessions", "add", cookies, "--site", siteHost, "--member")
		w.must(0, "channels", "set", "all", "--members-only", "keep-private")
		w.expect("the plan", w.must(0, "jobs", "run", "--dry-run", members), "Would be archived: members")
		w.expect("the first video", w.must(0, "jobs", "run", "--backup", drive, members), "private folder of this computer", "Nothing waits any more")
		w.expect("the private folder", w.must(0, "private", "list"), "generic-members")
		waits := w.must(3, "jobs", "run", "--backup", drive, watchURL("adultsOnly1"))
		w.expect("the second video", waits, "Not archived: "+watchURL("adultsOnly1")+" (the site shows it only to signed-in adults",
			"yt2aorg sessions add cookies.txt --site youtube.com --age-verified", "Videos that wait for a login: 1")
		checkQueueCopy(w, drive, secret, accessKey, secretKey)

		// The other computer has the same keys and settings, and nothing else.
		other := filepath.Join(w.home, "other-computer")
		config := []byte(strings.Join(quickServer(), "\n") + "\n")
		if err := errors.Join(os.Mkdir(other, 0o700), os.WriteFile(filepath.Join(other, "config.yaml"), config, 0o600)); err != nil {
			t.Fatal(err)
		}
		there := func(args ...string) string { return w.runWith([]string{"YT2AORG_HOME=" + other}, args...).output }
		w.expect("the restored queue", there("jobs", "restore", drive), "Queue restored", "Videos that wait for a login: 1")
		if logins := there("sessions", "list"); strings.Contains(logins, siteHost) {
			t.Errorf("the login came along:\n%s", logins)
		}
		w.expect("a run without a login", there("jobs", "run", "--backup", drive), "Nothing waits any more", "Videos that wait for a login: 1")
		there("sessions", "add", cookies, "--site", siteHost, "--member")
		w.expect("a run with a login", there("jobs", "run", "--backup", drive, members), "0 done, ")
		if kept := there("private", "list"); strings.Contains(kept, "generic-") {
			t.Errorf("the choice of the first computer came along:\n%s", kept)
		}
		if published := w.archive.identifiers(); len(published) > 0 {
			t.Errorf("published %v", published)
		}
	})
}

// checkQueueCopy looks for what must stay on the computer in the directory of a copy.
func checkQueueCopy(w *world, dir string, private ...string) {
	w.t.Helper()
	files := 0
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		files++
		raw, err := os.ReadFile(path) // #nosec G304 G122 -- a file of this journey
		for _, text := range private {
			if strings.Contains(string(raw), text) {
				w.t.Errorf("%q can be read in %s", text, path)
			}
		}
		return err
	})
	if err != nil || files != 5 {
		w.t.Errorf("%d files in the copy, want two copies with their notes and the session: %v", files, err)
	}
}
