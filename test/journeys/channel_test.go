//go:build journeys && linux

package journeys

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// TestWholeChannel archives a channel once. It has no Shorts and no Live tab.
func TestWholeChannel(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		ids := []string{"tabVideo__1", "tabVideo__2"}
		w.saveKeys(secretKey)
		w.writeConfig("rate_limit: {sleep_requests: 0s, sleep_min: 0s, sleep_max: 0s}")
		w.site.publish(video{id: ids[0], title: "One"}, video{id: ids[1], title: "Two"})
		w.site.openChannel("@journeys", ids...)
		w.expect("no collection", w.must(1, "archive", "@journeys"), "--collection", "opensource_movies")
		w.expect("the channel", w.must(0, "archive", "--collection", collection, "@journeys"), "2 done", "0 failed")
		for _, id := range ids {
			checkItem(w, "youtube-"+id, id)
		}
		again := w.must(0, "archive", "--collection", collection, "@journeys")
		if skipped := strings.Count(again, "(already archived)"); skipped != len(ids) {
			t.Errorf("%d of %d videos are reported as already archived:\n%s", skipped, len(ids), again)
		}
	})
}

// TestWatchedChannel adds a channel, and a video that appears later is
// archived without any further command.
func TestWatchedChannel(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const old, fresh = "chanVideo_1", "chanVideo_2"
		w.saveKeys(secretKey)
		w.writeConfig(quickServer()...)
		w.site.publish(video{id: old, title: "Before", published: time.Now().Add(-48 * time.Hour)})
		channel := w.site.openChannel("@journeys", old)

		w.expect("no collection", w.must(1, "channels", "add", "https://"+youtubeHost+"/@journeys"), "--collection", "opensource_movies")
		added := w.must(0, "channels", "add", "https://"+youtubeHost+"/@journeys", "--collection", collection, "--interval", "5s")
		w.expect("channels add", added, channelID)
		w.expect("channels list", w.must(0, "channels", "list"), channelID, collection)

		server := w.startServer()
		w.eventually(time.Minute, "the first look at the feed", func() error {
			return contains(joinLines(w.site.history()), "GET feed")
		})
		time.Sleep(5 * time.Second)
		w.site.publish(video{id: fresh, title: "After", published: time.Now()})
		w.site.mu.Lock()
		channel.videos = slices.Insert(channel.videos, 0, fresh)
		w.site.mu.Unlock()
		w.eventually(2*time.Minute, "the new video on archive.org", func() error {
			return contains(joinLines(w.archive.stored("youtube-"+fresh)), fresh+".mp4")
		})
		w.eventually(time.Minute, "a finished job", func() error { return contains(w.must(0, "jobs", "list"), "\tdone\t") })
		checkItem(w, "youtube-"+fresh, fresh)
		server.stop()
	})
}
