//go:build journeys && linux

package journeys

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const (
	botCheck = "Sign in to confirm you\u2019re not a bot"
	removed  = "Video unavailable. This video has been removed by the uploader"
)

// looks counts how often the site was asked for the page of a video.
func (w *world) looks(id string) int { return w.site.count("GET metadata of " + id) }

// putOnArchive gives archive.org a video that somebody else has uploaded.
func (w *world) putOnArchive(id string) {
	w.archive.mu.Lock()
	defer w.archive.mu.Unlock()
	w.archive.items["youtube-"+id] = &item{
		created:  time.Now().Add(-time.Hour),
		metadata: map[string][]string{"originalurl": {watchURL(id)}, "title": {"Archived earlier"}},
		files:    []*storedFile{{name: id + ".mp4", body: []byte("video"), sum: strings.Repeat("d", 32), stored: time.Now().Add(-time.Hour)}},
	}
}

// TestArchivedVideosAreSkippedAtOnce archives a channel of which archive.org has
// a part. The user sees it at once, the site gets no request about these videos,
// and nobody waits for the pause between two videos.
func TestArchivedVideosAreSkippedAtOnce(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const gone, first, last = "goneVideo_1", "skipVideo_0", "skipVideo_7"
		w.saveKeys(secretKey)
		w.writeConfig("rate_limit: {sleep_requests: 0s, sleep_min: 1h, sleep_max: 1h}")
		var ids []string
		for n := range 8 {
			id := fmt.Sprintf("skipVideo_%d", n)
			ids = append(ids, id)
			w.site.publish(video{id: id, title: "Number " + id})
			if id != last {
				w.putOnArchive(id)
			}
		}
		w.site.openChannel("@journeys", ids...)
		// The hour between two videos would end this journey.
		out := w.must(0, "archive", "--collection", collection, "@journeys")
		w.expect("the channel", out, "7 of 8 videos are on archive.org already", "1 done", "7 skipped", "0 failed")
		checkItem(w, "youtube-"+last, last)
		for _, id := range ids[:7] {
			if w.looks(id) > 0 {
				t.Errorf("the site was asked about %s, which archive.org has", id)
			}
		}

		// A video that its site has removed is archived all the same.
		w.site.publish(video{id: gone, title: "Gone", problem: removed})
		w.putOnArchive(gone)
		w.expect("a removed video", w.must(0, "archive", "https://youtu.be/"+gone), "already archived", "https://archive.org/details/youtube-"+gone, "1 skipped")
		w.expect("jobs add", w.must(0, "jobs", "add", "--collection", collection, "https://youtu.be/"+gone, "@journeys"),
			"Queued 0 job(s).", "9 videos", "https://archive.org/details/youtube-"+first)
		if w.looks(gone) > 0 {
			t.Error("the site was asked about the removed video")
		}
	})
}

// TestArchivedVideosDuringABotCheck lets the site ask for a bot check. The queue
// waits for the site, but not with a video that is archived already.
func TestArchivedVideosDuringABotCheck(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const refused, archived, later = "botVideo__1", "botVideo__2", "botVideo__3"
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		w.site.publish(video{id: refused, title: "Refused"}, video{id: archived, title: "Archived meanwhile"})
		w.must(0, "jobs", "add", watchURL(refused), watchURL(archived))
		w.site.publish(video{id: refused, title: "Refused", problem: botCheck}, video{id: archived, title: "Archived meanwhile", problem: botCheck})
		w.putOnArchive(archived)
		before := w.looks(archived)
		server := w.startServer()
		w.eventually(time.Minute, "one job skipped and one waiting", func() error {
			list := w.must(0, "jobs", "list")
			if err := contains(list, "\tskipped\t"); err != nil {
				return err
			}
			return contains(list, "\tqueued\t")
		})
		server.stop()
		if w.looks(archived) != before {
			t.Error("the site was asked although it wanted to be left alone")
		}
		sent := w.must(0, "jobs", "add", watchURL(archived))
		w.expect("an archived link sent now", sent, "Already on archive.org")
		if strings.Contains(sent, "Paused until") {
			t.Errorf("the answer about an archived video mentions the pause:\n%s", sent)
		}
		w.site.publish(video{id: later, title: "Sent during the pause", problem: botCheck})
		w.expect("a new link sent now", w.must(0, "jobs", "add", watchURL(later)), "Queued 1 job(s).", "Paused until", "all jobs of youtube.com")
		if w.looks(later) > 0 {
			t.Error("the site was asked about a new link during its pause")
		}
	})
}

// TestRequestsPerVideo counts how often one queued video makes yt-dlp read its
// page: once to see what the link is, and once for the download.
func TestRequestsPerVideo(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const id, direct = "costVideo_1", "costVideo_2"
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		w.site.publish(video{id: id, title: "Queued"}, video{id: direct, title: "Direct"})
		w.must(0, "jobs", "add", watchURL(id))
		if looks := w.looks(id); looks != 1 {
			t.Errorf("jobs add read the page %d times, want once", looks)
		}
		server := w.startServer()
		w.waitForJob(time.Minute, "done")
		server.stop()
		if looks := w.looks(id); looks != 2 {
			t.Errorf("the page of a queued video was read %d times, want twice", looks)
		}
		checkItem(w, "youtube-"+id, id)

		w.must(0, "archive", watchURL(direct))
		if looks := w.looks(direct); looks != 1 {
			t.Errorf("archive read the page %d times, want once", looks)
		}
		checkItem(w, "youtube-"+direct, direct)
	})
}

// TestTelegramCountsArchivedVideos sends a channel to the bot. The preview says how
// many of its videos are archived, and Archive queues only the others.
func TestTelegramCountsArchivedVideos(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		ids := []string{"countVideo1", "countVideo2", "countVideo3", "countVideo4"}
		w.saveKeys(secretKey)
		w.writeConfig(append(quickServer(), "telegram:", "  users:", fmt.Sprintf("    - {id: %d, role: admin}", admin))...)
		for _, id := range ids {
			w.site.publish(video{id: id, title: "Title of " + id})
		}
		for _, id := range ids[:3] {
			w.putOnArchive(id)
		}
		w.site.openChannel("@counted", ids...)
		server := w.startServer("YT2AORG_TELEGRAM_TOKEN=" + botToken)

		w.telegram.say(admin, "https://"+youtubeHost+"/@counted/videos")
		var preview message
		w.eventually(time.Minute, "a preview that counts the archived videos", func() (err error) {
			preview, err = w.telegram.find(admin, "3 of the 4 videos are already on archive.org")
			return err
		})
		w.pressArchive(admin, preview)
		w.waitForJob(2*time.Minute, "done")
		checkItem(w, "youtube-"+ids[3], ids[3])
		for _, id := range ids[:3] {
			if w.looks(id) > 0 {
				t.Errorf("the site was asked about %s, which archive.org has", id)
			}
		}

		w.telegram.say(admin, watchURL(ids[0]))
		w.eventually(time.Minute, "the item of an archived video", func() error {
			_, err := w.telegram.find(admin, "nothing to do: https://archive.org/details/youtube-"+ids[0])
			return err
		})
		server.stop()
	})
}
