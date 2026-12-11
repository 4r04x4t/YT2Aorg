package ytdlp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestLiveRecorderArgumentsKeepStreamCopy(t *testing.T) {
	request := ports.LiveRecordRequest{
		JobID: "job", ID: "video", Dir: t.TempDir(),
		ResumeSequence: 3, SegmentDuration: 30 * time.Minute, Chat: domain.ChatMessages,
	}
	ytArgs := liveYtDlpArgs(request)
	if index := slices.Index(ytArgs, "-f"); index < 0 || index+1 >= len(ytArgs) || ytArgs[index+1] != "b" {
		t.Errorf("live recording must select a single audio/video format: %q", ytArgs)
	}
	if !slices.Contains(ytArgs, "live_chat") || !slices.Contains(ytArgs, "--write-subs") {
		t.Errorf("yt-dlp chat args missing: %q", ytArgs)
	}
	for _, want := range []string{"--wait-for-video", "-o", "-"} {
		if !slices.Contains(ytArgs, want) {
			t.Errorf("yt-dlp args %q lack %q", ytArgs, want)
		}
	}
	if index := slices.Index(ytArgs, "--wait-for-video"); index < 0 || index+1 >= len(ytArgs) {
		t.Errorf("yt-dlp args %q do not specify a live wait interval", ytArgs)
	} else if seconds, err := strconv.Atoi(ytArgs[index+1]); err != nil || seconds <= 0 {
		t.Errorf("yt-dlp args %q do not specify a positive live wait interval", ytArgs)
	}
	ffArgs := liveFFmpegArgs(request)
	joined := strings.Join(ffArgs, " ")
	for _, want := range []string{"-c copy", "-f segment", "1800", "-segment_start_number 3", "-n", "video-%06d.mkv"} {
		if !strings.Contains(joined, want) {
			t.Errorf("ffmpeg args %q lack %q", ffArgs, want)
		}
	}
	if err := validateLiveRequest(ports.LiveRecordRequest{}); err == nil {
		t.Fatal("invalid live request accepted")
	}
}

func TestLiveRecorderRequestsStartOnlyOnFirstAttempt(t *testing.T) {
	request := ports.LiveRecordRequest{ResumeSequence: 1}
	if !slices.Contains(liveYtDlpArgs(request), "--live-from-start") {
		t.Fatal("initial recording must request the beginning")
	}
	request.ResumeSequence = 3
	if slices.Contains(liveYtDlpArgs(request), "--live-from-start") {
		t.Fatal("resumed recording must not replay from the beginning")
	}
}

func TestClosedLiveSegmentsAreOrdered(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"video-000002.mkv", "video-000001.mkv", "other.mkv"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := closedLiveSegments(dir, "video")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].sequence != 1 || files[1].sequence != 2 {
		t.Fatalf("files = %+v", files)
	}
}

const (
	videoURL  = "https://www.youtube.com/watch?v=jNQXAC9IVRw"
	tinyInfo  = `{"id":"jNQXAC9IVRw","extractor":"youtube","webpage_url":"` + videoURL + `","description":"First video"}`
	emptyDesc = `{"id":"jNQXAC9IVRw","extractor":"youtube","webpage_url":"` + videoURL + `","description":""}`
)

func progressTemplateArg() string { return "download:" + progressTemplate }

// commonDownloadArgs are the arguments both stream modes share after -o.
func commonDownloadArgs() []string {
	return []string{
		"--write-info-json", "--write-description", "--write-thumbnail",
		"--write-subs", "--sub-langs", "all,-live_chat",
		"--restrict-filenames", "--no-overwrites", "--continue",
		"--retries", "20", "--fragment-retries", "20",
		"--no-playlist", "--newline", "--progress-template", progressTemplateArg(),
	}
}

func TestDownloadArguments(t *testing.T) {
	dir := t.TempDir()
	mux := append([]string{"--ignore-config", "--no-colors", "-f", "bv*+ba/b", "-P", dir, "-o", "%(id)s.%(ext)s"},
		commonDownloadArgs()...)
	separate := append([]string{"--ignore-config", "--no-colors", "-f", "bv*,ba", "-P", dir,
		"-o", "%(id)s.f%(format_id)s.%(ext)s",
		"-o", "infojson:%(id)s.%(ext)s", "-o", "description:%(id)s.%(ext)s",
		"-o", "thumbnail:%(id)s.%(ext)s", "-o", "subtitle:%(id)s.%(ext)s"},
		commonDownloadArgs()...)
	tests := []struct {
		name string
		opts domain.FetchOptions
		want []string
	}{
		{"mux default", domain.FetchOptions{}, append(slices.Clone(mux), "--", videoURL)},
		{"mux explicit with session", domain.FetchOptions{Streams: domain.StreamsMux, CookiesFile: "c.txt", Proxy: "http://p:8080"},
			append(slices.Clone(mux), "--cookies", "c.txt", "--config-locations", "<cfg>", "--", videoURL)},
		{"separate", domain.FetchOptions{Streams: domain.StreamsSeparate}, append(slices.Clone(separate), "--", videoURL)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, f := newFake(t, fakeConfig{Default: fakeResponse{Files: map[string]string{"jNQXAC9IVRw.info.json": tinyInfo, "jNQXAC9IVRw.webm": "media"}}}, Options{})
			if _, err := r.Download(context.Background(), videoURL, dir, tt.opts); err != nil {
				t.Fatal(err)
			}
			calls := f.calls()
			if len(calls) != 1 || !reflect.DeepEqual(withCfgPlaceholder(calls[0]), tt.want) {
				t.Fatalf("args = %q\nwant   %q", calls, tt.want)
			}
			for _, banned := range []string{"--recode-video", "--remux-video", "--convert-thumbnails", "--embed-thumbnail",
				"--embed-subs", "--embed-metadata", "--embed-chapters", "--merge-output-format", "-x", "--extract-audio",
				"--audio-format", "--postprocessor-args", "--ppa", "--exec"} {
				if slices.Contains(calls[0], banned) {
					t.Errorf("args contain transcoding/processing flag %q", banned)
				}
			}
		})
	}
}

func TestDownloadListsFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "unrelated.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "jNQXAC9IVRw.subdir"), 0o750); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"jNQXAC9IVRw.info.json":   tinyInfo,
		"jNQXAC9IVRw.webm":        "video-bytes",
		"jNQXAC9IVRw.description": "First video",
		"jNQXAC9IVRw.webp":        "img",
		"jNQXAC9IVRw.en.vtt":      "WEBVTT",
		".hidden":                 "h",
	}
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Files: files}}, Options{})
	got, err := r.Download(context.Background(), videoURL, dir, domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Info.ID != "jNQXAC9IVRw" || len(got.Info.Raw) == 0 {
		t.Errorf("Info = %+v", got.Info)
	}
	want := []domain.File{
		{Name: "jNQXAC9IVRw.description", Path: filepath.Join(dir, "jNQXAC9IVRw.description"), Size: 11},
		{Name: "jNQXAC9IVRw.en.vtt", Path: filepath.Join(dir, "jNQXAC9IVRw.en.vtt"), Size: 6},
		{Name: "jNQXAC9IVRw.info.json", Path: filepath.Join(dir, "jNQXAC9IVRw.info.json"), Size: int64(len(tinyInfo))},
		{Name: "jNQXAC9IVRw.webm", Path: filepath.Join(dir, "jNQXAC9IVRw.webm"), Size: 11},
		{Name: "jNQXAC9IVRw.webp", Path: filepath.Join(dir, "jNQXAC9IVRw.webp"), Size: 3},
	}
	if !reflect.DeepEqual(got.Files, want) {
		t.Errorf("Files =\n%+v\nwant\n%+v", got.Files, want)
	}
}

func TestDownloadCreatesDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "job", "1")
	// Progress lines without an OnProgress callback are ignored.
	resp := fakeResponse{Stdout: "yt2aorg-progress downloading 1 2 NA NA NA 18\n", Files: map[string]string{"jNQXAC9IVRw.info.json": tinyInfo, "jNQXAC9IVRw.webm": "media"}}
	r, _ := newFake(t, fakeConfig{Default: resp}, Options{})
	if _, err := r.Download(context.Background(), videoURL, dir, domain.FetchOptions{}); err != nil {
		t.Fatal(err)
	}
}

// A relative dir must not be applied twice, once as the process's working
// directory and again by yt-dlp's -P, which would write into dir/dir. The
// fake resolves -P against its own working directory, as yt-dlp does.
func TestDownloadRelativeDirectory(t *testing.T) {
	base := t.TempDir()
	t.Chdir(base)
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Files: map[string]string{"jNQXAC9IVRw.info.json": tinyInfo, "jNQXAC9IVRw.webm": "media"}}}, Options{})
	got, err := r.Download(context.Background(), videoURL, "rel", domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(base, "rel", "jNQXAC9IVRw.info.json")
	if len(got.Files) != 2 || got.Files[0].Path != want {
		t.Errorf("Files = %+v, want info.json at %s", got.Files, want)
	}
	if _, err := os.Stat(filepath.Join(base, "rel", "rel")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("nested rel/rel exists (stat err = %v)", err)
	}
	if p := argValue(f.calls()[0], "-P"); !filepath.IsAbs(p) {
		t.Errorf("-P %q, want an absolute path", p)
	}
}

func TestDownloadDirectoryError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r, f := newFake(t, fakeConfig{}, Options{})
	if _, err := r.Download(context.Background(), videoURL, filepath.Join(file, "sub"), domain.FetchOptions{}); err == nil {
		t.Fatal("want error for a directory below a file")
	}
	if len(f.calls()) != 0 {
		t.Error("yt-dlp must not run without a directory")
	}
}

func TestDownloadIncomplete(t *testing.T) {
	tests := []struct {
		name     string
		leftover string
		mode     domain.StreamMode
		wantErr  bool
	}{
		{"part", "jNQXAC9IVRw.webm.part", domain.StreamsMux, true},
		{"part fragment", "jNQXAC9IVRw.f248.webm.part-Frag3", domain.StreamsMux, true},
		{"ytdl", "jNQXAC9IVRw.webm.ytdl", domain.StreamsMux, true},
		{"temp", "jNQXAC9IVRw.temp.mp4", domain.StreamsMux, true},
		{"format leftover in mux mode", "jNQXAC9IVRw.f137.mp4", domain.StreamsMux, true},
		{"drc format leftover in mux mode", "jNQXAC9IVRw.f251-drc.webm", domain.StreamsMux, true},
		{"format file in separate mode", "jNQXAC9IVRw.f137.mp4", domain.StreamsSeparate, false},
		{"part in separate mode", "jNQXAC9IVRw.f137.mp4.part", domain.StreamsSeparate, true},
		{"subtitle is not a leftover", "jNQXAC9IVRw.fr.vtt", domain.StreamsMux, false},
		{"other video ignored", "other.webm.part", domain.StreamsMux, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{"jNQXAC9IVRw.info.json": tinyInfo, "jNQXAC9IVRw.mkv": "media", tt.leftover: "x"}
			r, _ := newFake(t, fakeConfig{Default: fakeResponse{Files: files}}, Options{})
			_, err := r.Download(context.Background(), videoURL, t.TempDir(), domain.FetchOptions{Streams: tt.mode})
			if tt.wantErr {
				if !errors.Is(err, domain.ErrIncompleteDownload) || !strings.Contains(err.Error(), tt.leftover) {
					t.Errorf("err = %v, want ErrIncompleteDownload naming %s", err, tt.leftover)
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

func TestDownloadRemovesEmptySideFiles(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		gone  []string
		kept  []string
	}{
		{
			name:  "empty description file",
			files: map[string]string{"jNQXAC9IVRw.info.json": tinyInfo, "jNQXAC9IVRw.description": ""},
			gone:  []string{"jNQXAC9IVRw.description"},
		},
		{
			name:  "info says description is empty",
			files: map[string]string{"jNQXAC9IVRw.info.json": emptyDesc, "jNQXAC9IVRw.description": "\n"},
			gone:  []string{"jNQXAC9IVRw.description"},
		},
		{
			name:  "description kept",
			files: map[string]string{"jNQXAC9IVRw.info.json": tinyInfo, "jNQXAC9IVRw.description": "First video"},
			kept:  []string{"jNQXAC9IVRw.description"},
		},
		{
			name: "empty annotations",
			files: map[string]string{"jNQXAC9IVRw.info.json": tinyInfo,
				"jNQXAC9IVRw.annotations.xml": emptyAnnotations + "\n"},
			gone: []string{"jNQXAC9IVRw.annotations.xml"},
		},
		{
			name:  "zero-byte annotations",
			files: map[string]string{"jNQXAC9IVRw.info.json": tinyInfo, "jNQXAC9IVRw.annotations.xml": ""},
			gone:  []string{"jNQXAC9IVRw.annotations.xml"},
		},
		{
			name: "real annotations kept",
			files: map[string]string{"jNQXAC9IVRw.info.json": tinyInfo,
				"jNQXAC9IVRw.annotations.xml": `<document><annotations><annotation/></annotations></document>`},
			kept: []string{"jNQXAC9IVRw.annotations.xml"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			tt.files["jNQXAC9IVRw.mkv"] = "media"
			r, _ := newFake(t, fakeConfig{Default: fakeResponse{Files: tt.files}}, Options{})
			got, err := r.Download(context.Background(), videoURL, dir, domain.FetchOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range tt.gone {
				if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
					t.Errorf("%s still exists (err %v)", name, err)
				}
				if hasFile(got.Files, name) {
					t.Errorf("%s listed after removal", name)
				}
			}
			for _, name := range tt.kept {
				if !hasFile(got.Files, name) {
					t.Errorf("%s not listed", name)
				}
			}
		})
	}
}

func hasFile(files []domain.File, name string) bool {
	return slices.ContainsFunc(files, func(f domain.File) bool { return f.Name == name })
}

func TestDownloadInfoProblems(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  error
		text  string
	}{
		{"no info.json", map[string]string{"jNQXAC9IVRw.webm": "v"}, domain.ErrIncompleteDownload, "info.json"},
		{"invalid info.json", map[string]string{"jNQXAC9IVRw.info.json": `{"id":""}`}, domain.ErrInvalidInfo, ""},
		{"two videos", map[string]string{"a.info.json": tinyInfo, "b.info.json": tinyInfo}, nil, "more than one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.files["jNQXAC9IVRw.mkv"] = "media"
			r, _ := newFake(t, fakeConfig{Default: fakeResponse{Files: tt.files}}, Options{})
			_, err := r.Download(context.Background(), videoURL, t.TempDir(), domain.FetchOptions{})
			if err == nil {
				t.Fatal("want error")
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			if !strings.Contains(err.Error(), tt.text) {
				t.Errorf("err = %v, want text %q", err, tt.text)
			}
		})
	}
}

func TestDownloadFailureClassified(t *testing.T) {
	resp := fakeResponse{
		Stderr: "ERROR: [youtube] Tq92D6wQ1mg: Join this channel to get access to members-only content like this video, and other exclusive perks.\n",
		Exit:   1,
	}
	r, _ := newFake(t, fakeConfig{Default: resp}, Options{})
	_, err := r.Download(context.Background(), videoURL, t.TempDir(), domain.FetchOptions{})
	if !errors.Is(err, domain.ErrMembersOnly) {
		t.Fatalf("err = %v, want ErrMembersOnly", err)
	}
}

func TestDownloadReportsProgress(t *testing.T) {
	stdout := "[youtube] Extracting URL: " + videoURL + "\n" +
		"[download] Destination: jNQXAC9IVRw.webm\n" +
		"yt2aorg-progress downloading 1024 223779 NA 969081.0685920578 3 395\n" +
		"yt2aorg-progress downloading 4096 NA 500000.5 NA NA 251\n" +
		"yt2aorg-progress finished 223779 223779 NA 1838.6 NA 395\n" +
		"yt2aorg-progress garbage\n"
	var mu sync.Mutex
	var got []Progress
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stdout: stdout, Files: map[string]string{"jNQXAC9IVRw.info.json": tinyInfo, "jNQXAC9IVRw.webm": "media"}}},
		Options{OnProgress: func(p Progress) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, p)
		}})
	if _, err := r.Download(context.Background(), videoURL, t.TempDir(), domain.FetchOptions{}); err != nil {
		t.Fatal(err)
	}
	want := []Progress{
		{Status: "downloading", FormatID: "395", Downloaded: 1024, Total: 223779, Speed: 969081.0685920578, ETA: 3 * time.Second},
		{Status: "downloading", FormatID: "251", Downloaded: 4096, Total: 500000, TotalEstimated: true},
		{Status: "finished", FormatID: "395", Downloaded: 223779, Total: 223779, Speed: 1838.6},
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("progress =\n%+v\nwant\n%+v", got, want)
	}
}

func TestParseProgress(t *testing.T) {
	tests := []struct {
		line string
		ok   bool
		want Progress
	}{
		{"yt2aorg-progress downloading NA NA NA NA NA NA", true, Progress{Status: "downloading"}},
		{"yt2aorg-progress downloading 1.5e3 x 2 y z 18", true, Progress{Status: "downloading", Downloaded: 1500, Total: 2, TotalEstimated: true, FormatID: "18"}},
		{"yt2aorg-progress a b c", false, Progress{}},
		{"[download] 50%", false, Progress{}},
	}
	for _, tt := range tests {
		got, ok := parseProgress(tt.line)
		if ok != tt.ok || got != tt.want {
			t.Errorf("parseProgress(%q) = %+v, %v; want %+v, %v", tt.line, got, ok, tt.want, tt.ok)
		}
	}
}

func TestDownloadWithoutMediaFails(t *testing.T) {
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Files: map[string]string{
		"jNQXAC9IVRw.info.json": tinyInfo, "jNQXAC9IVRw.description": "d", "jNQXAC9IVRw.en.vtt": "WEBVTT"}}}, Options{})
	_, err := r.Download(context.Background(), videoURL, t.TempDir(), domain.FetchOptions{})
	if !errors.Is(err, domain.ErrIncompleteDownload) {
		t.Fatalf("err = %v", err)
	}
}

func TestDownloadMaxFilesize(t *testing.T) {
	args := downloadArgs("/w", domain.FetchOptions{MaxFilesize: 12345})
	if !strings.Contains(strings.Join(args, " "), "--max-filesize 12345") {
		t.Errorf("args = %v", args)
	}
	if strings.Contains(strings.Join(downloadArgs("/w", domain.FetchOptions{}), " "), "max-filesize") {
		t.Error("no limit expected by default")
	}
}
