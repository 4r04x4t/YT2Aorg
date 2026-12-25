//go:build journeys && linux

package journeys

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// form is step 4 filled in for links, with the switch for the trial run.
func form(dryRun bool, links ...string) step {
	return step{Cell: "archive", Form: map[string]any{
		"links": strings.Join(links, " "), "collection": collection, "limit": 10, "dry_run": dryRun,
	}}
}

// fresh is step 4 as it comes from GitHub, with only these fields filled in.
func fresh(fields map[string]any) step { return step{Cell: "archive", Form: fields} }

// useDrive is step 3 with Google Drive.
func useDrive() step { return step{Cell: "drive", Form: map[string]any{"keep_list_in_drive": true}} }

// ownItem is step 5 filled in.
func ownItem(text string) step { return step{Cell: "finish", Form: map[string]any{"my_item": text}} }

// ready are the steps that every session begins with.
func ready(more ...step) []step { return append([]step{{Cell: "install"}, {Cell: "keys"}}, more...) }

func publishTwo(w *world, first, second string) (links []string) {
	w.site.publish(video{id: first, title: "First <video>"}, video{id: second, title: "Second video", files: []string{bigVideo}, availability: "-"})
	return []string{watchURL(first), watchURL(second)}
}

// TestColabFirstVideos is what the notebook describes: run the steps in order,
// look at the plan, then archive. No release exists yet, so the program is
// built from its source.
func TestColabFirstVideos(t *testing.T) {
	colabJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		links := publishTwo(w, "colabVid001", "colabVid002")
		w.site.publish(video{id: "colabVid003", title: "Third video"}, video{id: "colabVid004", title: "Fourth video"})
		most := w.watchDisk()
		// The user pastes the links with a comma and one of them twice.
		first := form(true, links[0]+",", links[1], links[0])
		upload := form(false, links...)
		// A list that is longer than the limit is archived in two runs.
		longer := form(false, append(links, watchURL("colabVid003"), watchURL("colabVid004"))...)
		longer.Form["limit"] = 1
		shown := c.run(step{Cell: "install"}, step{Cell: "install"}, step{Cell: "keys"}, step{Cell: "drive"}, first, upload,
			longer, longer, variables())

		w.expect("step 1", shown[0], "Ready: yt2aorg main-0123456 (commit 0123456,")
		if n := strings.Count(strings.Join(w.github.requests(), "\n"), "/deploy/get.sh"); n != 1 {
			t.Errorf("step 1 fetched the installer %d times", n)
		}
		w.expect("step 1 again", shown[1], "Ready: yt2aorg main-0123456")
		w.expect("step 2", shown[2], "The keys are loaded")
		w.expect("step 3", shown[3], "not kept in Google Drive")
		w.expect("the plan", shown[4], "Collection: "+collection+". Comments: all.", "First <video>", "Second video", "New videos in this plan: 2",
			"0 hours 1 minutes", "0.01 GB", "Already on archive.org or left out: 0", "nothing was uploaded", "untick dry_run")
		w.expect("the upload", shown[5], "Archived in this run: 2", "https://archive.org/details/youtube-colabVid001",
			"https://archive.org/details/youtube-colabVid002", "This list is finished")
		if strings.Contains(shown[5], "New videos in this plan") || strings.Contains(shown[5], "The limit left something out") {
			t.Errorf("the same plan was made twice, or the list is said to have more videos:\n%s", shown[5])
		}
		// Every video is in a plan before anything of it is uploaded.
		w.expect("more links", shown[6], "Would be archived: Third video", "New videos in this plan: 1", "Not looked at because of the limit",
			"Already on archive.org: youtube-colabVid001", "Already on archive.org or left out: 2", "Archived in this run: 1", "run this step again for the next videos")
		w.expect("the rest of them", shown[7], "Would be archived: Fourth video", "Already on archive.org or left out: 3", "Archived in this run: 1")
		w.expect("the variables", shown[8], "keys = Keys(hidden)")
		for i, screen := range shown[:8] {
			if lines := strings.Count(screen, "\n"); lines > 40 {
				t.Errorf("step %d shows %d lines:\n%s", i+1, lines, screen)
			}
			w.expect("the end", screen, ": ok")
		}
		for _, id := range []string{"colabVid001", "colabVid002", "colabVid003", "colabVid004"} {
			checkItem(w, "youtube-"+id, id)
		}
		checkOrder(w, []string{"colabVid001", "colabVid002"})
		if videos := most(); len(videos) > 1 {
			t.Errorf("the disk held %d videos at the same time: %v", len(videos), videos)
		}
	})
}

// TestColabKeys goes through everything that can be wrong with the keys, in
// Hungarian. A trial run works in every case, an upload in none.
func TestColabKeys(t *testing.T) {
	colabJourney(t, "YT2Aorg.hu.ipynb", func(w *world, c *colab) {
		w.github.released = true
		links := publishTwo(w, "colabKey001", "colabKey002")
		keys, plan, upload := step{Cell: "keys"}, form(true, links...), form(false, links...)

		c.secrets = map[string]any{}
		drive := c.drive
		c.drive = "" // the user declines the access
		shown := c.run(step{Cell: "install"}, keys, plan, upload, useDrive(), plan, step{Cell: "drive"}, plan)
		c.drive = drive
		w.expect("a published release", shown[0], "Kész: yt2aorg ")
		if n := strings.Count(strings.Join(w.github.requests(), "\n"), "/releases/download/"+releaseTag+"/checksums.txt"); n != 1 {
			t.Errorf("the checksums of the release were fetched %d times", n)
		}
		w.expect("no secrets", shown[1], "IA_ACCESS_KEY_ID titok nem létezik", "IA_SECRET_ACCESS_KEY titok nem létezik",
			"[hidden]", "Nincsenek betöltve kulcsok")
		w.expect("a plan without keys", shown[2], "Új videók ebben a tervben: 2", "semmi sem lett feltöltve")
		w.expect("an upload without keys", shown[3], "Futtassa a 2. lépést", "archive: error")
		w.expect("a declined Google Drive", shown[4], "Nem sikerült csatlakozni a Google Drive-hoz (mount failed)", "drive: error")
		// The user wanted the list to be kept, so it is not begun without that by mistake.
		w.expect("a plan after that", shown[5], "A 3. lépés nem sikerült", "archive: error")
		w.expect("a plan without Google Drive", shown[7], "Új videók ebben a tervben: 2")

		c.useKeys(accessKey, "wrong-secret-key")
		shown = c.run(step{Cell: "install"}, keys, upload)
		w.expect("wrong keys", shown[1], "nem fogadja el ezeket a kulcsokat")
		w.expect("an upload with wrong keys", shown[2], "Futtassa a 2. lépést")
		// No program takes such a text, and the message must not show it.
		c.useKeys(accessKey, "a\x00secret „key”")
		w.expect("a key that cannot be one", c.run(step{Cell: "install"}, keys)[1], "nem fogadja el ezeket a kulcsokat", "keys: ok")

		c.secrets = map[string]any{"IA_ACCESS_KEY_ID": map[string]any{"value": accessKey, "access": false}, "IA_SECRET_ACCESS_KEY": "no answer"}
		if n := w.site.count("media") + w.archive.count("PUT"); n > 0 {
			t.Errorf("%d transfers without valid keys", n)
		}
		keys.Answers = []string{accessKey, " " + secretKey + " "}
		shown = c.run(step{Cell: "install"}, keys, upload)
		w.expect("keys that are typed in", shown[1], "nem olvashatja a(z) IA_ACCESS_KEY_ID titkot", "nem adta át a(z) IA_SECRET_ACCESS_KEY",
			"A kulcsok be vannak töltve")
		if strings.Contains(strings.Join(shown, ""), "[VISIBLE]") {
			t.Error("a key was visible while it was typed")
		}
		w.expect("the upload", shown[2], "Ebben a futásban archivált videók: 2")
		checkItem(w, "youtube-colabKey001", "colabKey001")
		checkItem(w, "youtube-colabKey002", "colabKey002")
	})
}

// killDuringSecondVideo runs steps until half of the second video is on
// archive.org. Then Google takes the machine away.
func killDuringSecondVideo(w *world, c *colab, steps ...step) {
	w.t.Helper()
	held := w.archive.holdUploadOf("colabGone02.mp4")
	session := c.start(steps...)
	w.awaitUpload(held, session)
	session.signal(syscall.SIGKILL)
	session.wait(30 * time.Second)
	c.newMachine()
	if got := w.archive.stored("youtube-colabGone02"); len(got) == 0 || slices.Contains(got, "colabGone02.mp4") {
		w.t.Fatalf("the second upload was not cut off in the middle: %v", got)
	}
}

// loseNewestCopy cuts the newest copy of the queue in half: Google Drive had not
// received all of it when the machine vanished.
func (c *colab) loseNewestCopy() {
	c.w.t.Helper()
	newest, number := "", 0
	for _, name := range []string{"queue-1", "queue-2"} {
		var note struct{ Number int }
		path := filepath.Join(c.drive, "YT2Aorg", name)
		if text, err := os.ReadFile(path + ".json"); err != nil || json.Unmarshal(text, &note) != nil { // #nosec G304 -- a file of this journey
			c.w.t.Fatalf("read the copy %s: %v, %s", name, err, text)
		}
		if note.Number > number {
			newest, number = path+".sqlite", note.Number
		}
	}
	if err := os.Truncate(newest, fileSize(c.w.t, newest)/2); err != nil {
		c.w.t.Fatal(err)
	}
}

// inDrive returns the content of the files in the user's Google Drive whose names
// match pattern.
func (c *colab) inDrive(pattern string) []string {
	c.w.t.Helper()
	paths, err := filepath.Glob(filepath.Join(c.drive, "YT2Aorg", pattern))
	if err != nil {
		c.w.t.Fatal(err)
	}
	var contents []string
	for _, path := range paths {
		content, err := os.ReadFile(path) // #nosec G304 -- a file of this journey
		if err != nil {
			c.w.t.Fatal(err)
		}
		contents = append(contents, string(content))
	}
	return contents
}

// collectionOf returns the collection of an item.
func (a *archive) collectionOf(id string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if found := a.items[id]; found != nil {
		return strings.Join(found.metadata["collection"], ",")
	}
	return ""
}

// TestColabSessionLostWithDrive loses the machine in the middle of an upload.
// The next session finishes that upload by itself, because the copy in Google
// Drive proves that the item is the user's own. The notebook comes fresh from
// GitHub, and still the rest of the list goes where the user wanted it.
func TestColabSessionLostWithDrive(t *testing.T) {
	colabJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		w.github.released = true
		links := publishTwo(w, "colabGone01", "colabGone02")
		w.site.publish(video{id: "colabGone03", title: "Third video"})
		list := strings.Join(append(links, watchURL("colabGone03")), " ")
		killDuringSecondVideo(w, c, ready(useDrive(), fresh(map[string]any{"links": list, "collection": "opensource_movies", "dry_run": false}))...)
		c.loseNewestCopy()
		log, report := c.inDrive("log-*.txt"), c.inDrive("report.txt")

		// A trial run with something else before step 3 does no harm.
		if trial := c.run(ready(fresh(map[string]any{"links": watchURL("colabGone01")}))...); !strings.Contains(trial[2], "There is nothing to upload") {
			t.Errorf("a trial run: %s", trial[2])
		}
		shown := c.run(ready(useDrive(), fresh(nil), fresh(map[string]any{"dry_run": false}), fresh(map[string]any{"dry_run": false}))...)
		w.expect("the restored list", shown[2], "Queue restored", "2 waiting, 1 finished", "empty links field")
		w.expect("a trial run", shown[3], "goes on with the last list", "Collection: opensource_movies.", "will be finished: ",
			"cut off and will be finished first: 1", "New videos in this plan: 1", "Third video", "untick dry_run")
		w.expect("the next session", shown[4], "Collection: opensource_movies.", "Archived in this run: 2",
			"https://archive.org/details/youtube-colabGone02", "https://archive.org/details/youtube-colabGone03", "This list is finished")
		w.expect("the same once more", shown[5], "New videos in this plan: 0", "There is nothing to upload")
		for _, id := range []string{"colabGone01", "colabGone02", "colabGone03"} {
			checkItem(w, "youtube-"+id, id)
			if got := w.archive.collectionOf("youtube-" + id); got != "opensource_movies" {
				t.Errorf("%s is in %s", id, got)
			}
		}
		if n := w.archive.count("colabGone01.mp4 -> 200"); n != 1 {
			t.Errorf("the finished video was uploaded %d times", n)
		}
		// What the lost session has written is what a report of a problem needs.
		logs, reports := c.inDrive("log-*.txt"), c.inDrive("report.txt")
		if len(log) != 1 || len(logs) != 2 || !slices.Contains(logs, log[0]) {
			t.Errorf("Google Drive has %d logs, and that of the lost session is there: %t", len(logs), slices.Contains(logs, log[0]))
		}
		if len(report) != 1 || len(reports) != 1 || !strings.HasPrefix(reports[0], report[0]) || strings.Count(reports[0], "\tdone\t") != 3 {
			t.Errorf("the list of results was %q and is %q", report, reports)
		}
		c.checkDrive("queue-1.json", "queue-1.sqlite", "queue-2.json", "queue-2.sqlite", "session.json", "links.txt", "settings.json", "report.txt")

		// A Drive with nothing but broken copies must not stop the user for good.
		for _, name := range []string{"queue-1.sqlite", "queue-2.sqlite"} {
			if err := os.Truncate(filepath.Join(c.drive, "YT2Aorg", name), 1); err != nil {
				t.Fatal(err)
			}
		}
		c.newMachine()
		shown = c.run(ready(useDrive(), fresh(nil))...)
		w.expect("broken copies", shown[2], "is damaged. It was moved to the folder damaged-", "The list is copied to")
		w.expect("the plan after that", shown[3], "goes on with the last list", "Collection: opensource_movies.", "There is nothing to upload")
		if moved := c.inDrive("damaged-*/queue-*.sqlite"); len(moved) != 2 {
			t.Errorf("%d broken copies were kept, want 2", len(moved))
		}
	})
}

// checkDrive fails when the user's Google Drive holds anything else than names and
// logs.
func (c *colab) checkDrive(names ...string) {
	c.w.t.Helper()
	entries, err := os.ReadDir(filepath.Join(c.drive, "YT2Aorg"))
	if err != nil {
		c.w.t.Fatal(err)
	}
	var found []string
	for _, entry := range entries {
		if log, _ := filepath.Match("log-*.txt", entry.Name()); !log {
			found = append(found, entry.Name())
		}
	}
	slices.Sort(names)
	if !slices.Equal(found, names) {
		c.w.t.Errorf("Google Drive holds %v, want %v", found, names)
	}
}

// TestColabDriveRememberedLate forgets step 3 in the new session, reads that
// nothing proves whose item it is, and runs step 3 then. The proof is still there.
func TestColabDriveRememberedLate(t *testing.T) {
	colabJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		w.github.released = true
		links := publishTwo(w, "colabGone01", "colabGone02")
		w.site.publish(video{id: "colabGone03", title: "Third video"})
		killDuringSecondVideo(w, c, ready(useDrive(), form(false, links...))...)
		report := c.inDrive("report.txt")

		// The user also begins with another list, and that one stays.
		shown := c.run(ready(form(false, links[1], watchURL("colabGone03")), useDrive(), form(false))...)
		w.expect("step 4 without step 3", shown[2], "nothing in this session proves whose it is", "run step 3 now", "Archived in this run: 1")
		w.expect("step 3 after step 4", shown[3], "keeps its own list", "cut off: 1", "links-before.txt")
		if before := c.inDrive("links-before.txt"); len(before) != 1 || before[0] != strings.Join(links, "\n")+"\n" {
			t.Errorf("the links of the lost session: %q", before)
		}
		w.expect("step 4 again", shown[4], "goes on with the last list", "Archived in this run: 1", "https://archive.org/details/youtube-colabGone02")
		checkItem(w, "youtube-colabGone02", "colabGone02")
		checkItem(w, "youtube-colabGone03", "colabGone03")
		if logs, reports := c.inDrive("log-*.txt"), c.inDrive("report.txt"); len(logs) != 2 || len(report) != 1 || !strings.HasPrefix(reports[0], report[0]) {
			t.Errorf("Google Drive has %d logs, and the results %q became %q", len(logs), report, reports)
		}
	})
}

// TestColabTwoSessions closes the page while a video is uploaded, and opens the
// notebook again. The first machine goes on, so the second one must not touch its
// list.
func TestColabTwoSessions(t *testing.T) {
	colabJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		w.github.released = true
		links := publishTwo(w, "colabTwin01", "colabTwin02")
		held := w.archive.holdUploadOf("colabTwin02.mp4")
		steps := ready(useDrive(), form(false, links...))
		first := c.start(steps...)
		w.awaitUpload(held, first)
		before := w.archive.count("PUT youtube-colabTwin02")

		second := c.again()
		shown := second.run(ready(useDrive(), form(false, links...))...)
		w.expect("step 3 of the second session", shown[2], "Another session still works with the list", "Manage sessions", "drive: error")
		w.expect("step 4 of the second session", shown[3], "Step 3 did not work", "archive: error")
		if n := w.archive.count("PUT youtube-colabTwin02") - before; n != 0 {
			t.Errorf("the second session sent %d files of the video that the first one uploads", n)
		}

		close(held.release)
		if code := first.wait(commandLimit); code != 0 {
			t.Fatalf("the first session ended with %d:\n%s", code, first.out)
		}
		w.expect("the first session", c.finished(first, len(steps))[3], "Archived in this run: 2", "This list is finished")
		for _, id := range []string{"colabTwin01", "colabTwin02"} {
			checkItem(w, "youtube-"+id, id)
			if n := w.archive.count(id + ".mp4 -> 200"); n != 1 {
				t.Errorf("%s was uploaded %d times", id, n)
			}
		}
		// Now the list is free, and the first session learns that it was taken.
		shown = second.run(ready(useDrive(), form(true))...)
		w.expect("step 3 after the end of the first session", shown[2], "Queue restored", "2 finished")
		w.expect("the plan after that", shown[3], "There is nothing to upload")
		list := c.inDrive("links.txt")
		folder := func(path string) step { return step{Cell: "variables", Code: "drive_folder = CONTENT / " + path} }
		shown = c.run(ready(folder("'drive' / 'MyDrive' / 'YT2Aorg'"), form(false, links[0]), folder("'/dev/null/x'"), form(false, links[0]))...)
		w.expect("the first session goes on", shown[3], "Another session has gone on with the list", "archive: error")
		if after := c.inDrive("links.txt"); !slices.Equal(after, list) {
			t.Errorf("the first session replaced the list %q of the second by %q", list, after)
		}
		w.expect("a Google Drive that is gone", shown[5], "Google Drive does not answer any more", "archive: error")
	})
}

// TestColabSessionLostWithoutDrive has no proof whose item it is. The notebook
// touches nothing, asks the user, and then finishes exactly that item.
func TestColabSessionLostWithoutDrive(t *testing.T) {
	colabJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		w.github.released = true
		links := publishTwo(w, "colabGone01", "colabGone02")
		killDuringSecondVideo(w, c, ready(step{Cell: "drive"}, form(false, links...))...)
		before := w.archive.stored("youtube-colabGone02")

		const page = "https://archive.org/details/youtube-colabGone02"
		shown := c.run(ready(form(true, links...), ownItem(page), form(false, links...),
			step{Cell: "finish"}, ownItem("https://archive.org/details/youtube-somebody"), ownItem(links[1]))...)
		w.expect("a trial run", shown[2], "nothing in this session proves whose it is", "Untick dry_run", "New videos in this plan: 0")
		w.expect("step 5 after a trial run", shown[3], "Untick dry_run, run step 4 again", "finish: error")
		w.expect("the next session", shown[4], "Already on archive.org or left out: 1", "Archived in this run: 0",
			"Not archived because of a problem (see above): 1", "Manage sessions", "\n  "+page+"\n", "Videos that were not archived: 1", "go on with step 3 or step 5")
		if strings.Contains(shown[4], "This list is finished") {
			t.Errorf("a list with a problem is called finished:\n%s", shown[4])
		}
		w.expect("step 5 without an address", shown[5], "nothing to do")
		for _, i := range []int{6, 7} {
			w.expect("step 5 with something else", shown[i], "did not ask about", "finish: error")
		}
		if after := w.archive.stored("youtube-colabGone02"); !slices.Equal(before, after) {
			t.Errorf("the unproven item was changed from %v to %v", before, after)
		}

		// People copy more than the address, and press the button once more.
		shown = c.run(ready(form(false, links...), ownItem("Open "+page+"?tab=about ."), ownItem(page+"."))...)
		w.expect("step 5", shown[3], "Archived in this run: 1", page, "This list is finished")
		w.expect("step 5 again", shown[4], "archived already", "finish: ok")
		checkItem(w, "youtube-colabGone01", "colabGone01")
		checkItem(w, "youtube-colabGone02", "colabGone02")
	})
}

// TestColabStopButton presses the stop button during an upload, and gives the
// links in a file.
func TestColabStopButton(t *testing.T) {
	colabJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		w.github.released = true
		links := publishTwo(w, "colabStop01", "colabStop02")
		c.files["my links.txt"] = "\ufeff# my list\r\n" + links[0] + "\r\n\r\n" + links[1] + "\r\n"
		// The upload takes long enough for the stop. When the stop comes before the
		// video file, the next run meets the same slow upload.
		held := w.archive.holdUploadOf("colabStop02.mp4")
		go func() {
			<-held.arrived
			time.Sleep(10 * time.Second)
			close(held.release)
		}()
		fromFile := form(false)
		fromFile.Form["links_from_file"], fromFile.StopAt = true, "Uploading: Second video"
		shown := c.run(ready(fromFile, form(false))...)
		w.expect("the stop", shown[2], "Stopped. Run this step again")
		if strings.Contains(shown[2], "KeyboardInterrupt") {
			t.Errorf("the stop shows an internal error:\n%s", shown[2])
		}
		w.expect("the same step again", shown[3], "Archived in this run: 1", "https://archive.org/details/youtube-colabStop02")
		checkItem(w, "youtube-colabStop01", "colabStop01")
		checkItem(w, "youtube-colabStop02", "colabStop02")
	})
}

// robot is what YouTube answers when it takes a computer for one.
const robot = "Sign in to confirm you’re not a bot. Use --cookies"

// TestColabBotCheck: YouTube often takes Google's computers for robots. The
// notebook stops asking, says so, and leaves the videos in the list. However often
// the user presses the button, and on every machine with the same Google Drive,
// nothing more goes to YouTube during the pause.
func TestColabBotCheck(t *testing.T) {
	colabJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		w.github.released = true
		links := publishTwo(w, "colabBot001", "colabBot002")
		w.site.publish(video{id: "colabBot003", title: "Third video"})
		w.site.openChannel("@journeys", "colabBot001", "colabBot002", "colabBot003")
		links = append(links, watchURL("colabBot003"))
		const channel = "https://" + youtubeHost + "/@journeys/videos"
		shown := c.run(ready(useDrive(), form(true, links...))...)
		w.expect("the plan", shown[3], "New videos in this plan: 3")

		w.site.publish(video{id: "colabBot002", title: "Second video", problem: robot})
		shown = c.run(ready(useDrive(), form(false, links...))...)
		w.expect("the upload", shown[3], "Archived in this run: 1", "Still waiting: 2", "no robot is asking", "hours")

		asked := len(w.site.history())
		other := form(false, links...)
		other.Form["comments"] = "off"
		shown = c.run(ready(useDrive(), form(false, links...), form(true, links...), other, form(false, channel), form(true, channel))...)
		for i, screen := range shown[3:] {
			w.expect("another try at once", screen, "no robot is asking", "hours")
			if strings.Contains(screen, "finished") {
				t.Errorf("try %d says that the list is finished:\n%s", i+1, screen)
			}
		}
		c.newMachine()
		shown = c.run(ready(useDrive(), form(false, links...))...)
		w.expect("another machine", shown[3], "no robot is asking", "hours")
		if requests := w.site.history()[asked:]; len(requests) != 0 {
			t.Errorf("YouTube was asked during the pause:\n%s", strings.Join(requests, "\n"))
		}
		checkItem(w, "youtube-colabBot001", "colabBot001")
	})
}

// TestColabBotCheckInThePlan is the same when the check comes at the first look.
func TestColabBotCheckInThePlan(t *testing.T) {
	colabJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		w.github.released = true
		links := publishTwo(w, "colabBot001", "colabBot002")
		w.site.publish(video{id: "colabBot002", title: "Second video", problem: robot})
		// Another site has nothing to do with it.
		w.site.pages["/files/elsewhere.mp4"] = func(rw http.ResponseWriter, r *http.Request) {
			http.ServeFile(rw, r, filepath.Join(w.kit, mediaDir, bigVideo))
		}
		links = append(links, "https://"+siteHost+"/files/elsewhere.mp4")
		shown := c.run(ready(form(true, links...))...)
		w.expect("the plan", shown[2], "First <video>", "New videos in this plan: 1", "until then this notebook does not ask it", "hours")
		asked := w.site.count("metadata of")
		shown = c.run(ready(form(false, links...), form(true, links...), form(true, links[0]))...)
		w.expect("the upload", shown[2], "Archived in this run: 1", "https://archive.org/details/generic-elsewhere", "no robot is asking", "hours")
		w.expect("another plan", shown[3], "Already on archive.org or left out: 1", "until then this notebook does not ask it")
		w.expect("a plan of one video", shown[4], "New videos in this plan: 0", "until then this notebook does not ask it")
		if n := w.site.count("metadata of") - asked; n != 0 {
			t.Errorf("YouTube was asked %d times during the pause", n)
		}
	})
}

// TestColabWrongCollection types the name of a collection that is not the
// user's. Only one video is downloaded to find that out, and the corrected name
// counts for all of them.
func TestColabWrongCollection(t *testing.T) {
	colabJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		w.github.released = true
		links := publishTwo(w, "colabColl01", "colabColl02")
		wrong := form(false, links...)
		wrong.Form["collection"] = "somebody_elses"
		// The corrected form comes with an empty links field, and once with a field
		// that is as in a fresh notebook.
		corrected := form(false)
		corrected.Form["collection"] = "test_collection"
		shown := c.run(ready(wrong, corrected)...)
		w.expect("the wrong collection", shown[2], "your archive.org account may not add items to this collection", "Archived in this run: 0",
			"Still waiting: 1", "Choose another collection")
		w.expect("the right one", shown[3], "Collection: test_collection.", "Archived in this run: 2")
		if n := w.site.count("GET media colabColl02"); n != 1 {
			t.Errorf("the second video was downloaded %d times", n)
		}
		checkItem(w, "youtube-colabColl01", "colabColl01")
		checkItem(w, "youtube-colabColl02", "colabColl02")
	})
}

// TestColabInstallFails shows what the user sees when a version does not exist,
// and in every other step before the installation has worked.
func TestColabInstallFails(t *testing.T) {
	colabJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		others := []step{{Cell: "keys"}, useDrive(), {Cell: "archive"}, {Cell: "finish"}}
		install := func(version string) step { return step{Cell: "install", Form: map[string]any{"version": version}} }
		stopped := install("newest")
		stopped.StopAt = "Fetching"
		// The button is pressed in the moment in which the installer starts, and once more
		// before that.
		early := step{Cell: "early", Code: "import os, signal, subprocess\nstart = subprocess.Popen\n" +
			"def pressed(*parts, **more):\n  os.kill(os.getpid(), signal.SIGINT)\n  return start(*parts, **more)\nsubprocess.Popen = pressed"}
		earlier := step{Cell: "earlier", Code: "import urllib.request\ndef interrupted(*parts, **more): raise KeyboardInterrupt\nurllib.request.urlopen = interrupted"}
		steps := append(slices.Clone(others), install("v7.7.7"), install("no-such-branch"), install("$(reboot)"), stopped,
			early, install("newest"), earlier, install("newest"))
		shown := c.run(append(steps, others...)...)
		w.expect("a release that does not exist", shown[4], "What to do: check the name after --ref or --version", "The installation did not work")
		w.expect("a branch that does not exist", shown[5], `The installer does not exist in "no-such-branch"`)
		w.expect("no version at all", shown[6], "is not a version")
		for _, i := range []int{7, 9, 11} {
			w.expect("the stop button", shown[i], "Stopped", "install: error")
		}
		for i, screen := range slices.Concat(shown[:4], shown[12:]) {
			w.expect("a step without the program", screen, "Please run step 1 first", others[i%4].Cell+": error")
			if lines := strings.Count(strings.TrimSpace(screen), "\n"); lines > 4 {
				t.Errorf("the step shows %d lines:\n%s", lines, screen)
			}
		}
	})
}

// TestColabWhatPeoplePaste gives step 4 what people without experience enter, in
// Hungarian. A mistake costs one link and not the list, and every message says
// what to do.
func TestColabWhatPeoplePaste(t *testing.T) {
	colabJourney(t, "YT2Aorg.hu.ipynb", func(w *world, c *colab) {
		w.github.released = true
		links := publishTwo(w, "colabText01", "colabText02")
		w.site.publish(video{id: "colabText03", title: "Privát", problem: "Private video. Sign in if you've been granted access to this video"},
			video{id: "colabText04", title: "Élő adás", liveStatus: "is_live"})
		trial := func(links string) step { return fresh(map[string]any{"links": links}) }
		inCollection := func(name string) step { return fresh(map[string]any{"links": links[0], "collection": name}) }
		short := strings.TrimPrefix(links[0], "https://www.") + "," + strings.TrimPrefix(links[1], "https://www.")
		file := func(dryRun bool) step { return fresh(map[string]any{"links_from_file": true, "dry_run": dryRun}) }
		shown := c.run(ready(
			trial("1. Kedvenc: ("+links[0]+") és "+links[1]),
			trial(short),
			trial(links[0]+" "+watchURL("colabText0")),
			trial("macskas videok"),
			inCollection(""),
			inCollection("Community Video"),
			inCollection("https://archive.org/details/opensource_movies"),
			trial(watchURL("colabText03")+" "+watchURL("colabText04")),
			fresh(map[string]any{"links": links[0], "limit": 0}),
			// The chooser is cancelled. The list of before was only looked at.
			file(false),
		)...)[2:]
		w.expect("words between the links", shown[0], "Kimaradt, mert nem hivatkozás: Kedvenc: és\n", "Új videók ebben a tervben: 2", "Ez csak próba")
		w.expect("links without https", shown[1], "Új videók ebben a tervben: 2")
		w.expect("one broken link", shown[2], "hiányzik a hivatkozás egy része", "Új videók ebben a tervben: 1", "Hiba miatt nem lett archiválva (lásd fent): 1")
		w.expect("no link", shown[3], "Nincs hivatkozás abban, amit megadott: macskas videok", "archive: error")
		w.expect("no collection", shown[4], "A collection mező üres", "archive: error")
		w.expect("the title of a collection", shown[5], "Ez nem egy gyűjtemény neve: „Community Video”")
		w.expect("the address of a collection", shown[6], "Gyűjtemény: opensource_movies.", "Új videók ebben a tervben: 1")
		w.expect("videos that cannot be archived", shown[7], "privát videó", "az adás még nem ért véget", "ha az adás véget ért", "Nincs mit feltölteni")
		w.expect("no limit", shown[8], "A korlát legalább 1 legyen")
		w.expect("a cancelled file chooser", shown[9], "Nem választott fájlt, ezért semmi sem történt", "archive: error")
		if got := w.archive.identifiers(); len(got) != 0 {
			t.Errorf("something was uploaded: %v", got)
		}

		c.files["lista.csv"] = "Cím;Link\r\nElső;" + links[0] + "\r\nMásodik;" + links[1] + "\r\n"
		w.expect("a table", c.run(step{Cell: "install"}, file(true))[1], "Kimaradt, mert nem hivatkozás: Cím;Link Első;", "Új videók ebben a tervben: 2")
		c.files = map[string]string{"lista.docx": "PK\x03\x04 no text"}
		w.expect("a document", c.run(step{Cell: "install"}, file(true))[1], "Ebben nincs hivatkozás: lista.docx", "egyszerű szövegfájlt")
	})
}

// TestColabChannel archives from a channel. The plan warns before a whole channel
// goes where archive.org does not want it, and says where a video is that exists
// already.
func TestColabChannel(t *testing.T) {
	colabJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		w.github.released = true
		publishTwo(w, "colabChan01", "colabChan02")
		w.site.publish(video{id: "colabChan03", title: "Third video"})
		w.site.openChannel("@journeys", "colabChan01", "colabChan02", "colabChan03")
		const channel = "https://www.youtube.com/@journeys"
		community := func(dryRun, allow bool) step {
			return fresh(map[string]any{"links": channel, "collection": "opensource_movies", "limit": 2, "dry_run": dryRun, "allow_whole_channel": allow})
		}
		shown := c.run(ready(
			fresh(map[string]any{"links": watchURL("colabChan01"), "dry_run": false}),
			community(true, false), community(false, false), community(false, true), community(false, true),
		)...)[2:]
		w.expect("a trial", shown[0], "This is a trial: archive.org deletes items in test_collection", "Archived in this run: 1")
		warning := "Warning: a link in this list is a channel or a playlist, and all its videos would go into opensource_movies"
		w.expect("the plan", shown[1], warning, "New videos in this plan: 2", "only in test_collection, where items are deleted",
			"https://archive.org/details/youtube-colabChan01", "Of these, only in test_collection: 1")
		w.expect("the upload", shown[2], warning, "Nothing was uploaded", "tick allow_whole_channel", "archive: error")
		// The channel may have shorts and streams too. Nobody has looked at them yet.
		w.expect("the allowed upload", shown[3], warning, "Archived in this run: 2", "The limit left something out")
		w.expect("the same again", shown[4], "There is nothing to upload")
		if got := w.archive.collectionOf("youtube-colabChan01"); got != "test_collection" {
			t.Errorf("the first video is in %q", got)
		}
		checkItem(w, "youtube-colabChan03", "colabChan03")
	})
}

// TestColabLongList makes a plan of a channel that has more than a few videos. Every
// look at a video brings the next question for robots closer, so the plan looks at one,
// unless the user wants more. A video for adults then turns up in the middle.
func TestColabLongList(t *testing.T) {
	colabJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		w.github.released = true
		var ids []string
		for _, n := range []string{"1", "2", "3", "4", "5"} {
			ids = append(ids, "colabLong0"+n)
			w.site.publish(video{id: "colabLong0" + n, title: "Video " + n})
		}
		w.site.publish(video{id: "colabLong02", title: "Video 2", problem: "Sign in to confirm your age. This video may be inappropriate for some users."})
		w.site.openChannel("@journeys", ids...)
		channel := func(dryRun, every bool) step {
			step := form(dryRun, "https://www.youtube.com/@journeys/videos")
			step.Form["limit"], step.Form["look_at_every_video"] = 4, every
			return step
		}
		looks := func() int { return w.site.count("metadata of") }

		shown := c.run(ready(channel(true, false))...)
		w.expect("the plan", shown[2], "New videos in this plan: 4", "Video 1 (6 s, 127.0 kB)", "Video 2", "only the first new video was looked at",
			"What the plan says about the other 3")
		if strings.Contains(shown[2], "--plan-details") || looks() != 1 {
			t.Errorf("%d videos were looked at for the plan:\n%s", looks(), shown[2])
		}
		shown = c.run(ready(channel(true, true), channel(false, true))...)
		w.expect("the exact plan", shown[2], "New videos in this plan: 3", "Not archived: https://www.youtube.com/watch?v=colabLong02",
			"the site shows it only to signed-in adults", "This notebook does not sign in to video sites")
		if planned := looks(); planned < 5 || strings.Contains(shown[2], "was looked at") {
			t.Errorf("%d looks:\n%s", planned, shown[2])
		}
		w.expect("the upload", shown[3], "Archived in this run: 3", "the site shows it only to signed-in adults", "This notebook does not sign in to video sites",
			"Waiting for a login, which this notebook does not have: 1", "The limit left something out")
		for _, id := range []string{"colabLong01", "colabLong03", "colabLong04"} {
			checkItem(w, "youtube-"+id, id)
		}
		if got := w.archive.identifiers(); len(got) != 3 {
			t.Errorf("archived %v", got)
		}
	})
}

// TestColabDisk meets a video that is larger than the disk, and then a disk that
// is full.
func TestColabDisk(t *testing.T) {
	colabJourney(t, "YT2Aorg.ipynb", func(w *world, c *colab) {
		w.github.released = true
		w.site.publish(video{id: "colabHuge01", title: "Huge video", files: []string{bigVideo}, size: 300 << 30}, video{id: "colabHuge02", title: "Short video"})
		huge, short := watchURL("colabHuge01"), watchURL("colabHuge02")
		shown := c.run(ready(form(true, huge, short), form(false, huge, short))...)
		w.expect("the plan", shown[2], "Failed: Huge video", "it needs more free disk space than this computer has", "from your own server or a computer at home", "New videos in this plan: 1",
			"Not archived because of a problem (see above): 1")
		w.expect("the upload", shown[3], "it needs more free disk space than this computer has", "from your own server or a computer at home", "Archived in this run: 1", "Videos that were not archived: 1")
		if n := strings.Count(shown[3], "Huge video"); n != 1 || strings.Contains(shown[3], "Tried again later") {
			t.Errorf("the huge video was tried again:\n%s", shown[3])
		}
		checkItem(w, "youtube-colabHuge02", "colabHuge02")

		// Something else fills the disk while the notebook is open.
		w.site.publish(video{id: "colabHuge03", title: "Late video"})
		again := form(false, watchURL("colabHuge03"))
		fill := step{Cell: "fill", Code: "with open('big', 'wb', 0) as file:\n  try:\n    while True: file.write(bytes(4096))\n  except OSError: pass"}
		wait := step{Cell: "wait", Code: "import os, time\nopen('waiting', 'w').close()\nwhile os.path.exists('waiting'): time.sleep(.1)"}
		steps := ready(wait, again, fill, again, step{Cell: "keys"}, step{Cell: "install", Form: map[string]any{"version": releaseTag}})
		session := c.start(steps...)
		waiting := filepath.Join(c.machine, "waiting")
		w.eventually(2*time.Minute, "the open notebook", func() error { _, err := os.Stat(waiting); return err })
		w.resizeHome("150m")
		if err := os.Remove(waiting); err != nil {
			t.Fatal(err)
		}
		if code := session.wait(commandLimit); code != 0 {
			t.Fatalf("the notebook ended with %d:\n%s", code, session.out)
		}
		shown = c.finished(session, len(steps))
		for _, i := range []int{3, 5, 6, 7} {
			w.expect("a step with a full disk", shown[i], "is almost full", "Disconnect and delete runtime", ": error")
		}
	})
}
