package ytdlp

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// box makes one MP4 box.
func box(kind string, content ...[]byte) []byte {
	body := bytes.Join(content, nil)
	return append(binary.BigEndian.AppendUint32(nil, uint32(8+len(body))), append([]byte(kind), body...)...) //nolint:gosec // G115: small test data
}

// largeBox is a box that gives its size in 64 bits.
func largeBox(kind string, body []byte) []byte {
	head := append(binary.BigEndian.AppendUint32(nil, 1), kind...)
	return append(binary.BigEndian.AppendUint64(head, uint64(16+len(body))), body...)
}

// movieHeader is mvhd with a length in the short or the long form.
func movieHeader(version byte, length uint64) []byte {
	if version == 0 {
		body := make([]byte, 100)
		binary.BigEndian.PutUint32(body[16:], uint32(length)) //nolint:gosec // G115: small test data
		return box("mvhd", body)
	}
	body := make([]byte, 112)
	body[0] = version
	binary.BigEndian.PutUint64(body[24:], length)
	return box("mvhd", body)
}

func fragmentLengthBox(length uint32) []byte {
	return box("mehd", make([]byte, 4), binary.BigEndian.AppendUint32(nil, length))
}

// fragmentedFile is a file as Twitch delivers it: no length, media in pieces.
func fragmentedFile(pieces ...string) []byte {
	file := append(box("ftyp", []byte("iso6")), box("moov", movieHeader(0, 0), box("mvex", box("trex", make([]byte, 24))))...)
	for _, piece := range pieces {
		file = append(append(file, box("moof", make([]byte, 40))...), box("mdat", []byte(piece))...)
	}
	return file
}

func wholeFile(media string) []byte {
	return slices.Concat(box("ftyp", []byte("isom")), box("moov", movieHeader(0, 9000)), box("mdat", []byte(media)))
}

func TestReadMP4(t *testing.T) {
	t.Parallel()
	mvex := box("mvex", box("trex", make([]byte, 24)))
	for name, tc := range map[string]struct {
		file []byte
		want mp4Shape
	}{
		"in one piece":               {wholeFile("media"), mp4Shape{length: true, media: 5}},
		"long header":                {append(box("moov", movieHeader(1, 1<<33)), largeBox("mdat", []byte("media"))...), mp4Shape{length: true, media: 5}},
		"in pieces":                  {fragmentedFile("one", "three"), mp4Shape{fragments: true, media: 8}},
		"in pieces, with its length": {append(box("moov", movieHeader(0, 0), box("mvex", fragmentLengthBox(9))), box("mdat", []byte("x"))...), mp4Shape{fragments: true, length: true, media: 1}},
		"length is marked unknown":   {box("moov", movieHeader(0, 1<<32-1), mvex), mp4Shape{fragments: true}},
		"last box to the end":        {append(wholeFile("a"), append(make([]byte, 4), "mdatrest"...)...), mp4Shape{length: true, media: 5}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "v.mp4")
			if err := os.WriteFile(path, tc.file, 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := readMP4(path)
			if err != nil || got != tc.want {
				t.Errorf("readMP4() = %+v, %v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestReadMP4RefusesOtherFiles(t *testing.T) {
	t.Parallel()
	for name, file := range map[string][]byte{
		"MPEG-TS":            bytes.Repeat([]byte{0x47, 0x40, 0x11, 0x10}, 100),
		"cut off":            fragmentedFile("one")[:90],
		"a few bytes":        {0, 0, 0},
		"size below header":  append(binary.BigEndian.AppendUint32(nil, 4), "moov"...),
		"size beyond int64":  append(append(binary.BigEndian.AppendUint32(nil, 1), "moov"...), bytes.Repeat([]byte{0xff}, 8)...),
		"short movie header": box("moov", box("mvhd", make([]byte, 6))),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "v.mp4")
			if err := os.WriteFile(path, file, 0o600); err != nil {
				t.Fatal(err)
			}
			if got, err := readMP4(path); err == nil {
				t.Errorf("readMP4() = %+v, want an error", got)
			}
		})
	}
}

func TestRepackage(t *testing.T) {
	t.Parallel()
	pieces := fragmentedFile("one", "three")
	for name, tc := range map[string]struct {
		file     string
		content  []byte
		mode     domain.StreamMode
		ffmpeg   fakeFFmpegConfig
		want     []byte
		runs     bool
		warnings int
	}{
		"in pieces":             {file: "v1.mp4", content: pieces, ffmpeg: fakeFFmpegConfig{Output: wholeFile("onethree")}, want: wholeFile("onethree"), runs: true},
		"sound only":            {file: "v1.M4A", content: pieces, ffmpeg: fakeFFmpegConfig{Output: wholeFile("onethree")}, want: wholeFile("onethree"), runs: true},
		"in one piece":          {file: "v1.mp4", content: wholeFile("media"), want: wholeFile("media")},
		"kept as delivered":     {file: "v1.f1.mp4", content: pieces, mode: domain.StreamsSeparate, want: pieces},
		"another container":     {file: "v1.webm", content: pieces, want: pieces},
		"not an MP4 inside":     {file: "v1.mp4", content: []byte("G@"), want: []byte("G@")},
		"media would be lost":   {file: "v1.mp4", content: pieces, ffmpeg: fakeFFmpegConfig{Output: wholeFile("onethre")}, want: pieces, runs: true, warnings: 1},
		"still without length":  {file: "v1.mp4", content: pieces, ffmpeg: fakeFFmpegConfig{Output: pieces}, want: pieces, runs: true, warnings: 1},
		"ffmpeg fails":          {file: "v1.mp4", content: pieces, ffmpeg: fakeFFmpegConfig{Output: []byte("part"), Exit: 1, Stderr: "No space left on device"}, want: pieces, runs: true, warnings: 1},
		"ffmpeg writes nothing": {file: "v1.mp4", content: pieces, want: pieces, runs: true, warnings: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, logs := t.TempDir(), t.TempDir()
			path := filepath.Join(dir, tc.file)
			if err := os.WriteFile(path, tc.content, 0o600); err != nil {
				t.Fatal(err)
			}
			tc.ffmpeg.Log = filepath.Join(logs, "log")
			var warnings []string
			dl := ports.Download{Files: []domain.File{{Name: tc.file, Path: path, Size: int64(len(tc.content))}}}
			err := repackageRunner(t, logs, tc.ffmpeg).repackage(t.Context(), dl, tc.mode, func(text string) { warnings = append(warnings, text) })
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path) //nolint:gosec // test path
			if err != nil || !bytes.Equal(got, tc.want) {
				t.Errorf("file = %q, %v, want %q", got, err, tc.want)
			}
			if dl.Files[0].Size != int64(len(tc.want)) {
				t.Errorf("size = %d, want %d", dl.Files[0].Size, len(tc.want))
			}
			if len(warnings) != tc.warnings {
				t.Errorf("warnings = %q, want %d", warnings, tc.warnings)
			}
			if _, err := os.Stat(tc.ffmpeg.Log); (err == nil) != tc.runs {
				t.Errorf("ffmpeg ran: %v, want %v", err == nil, tc.runs)
			}
			if left, _ := os.ReadDir(dir); len(left) != 1 {
				t.Errorf("%d files are left, want only the video", len(left))
			}
		})
	}
}

// The media is only moved to a new container: never encoded, never cut.
func TestRepackageArguments(t *testing.T) {
	t.Parallel()
	args := strings.Join(repackageArgs("/in/v.mp4", "/in/new.mp4"), " ")
	for _, want := range []string{"-i /in/v.mp4", "-map 0", "-c copy", "-movflags +faststart"} {
		if !strings.Contains(args, want) {
			t.Errorf("arguments %q lack %q", args, want)
		}
	}
	if !strings.HasSuffix(args, " /in/new.mp4") {
		t.Errorf("arguments %q do not end with the new file", args)
	}
}

func TestRepackageStopsWithTheJob(t *testing.T) {
	t.Parallel()
	dir, logs := t.TempDir(), t.TempDir()
	path := filepath.Join(dir, "v1.mp4")
	if err := os.WriteFile(path, fragmentedFile("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	dl := ports.Download{Files: []domain.File{{Name: "v1.mp4", Path: path}}}
	if err := repackageRunner(t, logs, fakeFFmpegConfig{}).repackage(ctx, dl, domain.StreamsMux, func(string) { t.Error("a stop is not a warning") }); err == nil {
		t.Error("repackage() = nil after the job was stopped")
	}
}

// repackageRunner is a Runner with an imitation of ffmpeg.
func repackageRunner(t *testing.T, dir string, cfg fakeFFmpegConfig) *Runner {
	t.Helper()
	if cfg.Log == "" {
		cfg.Log = filepath.Join(dir, "log")
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "ffmpeg.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return New(Options{FFmpegBinary: os.Args[0], Env: append(os.Environ(), fakeFFmpegEnv+"="+path)})
}
