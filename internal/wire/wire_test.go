package wire

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// testSystem returns a System rooted in a temporary home with no tools on PATH.
func testSystem(t *testing.T) (System, string) {
	t.Helper()
	home := t.TempDir()
	env := map[string]string{}
	env["YT2AORG_HOME"] = filepath.Join(home, "y")
	sys := System{
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		Getenv: func(k string) string { return env[k] },
		Home:   func() (string, error) { return home, nil },
		Now:    func() time.Time { return time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC) },
		Exists: func(string) bool { return false },
	}
	t.Setenv("PATH", t.TempDir()) // nothing installed
	return sys, home
}

func TestSetS3Keys(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"empty file", "", "[s3]\naccess = A\nsecret = S\n"},
		{"replace keys", "[s3]\naccess = old\nsecret = old\n", "[s3]\naccess = A\nsecret = S\n"},
		{"keep other sections", "[cookies]\nlogged-in-user = x\n\n[s3]\naccess = old\n[general]\nscreenname = me\n",
			"[cookies]\nlogged-in-user = x\n\n[s3]\naccess = A\nsecret = S\n[general]\nscreenname = me\n"},
		{"add s3 section", "[general]\nscreenname = me\n", "[general]\nscreenname = me\n\n[s3]\naccess = A\nsecret = S\n"},
		{"keep other s3 keys", "[S3]\nfoo = bar\n", "[S3]\nfoo = bar\naccess = A\nsecret = S\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := setS3Keys(tt.in, "A", "S"); got != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

func TestSaveAndHaveCredentials(t *testing.T) {
	sys, home := testSystem(t)
	w := &wiring{sys: sys}
	if w.HasCredentials() {
		t.Fatal("no credentials expected")
	}
	path, err := w.SaveCredentials(context.Background(), "ACCESS", "SECRET")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".config", "internetarchive", "ia.ini"); path != want {
		t.Errorf("path = %s, want %s", path, want)
	}
	if !w.HasCredentials() {
		t.Fatal("credentials not found after saving")
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(path)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v %v", st.Mode(), err)
		}
	}
	item := w.keysItem()
	if !item.OK || strings.Contains(item.Detail, "SECRET") {
		t.Errorf("keys item = %+v", item)
	}
}

func TestYtdlpArgs(t *testing.T) {
	cfg := config.Default()
	if got := strings.Join(ytdlpArgs(cfg), " "); got != "--sleep-requests 1" {
		t.Errorf("default args = %q", got)
	}
	cfg.Threads.Fragments = 4
	cfg.RateLimit.Download = 5_000_000
	cfg.RateLimit.SleepRequests = config.Duration(750 * time.Millisecond)
	want := "--concurrent-fragments 4 --limit-rate 5000000 --sleep-requests 0.75"
	if got := strings.Join(ytdlpArgs(cfg), " "); got != want {
		t.Errorf("args = %q, want %q", got, want)
	}
	cfg.RateLimit.SleepRequests = 0
	if got := strings.Join(ytdlpArgs(cfg), " "); strings.Contains(got, "sleep") {
		t.Errorf("args = %q", got)
	}
}

func TestItemsUseTubeupFormat(t *testing.T) {
	it := items{scanner: "YT2Aorg 1.0.0", now: func() time.Time { return time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC) }}
	info := domain.Info{ID: "jNQXAC9IVRw", Extractor: "youtube", ExtractorKey: "Youtube", Title: "Me at the zoo",
		WebpageURL: "https://www.youtube.com/watch?v=jNQXAC9IVRw", Uploader: "jawed", UploadDate: "20050424"}
	if got := it.Identifier(info); got != "youtube-jNQXAC9IVRw" {
		t.Errorf("identifier = %s", got)
	}
	md := it.Metadata(info, "", map[string][]string{"language": {"eng"}})
	if md.Get("date") != "2005-04-24" || md.Get("creator") != "jawed" || md.Get("scanner") != "YT2Aorg 1.0.0" ||
		md.Get("collection") != "opensource_movies" || md.Get("language") != "eng" {
		t.Errorf("metadata = %v", md)
	}
	clean, err := it.Scrub([]byte(`{"url":"https://x.googlevideo.com/v?ip=198.51.100.9&x=1"}`))
	if err != nil || strings.Contains(string(clean), "198.51.100.9") {
		t.Errorf("scrub = %s %v", clean, err)
	}
}

func TestCheckWithNothingInstalled(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	items, err := w.Check(context.Background(), paths)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]cli.CheckItem{}
	for _, it := range items {
		got[it.Name] = it
	}
	if !got["config file"].OK || got["yt-dlp"].OK || got["Internet Archive keys"].OK || !got["work directory"].OK {
		t.Errorf("items = %+v", items)
	}
	if !strings.Contains(got["ffmpeg"].Hint, "ffmpeg") {
		t.Errorf("ffmpeg hint = %q", got["ffmpeg"].Hint)
	}
}

func TestCheckBadConfigAndRAMDisk(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, _ := w.paths()
	if err := ensureDirs(paths.Config); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.ConfigFile(), []byte("ramdisk: auto\nbogus: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	items, _ := w.Check(context.Background(), paths)
	if items[0].OK {
		t.Errorf("bad config reported OK: %+v", items[0])
	}
	if err := os.WriteFile(paths.ConfigFile(), []byte("ramdisk: auto\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	items, _ = w.Check(context.Background(), paths)
	last := items[len(items)-1]
	if last.Name != "RAM disk" || !last.Optional {
		t.Errorf("ram item = %+v", last)
	}
}

func TestNewRunnerNeedsYtDlp(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	paths, _ := w.paths()
	_, err := w.newRunner(context.Background(), config.Default(), paths, nil)
	if err == nil || !strings.Contains(err.Error(), "yt2aorg setup") {
		t.Fatalf("err = %v", err)
	}
}

func TestNewRunnerBuildsArchiver(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	sys, _ := testSystem(t)
	w := &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	paths, _ := w.paths()
	if err := ensureDirs(paths.Bin); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(w.tools(paths).BinDir(), "yt-dlp")
	if err := ensureDirs(filepath.Dir(fake)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho 2026.12.06\n"), 0o700); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Threads.Downloads = 2
	cfg.DataCap.Limit = 1_000_000
	r, err := w.newRunner(context.Background(), cfg, paths, func(app.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	a, ok := r.(*app.Archiver)
	if !ok || a.Workers != 2 || a.Budget == nil || a.WorkDir != paths.Work || a.Pause == nil {
		t.Fatalf("archiver = %+v", r)
	}
	if _, err := os.Stat(paths.Work); err != nil {
		t.Errorf("work dir not created: %v", err)
	}
}

func TestDepsAndPaths(t *testing.T) {
	sys, home := testSystem(t)
	d := Deps(sys, buildinfo.Info{Version: "test"})
	if d.Paths == nil || d.NewRunner == nil || d.Checker == nil || d.Setup == nil || d.Prompt == nil {
		t.Fatalf("deps not complete: %+v", d)
	}
	p, err := d.Paths()
	if err != nil || p.Work != filepath.Join(home, "y", "work") {
		t.Errorf("paths = %+v %v", p, err)
	}
	if OS().Getenv == nil {
		t.Error("OS() incomplete")
	}
}
