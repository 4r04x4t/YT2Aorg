package ytdlp

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	limitedPiece   = "ERROR: \r[download] Got error: HTTP Error 429: Too Many Requests. Giving up after 20 retries\n"
	forbiddenPiece = "ERROR: \r[download] Got error: HTTP Error 403: Forbidden. Giving up after 20 retries\n"
	gonePiece      = "ERROR: \r[download] Got error: HTTP Error 404: Not Found. Giving up after 20 retries\n"
	mediaProgress  = "yt2aorg-progress downloading 1024 NA NA NA NA 137\n"
	sideProgress   = "yt2aorg-progress downloading 1024 NA NA NA NA NA\n"
)

// warningLog collects warnings; Runner callbacks may run concurrently.
type warningLog struct {
	mu   sync.Mutex
	text []string
}

func (l *warningLog) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.text = append(l.text, s)
}

func (l *warningLog) joined() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.text, "\n")
}

// TestDownloadChecksEveryMediaFile covers runs that yt-dlp ends with status 0
// although the video, or a part of it, was not downloaded.
func TestDownloadChecksEveryMediaFile(t *testing.T) {
	const tooLarge = "\r[download] File is larger than max-filesize (90 bytes > 50 bytes). Aborting.\n"
	tests := []struct {
		name   string
		stdout string
		files  []string
		want   error
		text   string
	}{
		{"only a poster and danmaku", selectedReport("x.mp4") + tooLarge, []string{"x.gif", "x.danmaku.xml"}, domain.ErrNeedsSpace, "limit of 50 bytes"},
		{"nothing selected", "", []string{"x.avif"}, domain.ErrIncompleteDownload, "no video or audio"},
		{"video skipped, separate streams", selectedReport("x.fv.mp4") + tooLarge + mediaReport("x.fa.m4a"), []string{"x.fa.m4a"}, domain.ErrNeedsSpace, "limit"},
		{"video skipped, joined streams", selectedReport("x.mp4", "v", "mp4", "a", "m4a") + tooLarge, []string{"x.fa.m4a"}, domain.ErrNeedsSpace, "limit"},
		{"audio missing without a reason", mediaReport("x.fv.mp4") + selectedReport("x.fa.m4a"), []string{"x.fv.mp4"}, domain.ErrIncompleteDownload, "x.fa.m4a"},
		{"streams not joined", selectedReport("x.mp4", "hls-video", "mp4", "hls-audio", "m4a") + finishedReport("x.mp4"), []string{"x.fhls-video.mp4", "x.fhls-audio.m4a"}, domain.ErrIncompleteDownload, "x.mp4"},
		{"stream left after joining", selectedReport("x.mp4", "v", "mp4") + finishedReport("x.mp4"), []string{"x.mp4", "x.fv.mp4"}, domain.ErrIncompleteDownload, "x.fv.mp4"},
		{"reported but absent", mediaReport("x.mp4"), nil, domain.ErrIncompleteDownload, "x.mp4"},
		{"garbled reports", selectedPrefix + "x\n" + finishedPrefix + "x\n", []string{"x.mp4"}, domain.ErrIncompleteDownload, "no video or audio"},
		{"both streams there", mediaReport("x.fv.mp4") + mediaReport("x.fa.m4a"), []string{"x.fv.mp4", "x.fa.m4a"}, nil, ""},
		{"only a side file was too large", tooLarge + mediaReport("x.mp4"), []string{"x.mp4"}, nil, ""},
		{"unusual container", mediaReport("x.unknown_video"), []string{"x.unknown_video"}, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{"x.info.json": tinyInfo}
			for _, name := range tt.files {
				files[name] = "data"
			}
			r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tt.stdout, Files: files}}, Options{})
			dl, err := r.Download(t.Context(), videoURL, t.TempDir(), domain.FetchOptions{MaxFilesize: 50})
			if tt.want == nil {
				if err != nil || len(dl.Files) != len(files) {
					t.Errorf("Download = %+v, %v; want %d files", dl.Files, err, len(files))
				}
				return
			}
			if !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.text) {
				t.Errorf("err = %v, want %v with text %q", err, tt.want, tt.text)
			}
		})
	}
}

// TestDownloadEmptyMediaFails: yt-dlp may leave an empty file.
func TestDownloadEmptyMediaFails(t *testing.T) {
	resp := downloadedVideo()
	resp.Files["jNQXAC9IVRw.webm"] = ""
	r, _ := newFake(t, fakeConfig{Default: resp}, Options{})
	if _, err := r.Download(t.Context(), videoURL, t.TempDir(), domain.FetchOptions{}); !errors.Is(err, domain.ErrIncompleteDownload) {
		t.Errorf("err = %v, want ErrIncompleteDownload", err)
	}
}

// TestDownloadLostFragment checks that a fragment that fails once media has
// arrived is retried soon, and that a site that never sends any is blocking us.
func TestDownloadLostFragment(t *testing.T) {
	selected := selectedReport("x.mp4")
	tests := []struct {
		name   string
		stdout string
		stderr string
		want   error
	}{
		{"forbidden later fragment", selected + mediaProgress, forbiddenPiece + "ERROR: fragment 3 not found, unable to continue\n", domain.ErrIncompleteDownload},
		{"forbidden with concurrent fragments", selected + mediaProgress, forbiddenPiece + forbiddenPiece + "ERROR: write to closed file\n", domain.ErrIncompleteDownload},
		{"gone fragment", selected + mediaProgress, gonePiece + "ERROR: fragment 3 not found, unable to continue\n", domain.ErrIncompleteDownload},
		{"forbidden from the start", selected, forbiddenPiece + "ERROR: fragment 1 not found, unable to continue\n", domain.ErrBotCheck},
		{"only a subtitle arrived", sideProgress + selected, forbiddenPiece + "ERROR: fragment 1 not found, unable to continue\n", domain.ErrBotCheck},
		{"fragment over the limit", selected + mediaProgress + "[download] File is larger than max-filesize (9 bytes > 5 bytes). Aborting.\n", "ERROR: fragment 2 not found, unable to continue\n", domain.ErrNeedsSpace},
		{"rate limit later", selected + mediaProgress, limitedPiece + "ERROR: fragment 3 not found, unable to continue\n", domain.ErrBotCheck},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := fakeResponse{Stdout: tt.stdout, Stderr: tt.stderr, Exit: 1, Files: map[string]string{"x.info.json": tinyInfo, "x.mp4.part": "half"}}
			r, _ := newFake(t, fakeConfig{Default: resp}, Options{})
			_, err := r.Download(t.Context(), videoURL, t.TempDir(), domain.FetchOptions{})
			if !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			if tt.want != domain.ErrBotCheck && errors.Is(err, domain.ErrBotCheck) {
				t.Errorf("err = %v must not be a bot check", err)
			}
		})
	}
}

// TestDownloadWithoutSubtitle: a subtitle that cannot be fetched is left out
// with a warning, whether yt-dlp only warns or fails because of it.
func TestDownloadWithoutSubtitle(t *testing.T) {
	tests := []struct {
		name string
		resp fakeResponse
		want string
	}{
		{"warning", fakeResponse{Stderr: "WARNING: Unable to download video subtitles for 'en': HTTP Error 404: Not Found via " + secretProxy + "\n"}, "subtitles for 'en'"},
		{"fragment of a subtitle", fakeResponse{Exit: 1, Stderr: gonePiece + "ERROR: fragment 2 not found, unable to continue\n"}, "fragment 2 not found"},
		{"rate-limited fragment of a subtitle", fakeResponse{Exit: 1, Stderr: limitedPiece + "ERROR: fragment 2 not found, unable to continue\n"}, "HTTP Error 429"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := downloadedVideo()
			resp.Stderr, resp.Exit = tt.resp.Stderr, tt.resp.Exit
			resp.Files["jNQXAC9IVRw.en.vtt.part"] = "WEBVTT"
			resp.Files["jNQXAC9IVRw.en.vtt.ytdl"] = "{}"
			resp.Files["jNQXAC9IVRw.hu.vtt"] = "WEBVTT"
			var log warningLog
			dir := t.TempDir()
			r, _ := newFake(t, fakeConfig{Default: resp}, Options{OnWarning: log.add})
			dl, err := r.Download(t.Context(), videoURL, dir, domain.FetchOptions{Proxy: secretProxy})
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, f := range dl.Files {
				names = append(names, f.Name)
			}
			if want := []string{"jNQXAC9IVRw.hu.vtt", "jNQXAC9IVRw.info.json", "jNQXAC9IVRw.webm"}; !slices.Equal(names, want) {
				t.Errorf("files = %q, want %q", names, want)
			}
			if _, err := os.Stat(filepath.Join(dir, "jNQXAC9IVRw.en.vtt.part")); !os.IsNotExist(err) {
				t.Errorf("unfinished subtitle still there (err %v)", err)
			}
			if got := log.joined(); !strings.Contains(got, tt.want) || strings.Contains(got, secretPassword) {
				t.Errorf("warnings = %q, want %q without the proxy password", got, tt.want)
			}
		})
	}
}

// Another failure next to the lost subtitle must not be swallowed.
func TestDownloadOtherErrorsStillFail(t *testing.T) {
	resp := downloadedVideo()
	resp.Exit = 1
	resp.Stderr = gonePiece + "ERROR: Postprocessing: Conversion failed!\n"
	r, _ := newFake(t, fakeConfig{Default: resp}, Options{})
	if _, err := r.Download(t.Context(), videoURL, t.TempDir(), domain.FetchOptions{}); err == nil {
		t.Fatal("Download succeeded, want the postprocessing error")
	}
}

// TestDownloadStopsEarly checks that yt-dlp is stopped, not waited for, once
// the download cannot succeed.
func TestDownloadStopsEarly(t *testing.T) {
	big := strings.Repeat("x", 2000)
	info := map[string]string{"x.info.json": tinyInfo}
	with := func(names ...string) map[string]string {
		files := map[string]string{"x.info.json": tinyInfo}
		for _, name := range names {
			files[name] = big
		}
		return files
	}
	tests := []struct {
		name string
		resp fakeResponse
		opts domain.FetchOptions
		want error
		text string
	}{
		{"fragments over the limit", fakeResponse{Stdout: selectedReport("x.mp4"), Files: with("x.mp4.part")},
			domain.FetchOptions{MaxFilesize: 1500}, domain.ErrNeedsSpace, "1500 bytes"},
		{"streams over the limit together", fakeResponse{Stdout: selectedReport("x.mkv", "v", "mp4", "a", "webm"), Files: with("x.fv.mp4", "x.fa.webm.part-Frag3")},
			domain.FetchOptions{MaxFilesize: 3000}, domain.ErrNeedsSpace, "3000 bytes"},
		{"separate files over the limit together", fakeResponse{Stdout: mediaReport("x.fv.mp4") + selectedReport("x.fa.webm"), Files: with("x.fv.mp4", "x.fa.webm.part")},
			domain.FetchOptions{MaxFilesize: 3000, Streams: domain.StreamsSeparate}, domain.ErrNeedsSpace, "3000 bytes"},
		{"no ffmpeg", fakeResponse{Stderr: "WARNING: You have requested merging of multiple formats but ffmpeg is not installed. The formats won't be merged\n", Files: info},
			domain.FetchOptions{}, domain.ErrIncompleteDownload, "ffmpeg"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.resp.Sleep = "60s"
			r, _ := newFake(t, fakeConfig{Default: tt.resp}, Options{})
			start := time.Now()
			_, err := r.Download(t.Context(), videoURL, t.TempDir(), tt.opts)
			if !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.text) {
				t.Errorf("err = %v, want %v with text %q", err, tt.want, tt.text)
			}
			if d := time.Since(start); d > 30*time.Second {
				t.Errorf("Download took %v, want yt-dlp to be stopped", d)
			}
		})
	}
}

// The copy that joining the streams writes does not count: the caller has
// reserved room for it.
func TestLimitIgnoresJoinedCopy(t *testing.T) {
	dir := t.TempDir()
	for name, size := range map[string]int{
		"x.fv.mp4": 1000, "x.fa.m4a.part": 200, "x.fa.m4a.part-Frag9": 30,
		"x.temp.mp4": 5000, "x.mp4": 5000, "x.info.json": 5000, "x.fr.vtt": 5000,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tr := &transfer{dir: dir, opts: &Options{}}
	tr.outputLine(strings.TrimSpace(selectedReport("x.mp4", "v", "mp4", "a", "m4a")))
	if got := tr.downloaded(); got != 1230 {
		t.Errorf("downloaded() = %d, want 1230", got)
	}
	tr.dir = filepath.Join(dir, "missing")
	if got := tr.downloaded(); got != 0 {
		t.Errorf("downloaded() = %d for a missing directory", got)
	}
}

// On Windows the size in the directory listing lags behind for a file that
// another process still writes to.
func TestLimitCountsOpenFiles(t *testing.T) {
	dir := t.TempDir()
	file, err := os.Create(filepath.Join(dir, "x.mp4.part")) //nolint:gosec // test file
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	tr := &transfer{dir: dir, opts: &Options{}, media: []mediaFile{{name: "x.mp4"}}}
	for _, want := range []int64{4096, 8192} {
		if _, err := file.Write(make([]byte, 4096)); err != nil {
			t.Fatal(err)
		}
		if got := tr.downloaded(); got != want {
			t.Errorf("downloaded() = %d while the file is open, want %d", got, want)
		}
	}
}

// A download that ends between two measurements is checked once more.
func TestDownloadOverLimitAtTheEnd(t *testing.T) {
	resp := downloadedVideo()
	r, _ := newFake(t, fakeConfig{Default: resp}, Options{})
	if _, err := r.Download(t.Context(), videoURL, t.TempDir(), domain.FetchOptions{MaxFilesize: 4}); !errors.Is(err, domain.ErrNeedsSpace) {
		t.Errorf("err = %v, want ErrNeedsSpace", err)
	}
	if _, err := r.Download(t.Context(), videoURL, t.TempDir(), domain.FetchOptions{MaxFilesize: 5}); err != nil {
		t.Errorf("err = %v for a file of exactly the limit", err)
	}
}

// IDs may look like the names of unfinished files.
func TestDownloadDottedNames(t *testing.T) {
	for _, id := range []string{"lecture.part.1", "show.f1.race", "x.temp"} {
		t.Run(id, func(t *testing.T) {
			files := map[string]string{id + ".info.json": tinyInfo, id + ".mp4": "media"}
			r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stdout: mediaReport(id + ".mp4"), Files: files}}, Options{})
			if dl, err := r.Download(t.Context(), videoURL, t.TempDir(), domain.FetchOptions{}); err != nil || len(dl.Files) != 2 {
				t.Errorf("Download = %+v, %v", dl.Files, err)
			}
		})
	}
}

// The piece that an earlier attempt could not get is the first one of the next. It
// is still lost, and the site does not take this server for a robot.
func TestLostPieceOfAContinuedDownload(t *testing.T) {
	for name, want := range map[string]error{"x.mp4.part": domain.ErrIncompleteDownload, "x.mp4": domain.ErrBotCheck} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("pieces 1 to 12"), 0o600); err != nil {
			t.Fatal(err)
		}
		r, _ := newFake(t, fakeConfig{Default: fakeResponse{
			Stdout: selectedReport("x.mp4"), Stderr: forbiddenPiece + "ERROR: fragment 13 not found, unable to continue\n", Exit: 1,
		}}, Options{})
		if _, err := r.Download(t.Context(), videoURL, dir, domain.FetchOptions{}); !errors.Is(err, want) {
			t.Errorf("with %s: %v, want %v", name, err, want)
		}
	}
}
