//go:build journeys && linux

package journeys

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The tests in this file check the checks: a journey that passes proves
// nothing when it would also pass with a broken item.

// TestItemCheck archives a video, and then damages the item in every way that
// the check has to notice.
func TestItemCheck(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const id, identifier = "itemCheck_1", "youtube-itemCheck_1"
		w.site.publish(video{id: id, title: "Checked"})
		w.saveKeys(secretKey)
		w.must(0, "archive", watchURL(id))
		if err := w.itemError(identifier, id); err != nil {
			t.Fatalf("a good item: %v", err)
		}
		good := w.archive.items[identifier]
		for _, damage := range []struct {
			what, noticed string
			do            func(*item)
		}{
			{"no video", "without " + id + ".mp4", func(i *item) {
				i.files = slices.DeleteFunc(i.files, func(f *storedFile) bool { return f.name == id+".mp4" })
			}},
			{"half a video", "play", func(i *item) {
				i.store(&storedFile{name: id + ".mp4", body: good.file(id + ".mp4").body[:60_000]})
			}},
			{"another video", "lasts", func(i *item) {
				i.store(&storedFile{name: id + ".mp4", body: w.shortened(good.file(id+".mp4").body, "3")})
			}},
			{"no subtitles", "the files are", func(i *item) {
				i.files = slices.DeleteFunc(i.files, func(f *storedFile) bool { return f.name == id+".en.vtt" })
			}},
			{"done before the listing", "did not wait", func(i *item) { i.listed = i.listed[1:] }},
			{"another title", "metadata title", func(i *item) { i.metadata = map[string][]string{"title": {"Other"}} }},
		} {
			damaged := *good
			damaged.files, damaged.listed = slices.Clone(good.files), slices.Clone(good.listed)
			damage.do(&damaged)
			w.archive.items[identifier] = &damaged
			err := w.itemError(identifier, id)
			if err == nil || !strings.Contains(err.Error(), damage.noticed) {
				t.Errorf("%s: the check says %v", damage.what, err)
			}
		}
	})
}

// shortened returns the first seconds of an MP4 file as a complete file.
func (w *world) shortened(body []byte, seconds string) []byte {
	w.t.Helper()
	source, target := filepath.Join(w.dir, "whole.mp4"), filepath.Join(w.dir, "short.mp4")
	if err := os.WriteFile(source, body, 0o600); err != nil {
		w.t.Fatal(err)
	}
	if err := ffmpeg(w.dir, "-i", source, "-t", seconds, "-c", "copy", target); err != nil {
		w.t.Fatal(err)
	}
	short, err := os.ReadFile(target) // #nosec G304 -- written above
	if err != nil {
		w.t.Fatal(err)
	}
	return short
}

// TestRecordingCheck cuts the live stream into parts like a recorder that was
// interrupted, with and without mistakes.
func TestRecordingCheck(t *testing.T) {
	journey(t, 3*time.Minute, func(w *world) {
		const fragments = liveLength / liveFragment
		whole := span{0, fragments}
		for _, recording := range []struct {
			what    string
			parts   []span
			noticed string // "" when nothing is wrong
		}{
			{"the whole stream", []span{whole}, ""},
			{"three parts", []span{{0, 4}, {4, 7}, {7, fragments}}, ""},
			{"ten seconds again after an interruption", []span{{0, 8}, {3, fragments}}, ""},
			{"the first half twice", []span{{0, 6}, {0, 6}}, "nothing new"},
			{"a lost part", []span{{0, 5}, {6, fragments}}, "is missing from second 10.0 to 12.0"},
			{"too much again", []span{{0, 10}, {1, fragments}}, "repeats 18.0 seconds"},
			{"no beginning", []span{{1, fragments}}, "is missing from second 0.0"},
			{"no end", []span{{0, fragments - 1}}, "ends after 22.0"},
			{"nothing", nil, "ends after 0.0"},
		} {
			var parts []string
			for i, part := range recording.parts {
				parts = append(parts, w.cutStream(fmt.Sprintf("%s-%d.mkv", strings.ReplaceAll(recording.what, " ", "-"), i), part, part))
			}
			checkVerdict(t, recording.what, wholeStream(parts), recording.noticed)
		}
		checkVerdict(t, "the sound of another moment", wholeStream([]string{w.cutStream("shifted.mkv", span{0, 6}, span{6, fragments})}), "the sound of second")
		checkVerdict(t, "half of the sound", wholeStream([]string{w.cutStream("silent.mkv", whole, span{0, 6})}), "of the sound of second 12 are there")
		hole := w.cutStream("joined.mkv", span{0, 3}, span{0, 3}, span{5, fragments}, span{5, fragments})
		checkVerdict(t, "a hole inside a part", wholeStream([]string{hole}), "after the picture of second 5.96 comes that of second 10.00")
	})
}

func checkVerdict(t *testing.T, what string, got error, noticed string) {
	t.Helper()
	if noticed == "" && got != nil || noticed != "" && (got == nil || !strings.Contains(got.Error(), noticed)) {
		t.Errorf("%s: the check says %v, want %q", what, got, noticed)
	}
}

// span is a range of fragments, without the last one.
type span struct{ from, to int }

// cutStream makes a file from the pictures of one span and the sound of
// another. More pairs of spans follow without a pause.
func (w *world) cutStream(name string, spans ...span) string {
	w.t.Helper()
	media := filepath.Join(w.kit, mediaDir, liveDir)
	var pictures, sound bytes.Buffer
	for i, s := range spans {
		target, track := &pictures, "0"
		if i%2 == 1 {
			target, track = &sound, "1"
		}
		if i < 2 {
			w.appendFile(target, filepath.Join(media, "init-"+track+".m4s"))
		}
		for n := s.from; n < s.to; n++ {
			w.appendFile(target, filepath.Join(media, fmt.Sprintf("chunk-%s-%05d.m4s", track, n+1)))
		}
	}
	for file, content := range map[string]*bytes.Buffer{"pictures.mp4": &pictures, "sound.mp4": &sound} {
		if err := os.WriteFile(filepath.Join(w.dir, file), content.Bytes(), 0o600); err != nil {
			w.t.Fatal(err)
		}
	}
	if err := ffmpeg(w.dir, "-i", "pictures.mp4", "-i", "sound.mp4", "-map", "0:v", "-map", "1:a", "-c", "copy", "-y", name); err != nil {
		w.t.Fatal(err)
	}
	return filepath.Join(w.dir, name)
}

func (w *world) appendFile(target *bytes.Buffer, path string) {
	w.t.Helper()
	content, err := os.ReadFile(path) // #nosec G304 -- file of the kit
	if err != nil {
		w.t.Fatal(err)
	}
	target.Write(content)
}

// TestResultIsNotStored runs the documented command without -count=1. If Go
// kept the result, it would repeat it after the program has changed.
func TestResultIsNotStored(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	commands := [][]string{{self, "-test.run=^$", "-test.testlogfile=" + filepath.Join(t.TempDir(), "log")}}
	if _, err := os.Stat("main_test.go"); err == nil { // started by go test, not on its own
		commands = append(commands, []string{"go", "test", "-tags", "journeys", "-run", "^$", "."})
	}
	for _, command := range commands {
		cmd := exec.CommandContext(t.Context(), command[0], command[1:]...) // #nosec G204 -- fixed commands
		cmd.Env = append(os.Environ(), "GOFLAGS=")
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "add -count=1") {
			t.Errorf("%v: %v\n%s", command, err, out)
		}
	}
}
