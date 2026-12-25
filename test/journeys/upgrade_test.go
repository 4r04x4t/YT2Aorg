//go:build journeys && linux

package journeys

import (
	"bytes"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// oldSchema is the job database of the released program.
//
//go:embed testdata/upgrade/schema4.sql
var oldSchema string

// What the released program stored when it gave up an upload that archive.org refused.
// It knew no refusals, and kept the verdict only when that was in the last answer.
const (
	refusedBusy = "HTTP 503 SlowDown: Please reduce your request rate."
	refusedSpam = "HTTP 503 SlowDown: Your upload appears to be spam."
)

// oldJob is a job in the database of the released program.
type oldJob struct{ id, state, kind, message string }

func (w *world) databasePath() string {
	return filepath.Join(w.home, ".local", "share", "yt2aorg", "jobs.sqlite")
}

// leaveOldDatabase gives the user the job database of the released program.
func (w *world) leaveOldDatabase(jobs ...oldJob) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(w.databasePath()), 0o700); err != nil {
		w.t.Fatal(err)
	}
	db, err := sql.Open("sqlite", w.databasePath())
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(w.t.Context(), oldSchema); err != nil {
		w.t.Fatal(err)
	}
	for i, job := range jobs {
		at := time.Now().Add(-time.Duration(len(jobs)-i) * time.Hour).UTC().Format("2006-01-02T15:04:05.000000000Z07:00")
		if _, err := db.ExecContext(w.t.Context(), `INSERT INTO jobs (id, url, options, state, attempts, not_before, identifier, error_kind,
			error_message, user_id, chat_id, created_at, updated_at, finished_at) VALUES (?, ?, ?, ?, 5, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			fmt.Sprintf("%032x", i+1), watchURL(job.id), `{"collection":"`+collection+`","fetch":{"streams":"mux"}}`, job.state, at,
			"youtube-"+job.id, job.kind, job.message, admin, admin, at, at, at); err != nil {
			w.t.Fatal(err)
		}
	}
}

// refusedJob is a job that the released program gave up after answer.
func refusedJob(id, answer string) oldJob {
	return oldJob{id: id, state: "failed", kind: "unknown", message: fmt.Sprintf("upload: nothing was uploaded: upload youtube-%[1]s/%[1]s.description: "+
		"PUT https://%[2]s/youtube-%[1]s/%[1]s.description giving up after 8 attempts: %[3]s", id, s3Host, answer)}
}

// finishedJobs returns the lines of the jobs that are done or skipped.
func (w *world) finishedJobs() []string {
	w.t.Helper()
	lines := strings.Split(w.must(0, "jobs", "list", "--limit", "200"), "\n")
	return slices.DeleteFunc(lines, func(line string) bool {
		return !strings.Contains(line, "\tdone\t") && !strings.Contains(line, "\tskipped\t")
	})
}

// browser is a person who uses the web interface.
type browser struct {
	w      *world
	client *http.Client
	csrf   string
}

const webAddress = "http://127.0.0.1:8091"

func (w *world) openBrowser() *browser {
	w.t.Helper()
	link := regexp.MustCompile(`/login#t=(\S+)`).FindStringSubmatch(w.must(0, "web", "login"))
	jar, err := cookiejar.New(nil)
	if link == nil || err != nil {
		w.t.Fatalf("no link to the web interface: %v", err)
	}
	b := &browser{w: w, client: &http.Client{Jar: jar, Timeout: commandLimit}}
	b.ask(http.MethodPost, "/api/v1/login", map[string]string{"token": link[1]}, nil)
	var session struct{ CSRF string }
	b.ask(http.MethodGet, "/api/v1/session", nil, &session)
	b.csrf = session.CSRF
	return b
}

// ask sends a request of the page and reads its answer, which must be a success.
func (b *browser) ask(method, path string, body, into any) {
	b.w.t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		b.w.t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(b.w.t.Context(), method, webAddress+path, bytes.NewReader(encoded))
	if err != nil {
		b.w.t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", webAddress)
	request.Header.Set("X-CSRF-Token", b.csrf)
	response, err := b.client.Do(request)
	if err != nil {
		b.w.t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode >= 300 {
		b.w.t.Fatalf("%s %s: %s %s, %v", method, path, response.Status, answer, err)
	}
	if into != nil {
		if err := json.Unmarshal(answer, into); err != nil {
			b.w.t.Fatalf("%s %s: %v in %s", method, path, err, answer)
		}
	}
}

// archive pastes links into the page and presses Archive. It returns the states of the
// jobs that were there already, and how many new ones there are.
func (b *browser) archive(links ...string) (existing []string, queued int) {
	b.w.t.Helper()
	var preview struct {
		ID, State    string
		LinksTotal   int `json:"links_total"`
		LinksChecked int `json:"links_checked"`
	}
	b.ask(http.MethodPost, "/api/v1/previews", map[string]string{"text": strings.Join(links, "\n")}, &preview)
	b.w.eventually(2*time.Minute, "the preview of the page", func() error {
		b.ask(http.MethodGet, "/api/v1/previews/"+preview.ID, nil, &preview)
		if preview.LinksChecked < len(links) {
			return fmt.Errorf("%+v", preview)
		}
		return nil
	})
	var result struct {
		Queued, Existing []struct{ State string }
	}
	b.ask(http.MethodPost, "/api/v1/previews/"+preview.ID+"/archive", map[string]string{"collection": collection}, &result)
	for _, job := range result.Existing {
		existing = append(existing, job.State)
	}
	return existing, len(result.Queued)
}

// askAgain asks for refused videos in every way there is.
func (w *world) askAgain(refused []string) {
	w.t.Helper()
	list := ""
	for _, id := range refused {
		list += watchURL(id) + "\n"
		w.expect("the link again", w.must(0, "jobs", "add", "--collection", collection, watchURL(id)), "Queued 0 job(s).")
		w.expect("another form of the link", w.must(0, "jobs", "add", "--collection", collection, "https://youtu.be/"+id+"?si=x"), "Queued 0 job(s).")
		if r := w.run("archive", "--collection", collection, watchURL(id)); r.code == 0 {
			w.t.Errorf("archive of a refused video says that all is well:\n%s", r.output)
		}
	}
	if err := os.WriteFile(filepath.Join(w.home, "links.txt"), []byte(list), 0o600); err != nil {
		w.t.Fatal(err)
	}
	for _, flags := range [][]string{nil, {"--replace-waiting"}} {
		filled := w.run(append([]string{"jobs", "run", "--collection", collection, "--batch-file", "links.txt"}, flags...)...)
		w.expect("a list of refused videos", filled.output, "Videos to archive from these links: 0", fmt.Sprintf("%d blocked", len(refused)),
			"youtube-"+refused[0], "yt2aorg jobs retry")
		if filled.code == 0 {
			w.t.Errorf("a list of refused videos ends as if all was well:\n%s", filled.output)
		}
	}
	links := strings.Fields(list)
	if existing, queued := w.openBrowser().archive(links...); queued != 0 || len(existing) != len(links) || slices.ContainsFunc(existing, func(state string) bool { return state != "blocked" }) {
		w.t.Errorf("the page queued %d jobs and found %v", queued, existing)
	}
	for _, id := range refused {
		w.askBotAgain(id)
	}
}

func (w *world) askBotAgain(id string) {
	w.t.Helper()
	w.telegram.say(admin, watchURL(id))
	var preview message
	w.eventually(time.Minute, "a preview of "+id, func() (err error) {
		if preview, err = w.telegram.find(admin, "Title of "+id); err == nil {
			_, err = preview.archiveButton()
		}
		return err
	})
	w.pressArchive(admin, preview)
	w.eventually(time.Minute, "an answer about "+id, func() error {
		for _, m := range w.telegram.chat(admin) {
			if m.id == preview.id && m.text == preview.text {
				return fmt.Errorf("still %q", m.text)
			}
		}
		return nil
	})
}

// nothingSentTo fails when archive.org got an upload for one of the videos.
func (w *world) nothingSentTo(ids []string) {
	w.t.Helper()
	for _, id := range ids {
		if n := w.archive.count("PUT youtube-" + id + "/"); n != 0 {
			w.t.Errorf("%d uploads of %s, which archive.org had refused", n, id)
		}
	}
}

// refusedStay checks the state of the refused jobs.
func (w *world) refusedStay(refused []string, kind string) {
	w.t.Helper()
	for _, id := range refused {
		w.expect("the refused job", w.must(0, "jobs", "show", w.jobOf(id)), "State: blocked", "Error kind: "+kind)
	}
}

// upgraded is the story after the first start of the new program with the database of the
// released one. Nothing sends a refused video but the owner's retry, finished jobs
// stay finished, and other videos are archived.
func upgraded(w *world, refused, finished []string) {
	const later = "laterVideo1"
	for _, id := range append(slices.Clone(refused), later) {
		w.site.publish(video{id: id, title: "Title of " + id})
	}
	for _, id := range finished {
		w.putOnArchive(id)
	}
	w.saveKeys(secretKey)
	w.writeConfig(append(quickServer(), "telegram:", "  users:", fmt.Sprintf("    - {id: %d, role: admin}", admin))...)

	before := w.finishedJobs()
	if len(before) != len(finished) {
		w.t.Errorf("%d finished jobs after the upgrade, want %d", len(before), len(finished))
	}
	if _, err := os.Stat(w.databasePath() + ".v4.bak"); err != nil {
		w.t.Error("no copy of the old database:", err)
	}
	const token = "YT2AORG_TELEGRAM_TOKEN=" + botToken
	server := w.startServer(token)
	w.refusedStay(refused, "archive_refused")
	w.askAgain(refused)
	again := []string{"jobs", "add", "--collection", collection}
	for _, id := range finished {
		again = append(again, watchURL(id))
	}
	w.expect("the links of the finished jobs", w.must(0, again...), "Queued 0 job(s).", "Already on archive.org")
	server.stop()
	server = w.startServer(token)
	time.Sleep(3 * time.Second)
	w.nothingSentTo(refused)
	w.refusedStay(refused, "archive_refused")
	if after := w.finishedJobs(); !slices.Equal(after, before) {
		w.t.Errorf("finished jobs changed:\n%s\n\n%s", joinLines(before), joinLines(after))
	}

	w.must(0, "jobs", "add", watchURL(later))
	w.awaitJob(2*time.Minute, later, "State: done")
	w.must(0, "jobs", "retry", w.jobOf(refused[0]))
	w.awaitJob(2*time.Minute, refused[0], "State: done")
	checkItem(w, "youtube-"+refused[0], refused[0])
	w.sentOnce("youtube-" + refused[0])
	w.nothingSentTo(refused[1:])
	w.refusedStay(refused[1:], "archive_refused")
	server.stop()
}

// TestUpgradeFromTheReleasedProgram starts the new program with the jobs of the released one.
func TestUpgradeFromTheReleasedProgram(t *testing.T) {
	journey(t, 10*time.Minute, func(w *world) {
		refused, finished := []string{"refusedOld1", "refusedOld2"}, []string{"finishedOl1", "finishedOl2", "finishedOl3"}
		w.leaveOldDatabase(
			oldJob{id: finished[0], state: "done"},
			oldJob{id: finished[1], state: "done", kind: "extras_incomplete", message: "the chat is missing"},
			refusedJob(refused[0], refusedBusy),
			oldJob{id: finished[2], state: "skipped", kind: "already_archived", message: "already archived"},
			refusedJob(refused[1], refusedBusy),
		)
		upgraded(w, refused, finished)
	})
}

// TestUpgradeWithASpamVerdict: the released program had stored the verdict. The new one sends
// nothing at all, and says why, until the owner decides.
func TestUpgradeWithASpamVerdict(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const spam, other = "refusedOld1", "laterVideo1"
		w.leaveOldDatabase(refusedJob(spam, refusedSpam))
		w.site.publish(video{id: other, title: "Another video"})
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		server := w.startServer()
		w.must(0, "jobs", "add", watchURL(other))
		time.Sleep(3 * time.Second)
		w.expect("the list", w.must(0, "jobs", "list"), "Nothing is sent to archive.org now", "yt2aorg jobs retry "+w.jobOf(spam))
		w.awaitJob(time.Minute, other, "State: queued")
		if n := w.archive.count("PUT "); n != 0 {
			t.Errorf("%d uploads during the hold", n)
		}
		w.must(0, "jobs", "cancel", w.jobOf(spam))
		w.awaitJob(2*time.Minute, other, "State: done")
		w.nothingSentTo([]string{spam})
		server.stop()
	})
}
