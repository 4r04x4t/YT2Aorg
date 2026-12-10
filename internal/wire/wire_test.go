package wire

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/budget"
	telegramadapter "github.com/4r04x4t/YT2Aorg/internal/adapters/telegram"
	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	corebot "github.com/4r04x4t/YT2Aorg/internal/core/bot"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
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
	_, err := w.newRunner(context.Background(), config.Default(), paths, false, nil)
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
	r, err := w.newRunner(context.Background(), cfg, paths, false, func(app.Event) {})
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
	if d.Paths == nil || d.NewRunner == nil || d.Checker == nil || d.Setup == nil || d.Prompt == nil ||
		d.NewJobs == nil || d.Serve == nil {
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

func TestOpenJobsUsesPrivateConfiguredDatabase(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Server.Database = "queue/state.sqlite"
	service, err := w.openJobs(t.Context(), cfg, paths)
	if err != nil {
		t.Fatalf("open jobs: %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	path := filepath.Join(paths.Data, cfg.Server.Database)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat database: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("database mode = %o", info.Mode().Perm())
	}
	stored, err := service.Enqueue(t.Context(), domain.Job{URL: "https://example.test/video"})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if got, err := service.Get(t.Context(), stored.ID); err != nil || got.ID != stored.ID {
		t.Fatalf("get = %+v %v", got, err)
	}
}

func TestNewJobServiceOpensAndClosesQueue(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	service, err := w.newJobService(t.Context(), config.Default(), paths)
	if err != nil {
		t.Fatalf("new job service: %v", err)
	}
	if _, err := service.Get(t.Context(), "missing"); !errors.Is(err, domain.ErrJobNotFound) {
		t.Fatalf("get missing = %v", err)
	}
	if err := service.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestServeOpensQueueAndStopsOnContext(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Server.Poll = config.Duration(10 * time.Millisecond)
	fakeYtDlp(t, w, paths)
	if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := w.serve(ctx, cfg, paths); err != nil {
		t.Fatalf("serve: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.Data, "jobs.sqlite")); err != nil {
		t.Fatalf("default database: %v", err)
	}
}

func TestServerLoggerHonorsFormatAndLevel(t *testing.T) {
	var logs strings.Builder
	sys, _ := testSystem(t)
	sys.LogOutput = &logs
	w := &wiring{sys: sys}
	cfg := config.Default()
	cfg.Log.Format = "json"
	cfg.Log.Level = "warn"
	logger, err := w.serverLogger(cfg)
	if err != nil {
		t.Fatal(err)
	}
	logger.Info("hidden")
	logger.Warn("visible", "job_id", "job-1")
	output := logs.String()
	if strings.Contains(output, "hidden") {
		t.Fatalf("debug/info log passed warning level: %s", output)
	}
	for _, field := range []string{`"msg":"visible"`, `"job_id":"job-1"`} {
		if !strings.Contains(output, field) {
			t.Fatalf("JSON log lacks %q: %s", field, output)
		}
	}
}

func TestServeStatusRefusesMissingRuntime(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	status, err := w.serverStatus(t.Context(), config.Default(), paths)
	if err != nil {
		t.Fatal(err)
	}
	if status.Ready {
		t.Fatalf("missing runtime status = %+v", status)
	}
	if err := w.serve(t.Context(), config.Default(), paths); err == nil {
		t.Fatal("serve started without yt-dlp and keys")
	}
}

func TestServerStatusReportsBotDisabled(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Telegram.Users = []config.TelegramUser{{ID: 1, Role: "admin"}}
	status, err := w.serverStatus(t.Context(), cfg, paths)
	if err != nil {
		t.Fatal(err)
	}
	if status.BotEnabled || status.BotReason != "missing_token" || status.BotUsers != 1 {
		t.Fatalf("bot status = %+v", status)
	}
}

func TestJobDatabasePathAndDispatcherOwner(t *testing.T) {
	base := t.TempDir()
	absolute := filepath.Join(t.TempDir(), "outside.sqlite")
	tests := []struct {
		name    string
		setting string
		want    string
		wantErr bool
	}{
		{name: "default", want: filepath.Join(base, "jobs.sqlite")},
		{name: "relative", setting: "queue/jobs.sqlite", want: filepath.Join(base, "queue", "jobs.sqlite")},
		{name: "absolute", setting: absolute, want: absolute},
		{name: "escape", setting: "../outside.sqlite", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := jobDatabasePath(tt.setting, base)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %t", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Fatalf("path = %q, want %q", got, tt.want)
			}
		})
	}
	first, err := dispatcherOwner(1)
	if err != nil {
		t.Fatalf("first owner: %v", err)
	}
	second, err := dispatcherOwner(1)
	if err != nil {
		t.Fatalf("second owner: %v", err)
	}
	if first == second || !strings.Contains(first, "worker-1") {
		t.Fatalf("owners = %q %q", first, second)
	}
}

func TestJobRunnerBuildsUploadArchiver(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	sys, _ := testSystem(t)
	w := &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
		t.Fatal(err)
	}
	runner, err := w.jobRunner(config.Default(), paths)(
		t.Context(), domain.Job{URL: "https://example.test/video"}, nil)
	if err != nil {
		t.Fatalf("job runner: %v", err)
	}
	archiver, ok := runner.(*app.Archiver)
	if !ok || archiver.WorkDir != paths.Work {
		t.Fatalf("runner = %+v", runner)
	}
}

func TestTelegramWiringUsesAllowlistAndBotAPI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	sys, _ := testSystem(t)
	getenv := sys.Getenv
	sys.Getenv = func(key string) string {
		if key == "YT2AORG_TELEGRAM_TOKEN" {
			return "123456789:test-token"
		}
		return getenv(key)
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"Test","username":"test_bot"}}`)
	}))
	t.Cleanup(api.Close)
	sys.TelegramOptions = []telegramadapter.Option{telegramadapter.WithServerURL(api.URL)}
	w := &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	cfg := config.Default()
	cfg.Telegram.Users = []config.TelegramUser{
		{ID: 10, Role: corebot.RoleAdmin, Language: "en"},
		{ID: 20, Role: corebot.RoleUser, Language: "hu"},
	}
	store, err := w.openJobs(t.Context(), cfg, paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	service, transport, err := w.telegram(t.Context(), cfg, paths, store, nil)
	if err != nil {
		t.Fatalf("telegram wiring: %v", err)
	}
	if service == nil || transport == nil {
		t.Fatal("configured bot was not wired")
	}
	if err := service.Handle(t.Context(), ports.TelegramUpdate{
		UserID: 10, ChatID: 100, Text: "/start",
	}); err != nil {
		t.Fatalf("send through fake Bot API: %v", err)
	}
}

func TestTelegramWiringRequiresToken(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Telegram.Users = []config.TelegramUser{{ID: 1, Role: corebot.RoleAdmin}}
	store, err := w.openJobs(t.Context(), cfg, paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	service, transport, err := w.telegram(t.Context(), cfg, paths, store, nil)
	if err != nil || service != nil || transport != nil {
		t.Fatalf("disabled Telegram bot = service %v transport %v err %v",
			service != nil, transport != nil, err)
	}
}

func TestServeRejectsEscapingRelativeDatabase(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Server.Database = "../outside.sqlite"
	if err := w.serve(t.Context(), cfg, paths); err == nil {
		t.Fatal("escaping database accepted")
	}
}

func fakeYtDlp(t *testing.T, w *wiring, paths config.Paths) {
	t.Helper()
	fake := filepath.Join(w.tools(paths).BinDir(), "yt-dlp")
	if err := ensureDirs(filepath.Dir(fake)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho 2026.12.06\n"), 0o700); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
}

func TestNewRunnerUploadNeedsKeysAndUsesAbsoluteDirs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	sys, _ := testSystem(t)
	w := &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	paths, _ := w.paths()
	fakeYtDlp(t, w, paths)
	if _, err := w.newRunner(context.Background(), config.Default(), paths, true, nil); err == nil || !strings.Contains(err.Error(), "--dry-run") {
		t.Fatalf("upload without keys: err = %v", err)
	}
	t.Chdir(t.TempDir())
	cfg := config.Default()
	cfg.WorkDir = "relwork"
	r, err := w.newRunner(context.Background(), cfg, paths, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a := r.(*app.Archiver); !filepath.IsAbs(a.WorkDir) {
		t.Errorf("WorkDir = %q, want absolute", a.WorkDir)
	}
}

func TestRAMDirMustBePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	w := &wiring{sys: System{GOOS: "linux", Exists: func(string) bool { return true }}}
	good := filepath.Join(t.TempDir(), "ram")
	if got := w.ramDir(config.Config{RAMDisk: good}); got != good {
		t.Errorf("private dir rejected: %q", got)
	}
	shared := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o777); err != nil { //nolint:gosec // simulates a shared directory
		t.Fatal(err)
	}
	if got := w.ramDir(config.Config{RAMDisk: shared}); got != "" {
		t.Errorf("world-writable dir accepted: %q", got)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	if got := w.ramDir(config.Config{RAMDisk: link}); got != "" {
		t.Errorf("symlink accepted: %q", got)
	}
	if got := w.ramDir(config.Config{RAMDisk: "off"}); got != "" {
		t.Errorf("off = %q", got)
	}
}

func TestCheckShowsCaps(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, _ := w.paths()
	if err := ensureDirs(paths.Config); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.ConfigFile(), []byte("max_work: 5GB\ndata_cap:\n  limit: 1000\n  period: day\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := budget.New(filepath.Join(paths.Data, "usage.json"), 1000, budget.Day)
	if err := b.Record(context.Background(), 850); err != nil {
		t.Fatal(err)
	}
	items, _ := w.Check(context.Background(), paths)
	got := map[string]cli.CheckItem{}
	for _, it := range items {
		got[it.Name] = it
	}
	if !strings.Contains(got["storage cap"].Detail, "5.0 GB") {
		t.Errorf("storage cap = %+v", got["storage cap"])
	}
	if dc := got["data cap"]; dc.OK || !dc.Optional || !strings.Contains(dc.Detail, "80%") {
		t.Errorf("data cap = %+v", dc)
	}
	if err := b.Record(context.Background(), 200); err != nil {
		t.Fatal(err)
	}
	items, _ = w.Check(context.Background(), paths)
	for _, it := range items {
		if it.Name == "data cap" && (it.OK || it.Optional) {
			t.Errorf("exhausted cap = %+v", it)
		}
	}
}
