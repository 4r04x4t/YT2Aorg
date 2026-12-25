//go:build journeys && linux

package journeys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestFirstVideo is the getting-started guide: set up with keys, check, try a
// dry run, archive one video, and run the same command again.
func TestFirstVideo(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const id = "firstVideo1"
		w.site.publish(video{id: id, title: "Első videó & <tests>"})
		w.archive.listDelay, w.archive.sumDelay = 4*time.Second, 50*time.Second
		w.archive.searchDelay = time.Hour
		w.archive.busy = 1

		setup := w.runWith([]string{"IA_ACCESS_KEY_ID=" + accessKey, "IA_SECRET_ACCESS_KEY=" + secretKey},
			"setup", "--non-interactive", "--save-keys")
		if setup.code != 0 {
			t.Fatalf("setup: exit code %d\n%s", setup.code, setup.output)
		}
		w.expect("setup", setup.output, "Keys saved to", "yt2aorg is ready.")
		if len(w.github.requests()) < 4 {
			t.Errorf("setup installed yt-dlp and Deno with the requests %v", w.github.requests())
		}
		if strings.Contains(setup.output, secretKey) {
			t.Error("setup shows the secret key")
		}
		if mode := fileMode(t, filepath.Join(w.home, ".config", "internetarchive", "ia.ini")); mode != 0o600 {
			t.Errorf("the file with the keys has mode %o", mode)
		}
		w.expect("check", w.must(0, "check"), "yt-dlp", "ffmpeg", "Internet Archive keys", "yt2aorg is ready.")

		plan := w.must(0, "archive", "--dry-run", watchURL(id))
		w.expect("dry run", plan, "planned", "youtube-"+id, "1 planned")
		if w.site.count("media") > 0 || len(w.archive.identifiers()) > 0 {
			t.Error("the dry run downloaded or uploaded something")
		}

		done := w.must(0, "archive", watchURL(id))
		w.expect("archive", done, "https://archive.org/details/youtube-"+id, "1 done")
		checkItem(w, "youtube-"+id, id)
		if left := w.leftovers(); len(left) > 0 {
			t.Errorf("files stay on the disk: %v", left)
		}

		downloads := w.site.count("media")
		w.expect("the same video again", w.must(0, "archive", watchURL(id)), "already archived", "1 skipped")
		if w.site.count("media") != downloads {
			t.Error("the video was downloaded again")
		}
	})
}

func fileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	stat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return stat.Mode().Perm()
}
