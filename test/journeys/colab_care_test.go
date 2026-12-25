//go:build journeys && linux

package journeys

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// These journeys are about what would cost people a video, or send one twice, without
// a word about it.

// withProgram opens a notebook of the build folder. The program lies in the folder view
// of every machine.
func withProgram(t *testing.T, notebook string, story func(*world, *colab)) {
	t.Helper()
	colabBuildJourney(t, notebook, func(w *world, c *colab) {
		c.program()
		story(w, c)
	})
}

// program puts the program into the folder view of the machine.
func (c *colab) program() { put(c.w, c.w.colabProgram(), filepath.Join(c.machine, colabProgram), 0) }

// nextMachine is newMachine with the program in its folder view.
func (c *colab) nextMachine() {
	c.newMachine()
	c.program()
}

// keep is step 4 for links that go where they stay.
func keep(dryRun bool, links ...string) step {
	return fresh(map[string]any{"links": strings.Join(links, " "), "collection": "opensource_movies", "dry_run": dryRun})
}

// refuteAll fails when a screen has one of these texts.
func refuteAll(w *world, what, screen string, texts ...string) {
	w.t.Helper()
	for _, text := range texts {
		if strings.Contains(screen, text) {
			w.t.Errorf("%s says %q:\n%s", what, text, screen)
		}
	}
}

// TestColabTrialGoesOnElsewhere cuts off a trial and goes on with a collection where the
// video is meant to stay. The item cannot move, so its owner must not delete the original.
func TestColabTrialGoesOnElsewhere(t *testing.T) {
	withProgram(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		links := publishTwo(w, "colabGone01", "colabGone02")
		trial := fresh(map[string]any{"links": strings.Join(links, " "), "dry_run": false})
		killDuringSecondVideo(w, c, ready(useDrive(), trial)...)
		c.program()
		shown := c.run(ready(useDrive(), keep(true, links[1]), keep(false, links[1]))...)
		warning := []string{"began in test_collection", "you have chosen opensource_movies", "deletes it there after about 30 days", "Keep the original"}
		w.expect("the plan", shown[3], append(warning, "cut off and will be finished first: 1")...)
		w.expect("the upload", shown[4], append(warning, "Archived in this run: 1", "not where you wanted")...)
		refuteAll(w, "the plan", shown[3], "Of these, only in test_collection") // nothing was there before
		refuteAll(w, "the upload", shown[4], "This list is finished", "Of these, only in test_collection")
		if got := w.archive.collectionOf("youtube-colabGone02"); got != "test_collection" {
			t.Errorf("the video is in %q", got)
		}
		if report := strings.Join(c.inDrive("report.txt"), ""); !strings.Contains(report, "began in test_collection") {
			t.Errorf("the list of results does not say it:\n%s", report)
		}
	})
}

// TestColabOwnTrialGoesOnElsewhere is the same without Google Drive, in Hungarian: step 5
// finishes the item, and the program knows its collection only from archive.org.
func TestColabOwnTrialGoesOnElsewhere(t *testing.T) {
	withProgram(t, "YT2Aorg.hu.ipynb", func(w *world, c *colab) {
		links := publishTwo(w, "colabGone01", "colabGone02")
		killDuringSecondVideo(w, c, ready(fresh(map[string]any{"links": strings.Join(links, " "), "dry_run": false}))...)
		c.program()
		shown := c.run(ready(keep(false, links[1]), ownItem("https://archive.org/details/youtube-colabGone02"))...)
		warning := []string{"test_collection gyűjteményben kezdődött", "opensource_movies", "körülbelül 30 nap", "Őrizze meg az eredetit"}
		w.expect("step 4", shown[2], warning...)
		w.expect("step 5", shown[3], append(warning, "Ebben a futásban archivált videók: 1")...)
		refuteAll(w, "step 5", shown[3], "Ez a lista kész")
	})
}

// TestColabStepFiveWhileAnotherSessionWorks: step 3 has just said that another session
// uploads this video, so step 5 must not do it as well.
func TestColabStepFiveWhileAnotherSessionWorks(t *testing.T) {
	withProgram(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		links := publishTwo(w, "colabGone01", "colabGone02")
		held := w.archive.holdUploadOf("colabGone02.mp4")
		steps := ready(useDrive(), form(false, links...))
		first := c.start(steps...)
		w.awaitUpload(held, first)
		before := w.archive.count("PUT youtube-colabGone02")

		second := c.again()
		second.program()
		shown := second.run(ready(form(false, links...), useDrive(), ownItem("https://archive.org/details/youtube-colabGone02"))...)
		w.expect("step 4 without step 3", shown[2], "paste this address into step 5")
		w.expect("step 3", shown[3], "Another session still works with the list", "drive: error")
		w.expect("step 5", shown[4], "Step 3 did not work", "end that one first", "finish: error")
		if n := w.archive.count("PUT youtube-colabGone02") - before; n != 0 {
			t.Errorf("the second session sent %d files of the video that the first one uploads", n)
		}

		close(held.release)
		if code := first.wait(commandLimit); code != 0 {
			t.Fatalf("the first session ended with %d:\n%s", code, first.out)
		}
		w.expect("the first session", c.finished(first, len(steps))[3], "Archived in this run: 2")
		if n := w.archive.count("colabGone02.mp4 -> 200"); n != 1 {
			t.Errorf("the video was uploaded %d times", n)
		}
	})
}

// becomes changes the reason of the refused job in the queue. The real one takes hours to
// come.
func becomes(kind string) step {
	return step{Cell: "becomes", Code: `import sqlite3
base = sqlite3.connect(HOME / "jobs.sqlite")
with base:
    print(base.execute("UPDATE jobs SET error_kind = '` + kind + `' WHERE state = 'blocked'").rowcount)
    base.execute("UPDATE refused_uploads SET spam = 0, holds = 0")
base.close()`}
}

// TestColabRefusalWithoutDrive: only this session knows of a refusal, whatever its reason.
// Step 4 says so, and what it advises works.
func TestColabRefusalWithoutDrive(t *testing.T) {
	withProgram(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		links := publishTwo(w, "colabElse01", "colabElse02")
		const item, only = "youtube-colabElse01", "Only this session knows"
		w.archive.setSpam(item, true)
		again := form(false, links[0])
		shown := c.run(ready(again, becomes("upload_unlisted"), again, becomes("archive_refused"), again,
			decision("leave it out"), useDrive(), again)...)
		w.expect("a file that is not shown", shown[4], "still does not show it", only, "run step 3")
		w.expect("another refusal", shown[6], "although it has room for others", only, "run step 3")
		w.expect("left out", shown[7], item+" is left out", only, "run step 3")
		refuteAll(w, "step 4 with Google Drive", shown[9], only)

		c.nextMachine()
		shown = c.run(ready(useDrive(), again)...)
		w.expect("the next machine", shown[3], "Not archived: First <video>", "Nothing of this can be uploaded now")
		if n := w.archive.count("PUT " + item); n != 1 {
			t.Errorf("the refused video was sent %d times", n)
		}
	})
}

// TestColabProgramIsChecked replaces the installed program, and then damages it. Step 1
// starts neither of them and puts the right one back.
func TestColabProgramIsChecked(t *testing.T) {
	withProgram(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		install, swapped := step{Cell: "install"}, filepath.Join(c.machine, "SWAPPED")
		program := filepath.Join(c.machine, "yt2aorg", "program", "yt2aorg")
		change := func(content string) {
			t.Helper()
			if err := os.WriteFile(program, []byte(content), 0o700); err != nil { // #nosec G306 G703 -- a program
				t.Fatal(err)
			}
		}
		check := func(what string, install step) {
			t.Helper()
			good, err := os.ReadFile(program) // #nosec G304 -- a file of this journey
			if err != nil {
				t.Fatal(err)
			}
			for name, content := range map[string]string{
				"another program": "#!/bin/sh\ntouch " + swapped + "\necho 'yt2aorg swapped'\n", "a part of it": string(good[:1<<20]),
			} {
				change(content)
				shown := c.run(install, step{Cell: "keys"})
				w.expect(what+": "+name, shown[0], "is not the one that was installed", "Ready: yt2aorg ", "install: ok")
				w.expect(what+": step 2 after "+name, shown[1], "The keys are loaded")
				if now, err := os.ReadFile(program); err != nil || string(now) != string(good) { // #nosec G304 -- a file of this journey
					t.Errorf("%s: %s is still there, %v", what, name, err)
				}
				if _, err := os.Stat(swapped); err == nil {
					t.Fatalf("%s: a program that nobody installed was started", what)
				}
			}
		}
		c.run(install)
		check("a file", install)

		// Without the file there is nothing to put back, and nothing is started either.
		if err := os.Remove(filepath.Join(c.machine, colabProgram)); err != nil {
			t.Fatal(err)
		}
		change("#!/bin/sh\ntouch " + swapped + "\n")
		shown := c.run(install, step{Cell: "keys"})
		w.expect("no file", shown[0], "is not the one that was installed", "is not there", "install: error")
		w.expect("step 2 after that", shown[1], "Please run step 1 first")
		if _, err := os.Stat(swapped); err == nil {
			t.Error("a program that nobody installed was started")
		}

		w.github.released = true
		release := fromFile(releaseTag, nil)
		w.expect("a release", c.run(release)[0], "Ready: yt2aorg ")
		check("a release", release)
	})
}

// TestColabDriveBreaksOff loses Google Drive in the middle of step 3, after the queue was
// restored. The next try brings the rest of the list.
func TestColabDriveBreaksOff(t *testing.T) {
	withProgram(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		links := publishTwo(w, "colabGone01", "colabGone02")
		killDuringSecondVideo(w, c, ready(useDrive(), keep(false, links...))...)
		list := c.inDrive("links.txt")
		// A directory in the place of a file cannot be read, like a file of a lost mount.
		const notes = "import os\nfolder = CONTENT / 'drive' / 'MyDrive' / 'YT2Aorg'\n"
		c.program()
		mount := step{Cell: "mount", Code: "from google.colab import drive\ndrive.mount(str(CONTENT / 'drive'))"}
		breaks := step{Cell: "breaks", Code: notes + "os.rename(folder / 'settings.json', folder / 'away')\nos.mkdir(folder / 'settings.json')"}
		works := step{Cell: "works", Code: notes + "os.rmdir(folder / 'settings.json')\nos.rename(folder / 'away', folder / 'settings.json')"}
		shown := c.run(ready(mount, breaks, useDrive(), fresh(nil), useDrive(), works, useDrive(), fresh(map[string]any{"dry_run": false}))...)
		for _, i := range []int{4, 6} {
			w.expect("the lost Google Drive", shown[i], "Google Drive stopped answering", "Run this step again", "drive: error")
		}
		w.expect("step 4 after that", shown[5], "Step 3 did not work", "archive: error")
		w.expect("step 3 again", shown[8], "empty links field", "drive: ok")
		w.expect("step 4", shown[9], "goes on with the last list", "Collection: opensource_movies.", "Archived in this run: 1", "This list is finished")
		if after := c.inDrive("links.txt"); strings.Join(after, "") != strings.Join(list, "") {
			t.Errorf("the links were %q and are %q", list, after)
		}
		checkItem(w, "youtube-colabGone02", "colabGone02")
	})
}

// TestColabArchiveStillWorks begins again too early without Google Drive: archive.org's
// search knows the item of the lost session, but the item itself is not shown yet.
func TestColabArchiveStillWorks(t *testing.T) {
	withProgram(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		links := publishTwo(w, "colabLate01", "colabLate02")
		w.archive.mu.Lock()
		w.archive.listDelay = time.Hour
		w.archive.mu.Unlock()
		const film = "colabLate01.mp4 -> 200"
		wait := []string{"Without step 3", "wait a day"}
		w.expect("a trial run without Google Drive", c.run(ready(form(true, links[0]))...)[2], wait...)
		session := c.start(ready(form(false, links[0]))...)
		w.eventually(3*time.Minute, "the upload", func() error { return contains(strings.Join(w.archive.history(), "\n"), film) })
		session.signal(syscall.SIGKILL)
		session.wait(30 * time.Second)
		c.nextMachine()
		shown := c.run(ready(form(false, links[0]), form(true, links[0]))...)
		for _, screen := range shown[2:] {
			w.expect("the next session", screen, "archive.org did not say clearly whether it has this video", "some hours", "Nothing of this can be uploaded now")
			refuteAll(w, "the next session", screen, "a technical problem")
		}
		if n := w.archive.count(film); n != 1 {
			t.Errorf("the video was sent %d times", n)
		}
	})
}

// TestColabStepsAfterTheMatterIsSettled runs steps 5 and 6 when another step has settled
// what they are for.
func TestColabStepsAfterTheMatterIsSettled(t *testing.T) {
	withProgram(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		links := publishTwo(w, "colabGone01", "colabGone02")
		page := "https://archive.org/details/youtube-colabGone02"
		killDuringSecondVideo(w, c, ready(useDrive(), form(false, links...))...)
		c.program()
		shown := c.run(ready(form(false, links...), useDrive(), ownItem(page), form(false, links...), ownItem(page))...)
		w.expect("step 5 after step 3", shown[4], "does not wait for your answer any more", "Run step 4 again")
		w.expect("step 4", shown[5], "Archived in this run: 1", page)
		w.expect("step 5 after step 4", shown[6], "archived already", "finish: ok")

		w.site.publish(video{id: "colabSpam01", title: "Refused video"})
		const refused = "youtube-colabSpam01"
		w.archive.setSpam(refused, true)
		out, again := decision("leave it out"), form(false, watchURL("colabSpam01"))
		shown = c.run(ready(useDrive(), again, out, out, again, out)...)
		for _, i := range []int{4, 5, 7} {
			w.expect("step 6", shown[i], refused+" is left out", "refused: ok")
		}
		c.nextMachine()
		w.expect("step 6 on the next machine", c.run(ready(useDrive(), again, out)...)[4], refused+" is left out", "refused: ok")

		// Leaving it out is not the last word.
		w.archive.setSpam(refused, false)
		shown = c.run(ready(useDrive(), again, decision("archive.org has allowed it", "allowed"), out)...)
		w.expect("the allowed upload", shown[4], "Archived in this run: 1")
		w.expect("step 6 after that", shown[5], "did not name a refused upload")
		if n := w.archive.count("PUT " + refused); n < 2 {
			t.Errorf("%d files were sent", n)
		}
	})
}
