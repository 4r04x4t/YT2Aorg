//go:build journeys && linux

package journeys

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// TestTwitchFootageCheck checks the check: it makes files out of the pieces of the
// Twitch film, with and without mistakes.
func TestTwitchFootageCheck(t *testing.T) {
	journey(t, 4*time.Minute, func(w *world) {
		const late = 26 // pieces, after the 24 seconds that one half of a picture can count
		want := pictures(span{late, late + 4})
		withBreak := pictures(span{late, late + 2}, span{late + 4, late + 6})
		for _, recording := range []struct {
			what    string
			files   []string
			want    []int
			noticed string // "" when nothing is wrong
		}{
			{"one file", []string{w.film("one", pieceNames(span{late, late + 4})...)}, want, ""},
			{"a part again", []string{w.film("begin", pieceNames(span{late, late + 3})...), w.film("again", pieceNames(span{late + 2, late + 4})...)}, want, ""},
			{"a part again that begins with sound", []string{w.film("begin3", pieceNames(span{late, late + 2})...), w.cut("one.mkv", "0.5")}, want, ""},
			{"a beginning without pictures", []string{w.cut("one.mkv", "0.5")}, pictures(span{late + 1, late + 4}), "there is the sound of second 52 without pictures"},
			{"too much again", []string{w.film("begin2", pieceNames(span{late, late + 3})...), w.film("again2", pieceNames(span{late, late + 4})...)}, want, "repeats 6.0 seconds"},
			{"no end", []string{w.film("short", pieceNames(span{late, late + 3})...)}, want, "6.0 of 8.0 seconds"},
			{"no beginning", []string{w.film("late", pieceNames(span{late + 1, late + 4})...)}, want, "missing from second 52.00 to 54.00"},
			{"another sound before the pictures", []string{w.film("begin4", pieceNames(span{late, late + 2})...), w.wrongBefore("late.mkv", "piece3.ts")}, want, "the sound is that of second 6"},
			{"another broadcast", []string{w.film("other", pieceNames(span{1, 5})...)}, want, "begins with second 2.00"},
			{"a hole that nobody knows of", []string{w.film("hole", pieceNames(span{late, late + 2}, span{late + 3, late + 4})...)}, want, "after the picture of second 55.96 comes that of second 58.00"},
			{"a break that is left out", []string{w.film("break", pieceNames(span{late, late + 2}, span{late + 4, late + 6})...)}, withBreak, ""},
			{"advertising", []string{w.film("ads", "piece26.ts", "piece27.ts", "ad0.ts", "piece30.ts", "piece31.ts")}, withBreak, "comes that of second"},
			{"sound that is late", []string{w.shifted("one.mkv", "0.4")}, want, "the sound is that of second"},
			{"a break that is closed up", []string{w.closedUp("break.mkv")}, withBreak, "seconds too late"},
		} {
			checkVerdict(t, recording.what, showsFilm(recording.files, recording.want, 3), recording.noticed)
		}
	})
}

func pieceNames(spans ...span) []string {
	var names []string
	for _, s := range spans {
		for n := s.from; n < s.to; n++ {
			names = append(names, fmt.Sprintf("piece%d.ts", n))
		}
	}
	return names
}

// film puts pieces into one file without converting them.
func (w *world) film(name string, pieces ...string) string {
	w.t.Helper()
	list := ""
	for _, piece := range pieces {
		content, err := os.ReadFile(filepath.Join(w.kit, mediaDir, twitchDir, piece)) // #nosec G304 -- file of the kit
		if err != nil {
			w.t.Fatal(err)
		}
		list += string(content)
	}
	source := filepath.Join(w.dir, name+".ts")
	if err := os.WriteFile(source, []byte(list), 0o600); err != nil { // #nosec G703 -- the test's own directory
		w.t.Fatal(err)
	}
	return w.convert(name+".mkv", "-dts_delta_threshold", "1000000", "-i", source, "-c", "copy")
}

// cut starts a copy in the middle of a piece, like a recorder that goes on: the
// pictures begin with the next one that stands on its own.
func (w *world) cut(name, from string) string {
	return w.convert("cut-"+from+"-"+name, "-i", filepath.Join(w.dir, name), "-ss", from, "-c", "copy")
}

// wrongBefore puts the sound of another piece before the first picture of a file.
func (w *world) wrongBefore(name, piece string) string {
	return w.convert("wrong-"+name, "-i", filepath.Join(w.dir, name), "-i", filepath.Join(w.kit, mediaDir, twitchDir, piece),
		"-itsoffset", strconv.Itoa(twitchPiece), "-i", filepath.Join(w.dir, name), "-filter_complex", "[1:a][0:a]concat=n=2:v=0:a=1[a]",
		"-map", "2:v", "-map", "[a]", "-c:v", "copy", "-c:a", "aac")
}

// shifted delays the sound of a file.
func (w *world) shifted(name, seconds string) string {
	path := filepath.Join(w.dir, name)
	return w.convert("shifted-"+name, "-i", path, "-itsoffset", seconds, "-i", path, "-map", "0:v", "-map", "1:a", "-c", "copy")
}

// closedUp shows pictures and sound without the pause between them.
func (w *world) closedUp(name string) string {
	return w.convert("closed-"+name, "-i", filepath.Join(w.dir, name), "-vf", fmt.Sprintf("setpts=N/%d/TB", liveRate), "-af", "asetpts=N/SR/TB",
		"-fps_mode", "passthrough", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac")
}

func (w *world) convert(name string, args ...string) string {
	w.t.Helper()
	if err := ffmpeg(w.dir, append(args, "-y", name)...); err != nil {
		w.t.Fatal(err)
	}
	return filepath.Join(w.dir, name)
}
