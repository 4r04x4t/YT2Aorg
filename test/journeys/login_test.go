//go:build journeys && linux

package journeys

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestVideoBehindALogin archives a video that the site shows only to one account,
// without saying so, as most sites do. It must not get to archive.org before the
// administrator has confirmed that it may.
func TestVideoBehindALogin(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const (
			secret = "login-of-the-owner"
			link   = "https://" + siteHost + "/files/members.mp4"
		)
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		w.site.pages["/files/members.mp4"] = func(rw http.ResponseWriter, r *http.Request) {
			if sent, err := r.Cookie("session"); err != nil || sent.Value != secret {
				http.Error(rw, "members only", http.StatusForbidden)
				return
			}
			http.ServeFile(rw, r, filepath.Join(w.kit, mediaDir, bigVideo))
		}
		cookies := filepath.Join(w.home, "cookies.txt")
		content := "# Netscape HTTP Cookie File\n." + siteHost + "\tTRUE\t/\tTRUE\t0\tsession\t" + secret + "\n"
		if err := os.WriteFile(cookies, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		nothingPublished := func(when string) {
			t.Helper()
			if published := w.archive.identifiers(); len(published) > 0 {
				t.Errorf("%s: published %v", when, published)
			}
		}

		w.must(0, "sessions", "add", cookies, "--site", siteHost, "--member")
		w.run("archive", link)
		nothingPublished("a saved login, nothing chosen")
		refused := w.run("archive", "--cookies", cookies, link)
		w.expect("the refusal", refused.output, "does not say who may see this video")
		nothingPublished("a cookies file, nothing chosen")

		w.must(0, "channels", "set", "all", "--members-only", "keep-private")
		kept := w.must(0, "archive", link)
		w.expect("the kept video", kept, "saved in the private folder")
		nothingPublished("kept")
		w.expect("the private folder", w.must(0, "private", "list"), "generic-members")
		if err := filepath.WalkDir(w.home, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || path == cookies {
				return err
			}
			raw, err := os.ReadFile(path) // #nosec G304 G122 -- a file of this journey
			if strings.Contains(string(raw), secret) {
				t.Errorf("the login can be read in %s", path)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}

		publish := func(answer string) string {
			t.Helper()
			program := w.startWith(func(cmd *exec.Cmd) { cmd.Stdin = strings.NewReader(answer + "\n") }, nil, "private", "publish", "generic-members")
			program.wait(time.Minute)
			return program.out.String()
		}
		w.expect("another answer", publish("yes"), "I own this content", "Nothing was changed")
		nothingPublished("not confirmed")
		w.expect("the confirmation", publish("members"), "Published: https://archive.org/details/generic-members")
		checkVideo(w, "generic-members", "members.mp4")
		w.expect("the private folder", w.must(0, "private", "list"), "empty")
	})
}

// TestTrailerForVisitors: a page shows visitors a trailer and members the whole
// film, under one address and one ID, and yt-dlp cannot tell the length of
// either. The film must not get to archive.org without a confirmation, and the
// trailer not in its place when the user wants the members' videos.
func TestTrailerForVisitors(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const secret = "login-of-the-owner"
		w.saveKeys(secretKey)
		member := func(r *http.Request) bool {
			sent, err := r.Cookie("session")
			return err == nil && sent.Value == secret
		}
		for _, name := range []string{"film-one", "film-two", "film-three", "open-film"} {
			w.site.pages["/watch/"+name] = func(rw http.ResponseWriter, r *http.Request) {
				rw.Header().Set("Content-Type", "text/html")
				file := "trailer.mp4"
				if member(r) || name == "open-film" {
					file = "whole.mp4"
				}
				fmt.Fprintf(rw, `<html><head><title>%s</title></head><body><video src="/media/%s"></video></body></html>`, name, file)
			}
		}
		for file, media := range map[string]string{"trailer.mp4": videoOnly, "whole.mp4": bigVideo} {
			w.site.pages["/media/"+file] = func(rw http.ResponseWriter, r *http.Request) {
				http.ServeFile(rw, r, filepath.Join(w.kit, mediaDir, media))
			}
		}
		cookies := filepath.Join(w.home, "cookies.txt")
		content := "# Netscape HTTP Cookie File\n." + siteHost + "\tTRUE\t/\tTRUE\t0\tsession\t" + secret + "\n"
		if err := os.WriteFile(cookies, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		published := func(when string, want ...string) {
			t.Helper()
			if got := w.archive.identifiers(); !slices.Equal(got, want) {
				t.Errorf("%s: published %q, want %q", when, got, want)
			}
		}

		w.writeConfig(append(quickServer(), "cookies: "+cookies)...)
		server := w.startServer()
		w.must(0, "jobs", "add", "https://"+siteHost+"/watch/film-one")
		if stopped := w.waitForJob(time.Minute, "done", "blocked", "failed", "skipped"); stopped.state == "done" {
			t.Errorf("the film for members is %s", stopped.state)
		}
		server.stop()
		published("the server with cookies in its configuration")

		w.writeConfig(quickServer()...)
		w.run("archive", "--cookies", cookies, "https://"+siteHost+"/watch/film-two")
		published("archive with cookies")
		w.must(0, "archive", "--cookies", cookies, "https://"+siteHost+"/watch/open-film")
		published("a film for everybody", "html5-open-film-1")

		w.must(0, "sessions", "add", cookies, "--site", siteHost, "--member")
		w.must(0, "channels", "set", "all", "--members-only", "keep-private")
		w.must(0, "archive", "https://"+siteHost+"/watch/film-three")
		published("a saved login", "html5-open-film-1")
		w.expect("the private folder", w.must(0, "private", "list"), "html5-film-three-1")
	})
}
