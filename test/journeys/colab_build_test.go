//go:build journeys && linux

package journeys

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	// colabBuildDir is the folder for people without a release, inside the kit.
	colabBuildDir = "colab-build"
	colabProgram  = "yt2aorg-linux-amd64"
)

// prepareProgram puts the program into the kit, and beside it the folder for Google
// Colab that belongs to exactly this program.
func prepareProgram(root, kit string) error {
	program, folder := filepath.Join(kit, "yt2aorg"), filepath.Join(kit, colabBuildDir)
	if ready := os.Getenv(colabBuildEnv); ready != "" {
		if os.Getenv(binaryEnv) != "" {
			return errors.New(colabBuildEnv + " has a program of its own, so leave out " + binaryEnv)
		}
		if err := os.CopyFS(folder, os.DirFS(ready)); err != nil { // #nosec G703 -- named by the person who runs the test
			return fmt.Errorf("%s: %w", colabBuildEnv, err)
		}
		content, err := os.ReadFile(filepath.Join(folder, colabProgram)) // #nosec G304 G703 -- copied above
		if err != nil {
			return err
		}
		return os.WriteFile(program, content, 0o700) // #nosec G306 G703 -- a program
	}
	if err := buildProgram(root, program); err != nil || runtime.GOARCH != "amd64" {
		return err
	}
	build := exec.Command("go", "run", "./deploy/colab/notebook", "-build", folder, "-program", program) // #nosec G204 -- fixed command
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		return fmt.Errorf("make the folder for Google Colab: %w\n%s", err, out)
	}
	return nil
}

// colabBuildJourney is a journey with a notebook of the build folder.
func colabBuildJourney(t *testing.T, notebook string, story func(*world, *colab)) {
	t.Helper()
	if runtime.GOARCH != "amd64" {
		t.Skip("Google Colab has computers for amd64 only")
	}
	colabJourney(t, notebook, func(w *world, c *colab) {
		c.notebook = filepath.Join(w.kit, colabBuildDir, notebook)
		story(w, c)
	})
}

func (w *world) colabProgram() string { return filepath.Join(w.kit, colabBuildDir, colabProgram) }

// put copies a file to a place, as people do in the folder view and in Google Drive. Only
// the first part of it arrives when size is not 0.
func put(w *world, from, to string, size int64) {
	w.t.Helper()
	content, err := os.ReadFile(from) // #nosec G304 -- a file of the kit
	if err == nil && size > 0 {
		content = content[:size]
	}
	if err == nil {
		err = os.MkdirAll(filepath.Dir(to), 0o700)
	}
	if err == nil {
		err = os.WriteFile(to, content, 0o600)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

// fromFile is step 1 with other fields than in the notebook of the folder.
func fromFile(version string, more map[string]any) step {
	fields := map[string]any{"version": version}
	for name, value := range more {
		fields[name] = value
	}
	return step{Cell: "install", Form: fields}
}

// TestColabProgramFromAFile installs the program that came with the notebook. GitHub has no
// version of it. Everything that can be wrong with the file is told, and no wrong file is started.
func TestColabProgramFromAFile(t *testing.T) {
	colabBuildJourney(t, "YT2Aorg.hu.ipynb", func(w *world, c *colab) {
		install, here := step{Cell: "install"}, filepath.Join(c.machine, colabProgram)

		shown := c.run(install, step{Cell: "keys"})
		w.expect("no file chosen", shown[0], "Most válassza ki ezt a fájlt: "+colabProgram, "Nincs itt ez a fájl", "install: error")
		w.expect("step 2 after that", shown[1], "Előbb futtassa az 1. lépést")

		// The upload into the folder view is not complete, and then a web page is chosen.
		put(w, w.colabProgram(), here, 1<<20)
		c.files = map[string]string{colabProgram + ".html": "<html>Sign in</html>"}
		shown = c.run(install)
		w.expect("half a file and a wrong one", shown[0], "nem egyezik a jegyzetfüzetben lévő ellenőrző összeggel", "(1.0 MB)",
			"Ez nem a Google Colabhoz való program: "+colabProgram+".html", "A program nem lett telepítve", "install: error")
		if rest, _ := filepath.Glob(filepath.Join(c.machine, "*.html")); len(rest) != 0 {
			t.Errorf("the wrong file stays: %v", rest)
		}

		c.files, c.paths = map[string]string{}, map[string]string{colabProgram: ""}
		w.expect("a browser without the chooser", c.run(install)[0], "nem mutatta meg a fájlválasztót", "Húzza inkább a bal oldali fájlnézetbe")

		for name, sum := range map[string]string{"empty": "", "too short": "abc123", "another program": strings.Repeat("0", 64)} {
			c.paths = map[string]string{colabProgram: w.colabProgram()}
			want := "A program_checksum mező üres vagy hiányos"
			if len(sum) == 64 {
				want = "nem egyezik a jegyzetfüzetben lévő ellenőrző összeggel"
			}
			w.expect("a checksum that is "+name, c.run(fromFile("my file", map[string]any{"program_checksum": sum}))[0], want, "install: error")
		}
		if _, err := os.Stat(filepath.Join(c.machine, "yt2aorg", "program", "yt2aorg")); err == nil {
			t.Error("a file without the right checksum was installed")
		}

		// The good file gets the name that Colab gives a second one.
		shown = c.run(install, install, variables())
		w.expect("the right file", shown[0], "Saving "+colabProgram+" to "+colabProgram+" (1)", "Kész: yt2aorg ")
		w.expect("step 1 again", shown[1], "Kész: yt2aorg ")
		if strings.Contains(shown[1], "Most válassza ki") {
			t.Errorf("a second run asks for the file again:\n%s", shown[1])
		}
		for _, request := range w.github.requests() {
			if strings.Contains(request, projectPath) {
				t.Errorf("the installation needs YT2Aorg on GitHub: %s", request)
			}
		}

		links := publishTwo(w, "colabFile01", "colabFile02")
		w.expect("the upload", c.run(ready(form(false, links...))...)[2], "Ebben a futásban archivált videók: 2")
		checkItem(w, "youtube-colabFile01", "colabFile01")
		checkItem(w, "youtube-colabFile02", "colabFile02")
	})
}

// TestColabProgramFromDrive keeps the program in Google Drive, loses the machine in the
// middle of an upload and goes on with it on the next one.
func TestColabProgramFromDrive(t *testing.T) {
	colabBuildJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		install := fromFile("my file in Google Drive", nil)
		drive := c.drive
		c.drive = ""
		w.expect("a declined Google Drive", c.run(install)[0], "Google Drive could not be read (mount failed)", "install: error")
		c.drive = drive
		w.expect("a Drive without the file", c.run(install)[0], "is not in your Google Drive", "install: error")
		put(w, w.colabProgram(), filepath.Join(drive, "colab-build", colabProgram), 1<<20)
		w.expect("a damaged file", c.run(install)[0], "does not match the checksum", "The program was not installed", "install: error")
		put(w, w.colabProgram(), filepath.Join(drive, "YT2Aorg", colabProgram), 0)

		links := publishTwo(w, "colabGone01", "colabGone02")
		steps := func(more ...step) []step { return append([]step{install, {Cell: "keys"}, useDrive()}, more...) }
		killDuringSecondVideo(w, c, steps(form(false, links...))...)
		shown := c.run(steps(fresh(map[string]any{"dry_run": false}), fresh(map[string]any{"dry_run": false}))...)
		w.expect("the program on the next machine", shown[0], "Ready: yt2aorg ")
		w.expect("the list", shown[2], "Queue restored")
		w.expect("the upload that was cut off", shown[3], "goes on with the last list", "Archived in this run: 1",
			"https://archive.org/details/youtube-colabGone02")
		w.expect("the same once more", shown[4], "There is nothing to upload")
		for _, id := range []string{"colabGone01", "colabGone02"} {
			checkItem(w, "youtube-"+id, id)
			if n := w.archive.count(id + ".mp4 -> 200"); n != 1 {
				t.Errorf("%s was uploaded %d times", id, n)
			}
		}
	})
}

// TestColabBuildWithoutItsProgram uses the notebook of the folder with a release, and the one
// of GitHub with the file.
func TestColabBuildWithoutItsProgram(t *testing.T) {
	colabBuildJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		w.github.released = true
		w.expect("a release", c.run(fromFile("newest", nil))[0], "Ready: yt2aorg ")
		if n := strings.Count(strings.Join(w.github.requests(), "\n"), "checksums.txt"); n != 1 {
			t.Errorf("the checksums of the release were fetched %d times", n)
		}
		c.newMachine()
		c.notebook = filepath.Join(w.kit, deployDir, "colab", "YT2Aorg.ipynb")
		put(w, w.colabProgram(), filepath.Join(c.machine, colabProgram), 0)
		content, err := os.ReadFile(w.colabProgram())
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(content)
		// People copy the whole line of the checksum file.
		line := hex.EncodeToString(sum[:]) + "  " + colabProgram
		w.expect("the file with the notebook of GitHub", c.run(fromFile("my file", map[string]any{"program_checksum": line}))[0], "Ready: yt2aorg ")

		// A version from before refusals were remembered would send a refused upload again.
		c.newMachine()
		old := filepath.Join(w.dir, "old")
		if err := os.WriteFile(old, []byte("#!/bin/sh\nexec "+filepath.Join(w.kit, "yt2aorg")+` "$@" | sed s/refused/taken/`+"\n"), 0o700); err != nil { // #nosec G306 -- a program
			t.Fatal(err)
		}
		w.github.program = old
		w.expect("an old release", c.run(fromFile("newest", nil))[0], "too old for this notebook", "install: error")
	})
}

// decision is step 6 filled in.
func decision(choice string, answers ...string) step {
	return step{Cell: "refused", Form: map[string]any{"what_to_do": choice}, Answers: answers}
}

// TestColabSpamCheck lets the spam check of archive.org refuse a video. Whatever the user does,
// on this machine and on the next, nothing is sent until they say that archive.org allows it.
func TestColabSpamCheck(t *testing.T) {
	colabBuildJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		links := publishTwo(w, "colabSpam01", "colabSpam02")
		w.site.publish(video{id: "colabSpam03", title: "Third video"})
		links = append(links, watchURL("colabSpam03"))
		const refused, allowed = "youtube-colabSpam02", "archive.org has allowed it"
		w.archive.setSpam(refused, true)
		put(w, w.colabProgram(), filepath.Join(c.drive, colabProgram), 0)
		steps := func(more ...step) []step {
			return append([]step{fromFile("my file in Google Drive", nil), {Cell: "keys"}}, more...)
		}

		shown := c.run(steps(decision("leave it out"), form(false, links...))...)
		w.expect("step 6 too early", shown[2], "Please run step 4 first")
		w.expect("the refusal", shown[3], "Archived in this run: 1", "Not archived: Second video", "spam check refused this upload",
			"appears to be spam", "Nothing more is uploaded for now", "info@archive.org", "item "+refused, "Still waiting: 1", "run step 3")
		sent := w.archive.count("PUT")

		shown = c.run(steps(decision("leave it out"), form(true, links[2]), form(false, links...), form(false, links[1]), fresh(map[string]any{"dry_run": false}),
			decision("nothing"), decision(allowed), decision(allowed, "yes"), useDrive(), form(false, links...))...)
		for i, screen := range slicesOf(shown, 3, 4, 5, 6, 11) {
			w.expect(fmt.Sprintf("try %d", i+1), screen, "Nothing more is uploaded for now", "appears to be spam", "item "+refused)
			if strings.Contains(screen, "untick dry_run") || strings.Contains(screen, "list is finished") {
				t.Errorf("try %d promises something:\n%s", i+1, screen)
			}
		}
		w.expect("step 6 as it comes", shown[7], "Nothing was changed")
		for _, i := range []int{8, 9} {
			w.expect("step 6 without the word", shown[i], "can become stricter", "Nothing was sent")
		}
		if strings.Contains(shown[11], "Only this session knows") {
			t.Errorf("Google Drive has the refusal, and still:\n%s", shown[11])
		}

		// The next machine knows it from Google Drive.
		c.newMachine()
		shown = c.run(steps(useDrive(), form(false, links...), form(false, links[1]))...)
		w.expect("the next machine", shown[3], "Nothing more is uploaded for now", "appears to be spam", "item "+refused)
		w.expect("only the refused link", shown[4], "Nothing more is uploaded for now")
		if n := w.archive.count("PUT") - sent; n != 0 {
			t.Fatalf("%d files were sent after the refusal:\n%s", n, strings.Join(w.archive.history(), "\n"))
		}

		// Without the video the others go on, and it still is not sent.
		shown = c.run(steps(useDrive(), form(true, links...), decision("leave it out"), form(false, links...), form(false, links[1]))...)
		w.expect("left out", shown[4], refused+" is left out")
		w.expect("the others", shown[5], "Archived in this run: 1", "https://archive.org/details/youtube-colabSpam03", "Not archived: Second video")
		w.expect("the refused link", shown[6], "Not archived: Second video", "Nothing of this can be uploaded now")
		checkItem(w, "youtube-colabSpam03", "colabSpam03")
		if n := w.archive.count("PUT " + refused); n != 1 {
			t.Errorf("the refused video was sent %d times", n)
		}

		// archive.org changes its mind only at the second try.
		again := decision(allowed, "allowed")
		shown = c.run(steps(useDrive(), form(true, links[1]), again)...)
		w.expect("refused once more", shown[4], "Archived in this run: 0", "Nothing more is uploaded for now")
		w.archive.setSpam(refused, false)
		shown = c.run(steps(useDrive(), form(true, links[1]), again, form(false, links...))...)
		w.expect("allowed", shown[4], "Archived in this run: 1", "https://archive.org/details/"+refused)
		w.expect("the end", shown[5], "There is nothing to upload")
		checkItem(w, refused, "colabSpam02")
	})
}

func slicesOf(all []string, indexes ...int) []string {
	var chosen []string
	for _, i := range indexes {
		chosen = append(chosen, all[i])
	}
	return chosen
}

// TestColabListOfANewerProgram leaves a list alone that this program cannot read.
func TestColabListOfANewerProgram(t *testing.T) {
	colabBuildJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		links := publishTwo(w, "colabNext01", "colabNext02")
		put(w, w.colabProgram(), filepath.Join(c.machine, colabProgram), 0)
		newer := step{Cell: "newer", Code: `import hashlib, json, pathlib, sqlite3
for note in pathlib.Path("drive/MyDrive/YT2Aorg").glob("queue-*.json"):
    copy = note.with_suffix(".sqlite")
    base = sqlite3.connect(copy)
    print("format", base.execute("PRAGMA user_version").fetchone()[0])
    base.execute("PRAGMA user_version = 99")
    base.commit()
    base.close()
    about = json.loads(note.read_text())
    about["sha256"] = hashlib.sha256(copy.read_bytes()).hexdigest()
    note.write_text(json.dumps(about))`}
		w.expect("the copies", c.run(ready(useDrive(), form(false, links...), newer)...)[4], "format 14\nformat 14")
		before := c.inDrive("queue-*")
		c.newMachine()
		put(w, w.colabProgram(), filepath.Join(c.machine, colabProgram), 0)
		shown := c.run(ready(useDrive(), form(false, links...))...)
		w.expect("step 3", shown[2], "A newer version of the program made the list", "Nothing was changed", "drive: error")
		w.expect("step 4", shown[3], "Step 3 did not work", "archive: error")
		if after := c.inDrive("queue-*"); strings.Join(after, "") != strings.Join(before, "") {
			t.Error("the list of the newer version was changed")
		}
	})
}

// TestColabOtherRefusals has uploads that archive.org refused for another reason, or accepted and
// never showed. The other videos go on, and these are named every time.
func TestColabOtherRefusals(t *testing.T) {
	colabBuildJourney(t, "YT2Aorg.hu.ipynb", func(w *world, c *colab) {
		links := publishTwo(w, "colabElse01", "colabElse02")
		w.site.publish(video{id: "colabElse03", title: "Third video"})
		put(w, w.colabProgram(), filepath.Join(c.machine, colabProgram), 0)
		const item, allowed = "youtube-colabElse01", "archive.org has allowed it"
		w.archive.setSpam(item, true)
		// Only the reason in the queue is changed: the real one takes hours to come.
		becomes := func(kind string) step {
			return step{Cell: "becomes", Code: `import sqlite3
base = sqlite3.connect(HOME / "jobs.sqlite")
with base:
    print(base.execute("UPDATE jobs SET error_kind = '` + kind + `' WHERE state = 'blocked'").rowcount)
    base.execute("UPDATE refused_uploads SET spam = 0, holds = 0")
base.close()`}
		}
		shown := c.run(ready(form(false, links[0]), becomes("upload_unlisted"), form(true, links[0]), becomes("archive_refused"),
			form(false, append(links, watchURL("colabElse03"))...), form(false, links[0]), decision(allowed), decision(allowed, "Engedélyezve"))...)
		w.expect("the refusal", shown[2], "spamszűrője elutasította ezt a feltöltést", "Egyelőre semmi több nem töltődik fel")
		w.expect("a file that is not shown", shown[4], "még mindig nem mutatja", "HTTP 503", "Ebből most semmit sem lehet feltölteni")
		w.expect("the others go on", shown[6], "pedig másoknak van helye", "HTTP 503", "Ebben a futásban archivált videók: 2",
			"Videók, amelyek nem lettek archiválva: 1")
		w.expect("only the refused one", shown[7], "pedig másoknak van helye", "Ebből most semmit sem lehet feltölteni")
		w.expect("step 6 without the word", shown[8], "Semmi sem lett elküldve")
		if n := w.archive.count("PUT " + item); n != 2 { // the first and the one of the last step
			t.Errorf("the refused video was sent %d times", n)
		}
		w.expect("step 6 with it", shown[9], "Ebben a futásban archivált videók: 0", "Egyelőre semmi több nem töltődik fel")
		checkItem(w, "youtube-colabElse02", "colabElse02")
		checkItem(w, "youtube-colabElse03", "colabElse03")
	})
}
