//go:build journeys && linux

package journeys

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite" // the program's own database driver
)

// TestPausedQueue adds several videos in the chat, and then YouTube asks for a
// bot check. On 2026-12-23 that stopped a queue of 61 videos for two hours and
// nobody was told.
func TestPausedQueue(t *testing.T) {
	journey(t, 6*time.Minute, func(w *world) {
		ids := []string{"pauseVid__1", "pauseVid__2", "pauseVid__3"}
		blocked := func(problem string) {
			for i, id := range ids {
				w.site.publish(video{id: id, title: fmt.Sprintf("Waiting %d", i+1), problem: problem})
			}
		}
		blocked("")
		w.saveKeys(secretKey)
		w.writeConfig(append(quickServer(), "telegram:", "  users:",
			fmt.Sprintf("    - {id: %d, role: admin}", admin), fmt.Sprintf("    - {id: %d, role: user}", member))...)
		const token = "YT2AORG_TELEGRAM_TOKEN=" + botToken
		server := w.startServer(token)
		previews := make([]message, len(ids))
		for i, id := range ids {
			w.telegram.say(member, watchURL(id))
			w.eventually(time.Minute, "a preview", func() (err error) {
				if previews[i], err = w.telegram.find(member, fmt.Sprintf("Waiting %d", i+1)); err == nil {
					_, err = previews[i].archiveButton()
				}
				return err
			})
		}
		blocked("Sign in to confirm you’re not a bot. Use --cookies-from-browser or --cookies for the authentication.")
		for _, preview := range previews {
			w.pressArchive(member, preview)
		}

		const paused = "youtube.com asked for a bot check or for fewer requests, so this server does not contact it before"
		w.eventually(time.Minute, "the news about the pause", func() error {
			_, err := w.telegram.find(member, paused)
			return err
		})
		w.eventually(time.Minute, "three waiting jobs", func() error {
			if waiting := strings.Count(w.must(0, "jobs", "list"), "\tqueued\t"); waiting != len(ids) {
				return fmt.Errorf("%d jobs wait", waiting)
			}
			return nil
		})
		time.Sleep(2 * time.Second) // every job was looked at by now
		if told := w.messagesWith(member, paused); told != 1 {
			t.Errorf("the member was told %d times", told)
		}
		news, _ := w.telegram.find(member, paused)
		w.expect("the news", news.text, "continue by themselves", "yt2aorg sessions add cookies.txt --site youtube.com", " UTC (in ")
		if len(w.telegram.chat(admin)) > 0 {
			t.Errorf("the admin got messages about the jobs of somebody else: %+v", w.telegram.chat(admin))
		}
		list := w.must(0, "jobs", "list")
		w.expect("jobs list", list, "Paused until 20", "all jobs of youtube.com", "asked for a bot check", "continue by themselves")
		w.expect("the log", server.out.String(), "queue paused: the site asked for a bot check", "site=youtube.com")
		w.telegram.say(member, "/queue")
		w.eventually(time.Minute, "/queue", func() error {
			_, err := w.telegram.find(member, "All videos from youtube.com are paused until")
			return err
		})
		requests := w.site.count("GET metadata")
		server.stop()

		// A restart changes nothing.
		server = w.startServer(token)
		w.expect("the log after a restart", server.out.String(), "queue still paused", "site=youtube.com")
		time.Sleep(2 * time.Second)
		if told := w.messagesWith(member, paused); told != 1 {
			t.Errorf("the member was told %d times after the restart", told)
		}
		if w.site.count("GET metadata") != requests {
			t.Error("the server asked the site again during the pause")
		}
		server.stop()

		// The pause ends, and YouTube is content.
		w.endPause()
		blocked("")
		server = w.startServer(token)
		w.eventually(2*time.Minute, "three finished jobs", func() error {
			if finished := strings.Count(w.must(0, "jobs", "list"), "\tdone\t"); finished != len(ids) {
				return fmt.Errorf("%d jobs are done", finished)
			}
			return nil
		})
		for _, id := range ids {
			checkItem(w, "youtube-"+id, id)
		}
		const resumed = "The queue goes on: youtube.com answers again."
		if told := w.messagesWith(member, resumed); told != 1 {
			t.Errorf("the member was told %d times that the queue goes on: %+v", told, w.telegram.chat(member))
		}
		if strings.Contains(w.must(0, "jobs", "list"), "Paused until") {
			t.Error("jobs list still shows the pause")
		}
		server.stop()
	})
}

func (w *world) messagesWith(user int64, text string) int {
	count := 0
	for _, m := range w.telegram.chat(user) {
		if strings.Contains(m.text, text) {
			count++
		}
	}
	return count
}

// endPause makes the hours of a pause pass while the server is off. No setting
// shortens them, so the journey changes the times in the database.
func (w *world) endPause() {
	w.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(w.home, ".local", "share", "yt2aorg", "jobs.sqlite"))
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	over := time.Now().Add(-time.Second).UTC().Format("2006-01-02T15:04:05.000000000Z07:00")
	for _, change := range []string{
		`UPDATE site_cooldowns SET not_before = ?`,
		`UPDATE jobs SET not_before = ? WHERE state = 'queued'`,
	} {
		result, err := db.ExecContext(w.t.Context(), change, over)
		if err != nil {
			w.t.Fatal(err)
		}
		if changed, err := result.RowsAffected(); err != nil || changed == 0 {
			w.t.Fatalf("%s: %d rows, %v", change, changed, err)
		}
	}
}
