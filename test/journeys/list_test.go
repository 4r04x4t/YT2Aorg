//go:build journeys && linux

package journeys

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestListWithBrokenVideo archives a list from a file. The second video cannot
// be downloaded. The others must be archived, and the disk must never hold
// more than one video.
func TestListWithBrokenVideo(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		ids := []string{"listVideo_1", "listVideo_2", "listVideo_3"}
		w.site.publish(
			video{id: ids[0], title: "One"},
			video{id: ids[1], title: "Two", files: []string{"gone.mp4"}},
			video{id: ids[2], title: "Three"},
		)
		w.saveKeys(secretKey)
		list := "# my list\n"
		for _, id := range ids {
			list += watchURL(id) + "\n"
		}
		if err := os.WriteFile(filepath.Join(w.home, "links.txt"), []byte(list), 0o600); err != nil {
			t.Fatal(err)
		}

		refused := w.must(1, "archive", "--batch-file", "links.txt")
		w.expect("a list without a collection", refused, "--collection", "your own collection", "opensource_movies", "test_collection")
		if w.site.count("GET") > 0 {
			t.Error("the refused list was looked up")
		}
		// Whoever only wants to see the plan does not need one yet.
		plan := w.must(0, "archive", "--dry-run", "--batch-file", "links.txt")
		w.expect("the plan", plan, "3 planned", "only a plan", "--collection", "test_collection")
		if w.site.count("GET media") > 0 || len(w.archive.identifiers()) > 0 {
			t.Error("the plan downloaded or uploaded something")
		}

		most := w.watchDisk()
		report := w.must(3, "archive", "--batch-file", "links.txt", "--collection", "test_collection")
		if videos := most(); len(videos) > 1 {
			t.Errorf("the disk held %d videos at the same time: %v", len(videos), videos)
		}
		w.expect("the report", report, "2 done", "1 failed", "youtube-"+ids[1],
			"https://archive.org/details/youtube-"+ids[0], "https://archive.org/details/youtube-"+ids[2])
		if got := w.archive.identifiers(); !slices.Equal(got, []string{"youtube-" + ids[0], "youtube-" + ids[2]}) {
			t.Errorf("archive.org has %v", got)
		}
		if left := w.leftovers(); len(left) > 0 {
			t.Errorf("files stay on the disk: %v", left)
		}
		checkItem(w, "youtube-"+ids[0], ids[0])
		checkItem(w, "youtube-"+ids[2], ids[2])
		checkOrder(w, ids)
		t.Log(report)
	})
}

// watchDisk looks at the work directory all the time. The returned function
// ends that and tells which videos were there at once at the worst moment.
func (w *world) watchDisk() func() []string {
	var (
		mu    sync.Mutex
		worst []string
	)
	look := func() {
		var videos []string
		for _, path := range w.downloads() {
			id, _, _ := strings.Cut(filepath.Base(path), ".")
			if !slices.Contains(videos, id) {
				videos = append(videos, id)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if len(videos) > len(worst) {
			worst = videos
		}
	}
	// The moment when a download starts is the one that counts most.
	w.site.mu.Lock()
	w.site.onMedia = func(string) { look() }
	w.site.mu.Unlock()
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
				look()
			}
		}
	}()
	return func() []string {
		close(stop)
		<-stopped
		return worst
	}
}

// checkOrder fails when a video was downloaded before the one before it in the
// list was uploaded.
func checkOrder(w *world, ids []string) {
	w.t.Helper()
	uploaded, downloaded := "", ""
	for _, line := range w.archive.history() {
		if strings.Contains(line, ids[0]+".mp4 -> 200") {
			uploaded = line
		}
	}
	for _, line := range w.site.history() {
		if downloaded == "" && strings.Contains(line, "media "+ids[1]) {
			downloaded = line
		}
	}
	// Both lines start with the time of day.
	if uploaded == "" || downloaded == "" || uploaded > downloaded {
		w.t.Errorf("the second video was downloaded before the first was uploaded:\n%s\n%s", uploaded, downloaded)
	}
}
