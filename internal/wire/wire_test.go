package wire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/budget"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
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
		Host: Host{
			// No test takes a fixed port or finds a service of this computer.
			Listen:      func(network, _ string) (net.Listener, error) { return net.Listen(network, "127.0.0.1:0") },
			ServiceDirs: []string{},
		},
		// No test may reach the real archive.org, whatever link it uses.
		ArchiveOptions: []iarchive.Option{
			iarchive.WithArchiveURL("https://127.0.0.1:9"), iarchive.WithS3URL("https://127.0.0.1:9"),
			iarchive.WithRetry(iarchive.RetryPolicy{MaxAttempts: 1}),
		},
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

func TestServeReportsInjectedBuildFailure(t *testing.T) {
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
	buildErr := errors.New("build failed")
	closeErr := errors.New("cleanup failed")
	w.sys.BuildServer = func(
		context.Context, config.Config, config.Paths, *slog.Logger,
	) ([]ServerComponent, io.Closer, error) {
		return nil, closerFunc(func() error { return closeErr }), buildErr
	}
	err = w.serve(t.Context(), config.Default(), paths)
	if !errors.Is(err, buildErr) {
		t.Fatalf("build error = %v", err)
	}
	if !errors.Is(err, closeErr) {
		t.Fatalf("cleanup error = %v", err)
	}
	invalid := config.Default()
	invalid.Log.Level = "invalid"
	if err := w.serve(t.Context(), invalid, paths); err == nil {
		t.Fatal("invalid config accepted")
	}
	// A path lookup error is surfaced without invoking server assembly.
	pathsError := &wiring{sys: System{Home: func() (string, error) {
		return "", errors.New("home failed")
	}}}
	if _, err := pathsError.paths(); err == nil {
		t.Fatal("home error ignored")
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
	item := w.keysItem(config.Default())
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
		d.NewJobs == nil || d.NewChannels == nil || d.Serve == nil {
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

func TestNewChannelServiceDoesNotNeedYtDlpForExistingChannels(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	service, err := w.newChannelService(t.Context(), config.Default(), paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	direct := "https://www.youtube.com/channel/UC0000000000000000000001"
	channel, err := service.Add(t.Context(), app.ChannelAdd{
		URL: direct, Collection: "preservation", Auto: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	channels, err := service.List(t.Context(), domain.ChannelFilter{}, domain.ChannelPage{})
	if err != nil || len(channels) != 1 || channels[0].ID != channel.ID {
		t.Fatalf("channels = %+v %v", channels, err)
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
	if _, err := service.Add(t.Context(), []string{"https://example.test/video"}, app.Options{}); err == nil {
		t.Fatal("missing yt-dlp did not block job submission")
	}
	if err := service.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestQueueServiceAddsResolvedJobs(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	store, err := w.openJobs(t.Context(), config.Default(), paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	resolver := &wireResolver{entries: []ports.Entry{{
		ID: "one", Extractor: "generic", URL: "https://example.test/one",
	}}}
	service := &queueService{
		Store: store,
		newResolver: func(context.Context) (ports.Resolver, error) {
			return resolver, nil
		},
	}
	jobs, err := service.Add(t.Context(), []string{"https://example.test/list"}, app.Options{
		Collection: "preservation",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].URL != resolver.entries[0].URL {
		t.Fatalf("jobs = %+v", jobs)
	}

	failed := &queueService{
		Store: store,
		newResolver: func(context.Context) (ports.Resolver, error) {
			return nil, errors.New("resolver failed")
		},
	}
	if _, err := failed.Add(t.Context(), []string{"x"}, app.Options{}); err == nil {
		t.Fatal("resolver error ignored")
	}
}

func TestTelegramCheckFormatsReadinessSafely(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	text, err := w.telegramCheck(t.Context(), "en", paths)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"!", "yt-dlp", "Internet Archive keys"} {
		if !strings.Contains(text, marker) {
			t.Fatalf("readiness output %q lacks %q", text, marker)
		}
	}
}

//nolint:gocyclo // Exercises related wiring credential and path failure branches.
func TestSystemAndCredentialReadinessBranches(t *testing.T) {
	real := OS()
	if real.Getenv == nil || real.Home == nil || real.Exists == nil {
		t.Fatal("OS wiring is incomplete")
	}
	_ = real.Exists(filepath.Join(t.TempDir(), "missing"))

	sys, home := testSystem(t)
	w := &wiring{sys: sys}
	path, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // intentionally insecure fixture
			t.Fatal(err)
		}
	}
	item := w.keysItem(config.Default())
	if !item.OK || runtime.GOOS != "windows" && !strings.Contains(item.Detail, "chmod 600") {
		t.Fatalf("insecure key item = %+v", item)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	original := sys.Getenv
	sys.Getenv = func(key string) string {
		if key == iarchive.EnvAccessKey {
			return "partial"
		}
		return original(key)
	}
	w.sys = sys
	item = w.keysItem(config.Default())
	if item.OK || item.Hint == "" {
		t.Fatalf("partial credential item = %+v", item)
	}

	invalid := &wiring{sys: System{
		GOOS: sys.GOOS, Getenv: sys.Getenv, Home: func() (string, error) { return home, nil },
		ToolOptions: sys.ToolOptions,
	}}
	paths, err := invalid.paths()
	if err != nil {
		t.Fatal(err)
	}
	bad := config.Default()
	bad.Server.Database = "../outside.sqlite"
	if _, err := invalid.newJobService(t.Context(), bad, paths); err == nil {
		t.Fatal("invalid database accepted")
	}
	brokenHome := &wiring{sys: System{Home: func() (string, error) {
		return "", errors.New("home unavailable")
	}}}
	if _, err := brokenHome.SaveCredentials(t.Context(), "A", "S"); err == nil {
		t.Fatal("home error ignored")
	}
	parentFile := filepath.Join(home, "parent-file")
	if err := os.WriteFile(parentFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeS3Keys(filepath.Join(parentFile, "ia.ini"), "A", "S"); err == nil {
		t.Fatal("non-directory parent accepted")
	}
	if err := writeS3Keys(home, "A", "S"); err == nil {
		t.Fatal("directory read as credentials accepted")
	}
	if err := ensureDirs(filepath.Join(parentFile, "child")); err == nil {
		t.Fatal("ensureDirs accepted a file parent")
	}
}

func TestDataCapWarningThreshold(t *testing.T) {
	const largeLimit = int64(1 << 62)
	tests := []struct {
		name    string
		limit   int64
		used    int64
		warning bool
	}{
		{"large empty", largeLimit, 0, false},
		{"large below threshold", largeLimit, largeLimit - largeLimit/5 - 1, false},
		{"large at threshold", largeLimit, largeLimit - largeLimit/5, true},
		{"fractional below threshold", 101, 80, false},
		{"fractional at threshold", 101, 81, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			paths := config.Paths{Data: t.TempDir()}
			cfg := config.Default()
			cfg.DataCap.Limit = config.ByteSize(tt.limit) // #nosec G115 -- test limits are positive
			usage := budget.New(filepath.Join(paths.Data, "usage.json"), tt.limit, budget.Month)
			if err := usage.Record(t.Context(), tt.used); err != nil {
				t.Fatal(err)
			}
			item := dataCapItem(t.Context(), cfg, paths)
			if item.OK == tt.warning || item.Optional != tt.warning ||
				strings.Contains(item.Detail, "80% reached") != tt.warning {
				t.Fatalf("data cap status = %+v, want warning %t", item, tt.warning)
			}
		})
	}
}

//nolint:gocyclo // Exercises the readiness-item matrix in one isolated environment.
func TestReadinessItemBranches(t *testing.T) {
	sys, home := testSystem(t)
	paths, err := (&wiring{sys: sys}).paths()
	if err != nil {
		t.Fatal(err)
	}
	if missing := configItem(paths, "", nil); !missing.OK || !strings.Contains(missing.Detail, "does not exist") {
		t.Fatalf("config that does not exist = %+v", missing)
	}
	if err := errors.Join(ensureDirs(paths.Config), os.WriteFile(paths.ConfigFile(), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	valid := configItem(paths, "", nil)
	if !valid.OK || valid.Detail != paths.ConfigFile() {
		t.Fatalf("valid config = %+v", valid)
	}
	warning := configItem(paths, "private config", nil)
	if !strings.Contains(warning.Detail, "private config") {
		t.Fatalf("warning = %+v", warning)
	}
	invalid := configItem(paths, "", errors.New("invalid config"))
	if invalid.Hint == "" {
		t.Fatalf("invalid config = %+v", invalid)
	}
	for _, goos := range []string{"linux", "darwin", "windows", "plan9"} {
		other := sys
		other.GOOS = goos
		w := &wiring{sys: other}
		if item := w.ffmpegItem(t.Context(), w.tools(paths), config.Default()); item.Hint == "" || item.HintKey == "" {
			t.Fatalf("ffmpeg on %s = %+v", goos, item)
		}
	}

	cfg := config.Default()
	cfg.DataCap.Limit = 100
	usage := budget.New(filepath.Join(paths.Data, "usage.json"), 100, budget.Month)
	if err := usage.Record(t.Context(), 80); err != nil {
		t.Fatal(err)
	}
	if item := dataCapItem(t.Context(), cfg, paths); item.OK || !item.Optional ||
		!strings.Contains(item.Detail, "80%") {
		t.Fatalf("80%% data cap = %+v", item)
	}
	if err := usage.Record(t.Context(), 20); err != nil {
		t.Fatal(err)
	}
	usedUp := dataCapItem(t.Context(), cfg, paths)
	if usedUp.Hint == "" {
		t.Fatalf("used-up cap = %+v", usedUp)
	}
	if err := os.WriteFile(filepath.Join(paths.Data, "usage.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if item := dataCapItem(t.Context(), cfg, paths); item.OK || item.Detail == "" {
		t.Fatalf("invalid usage = %+v", item)
	}

	cfg.Reserve = config.ByteSize(^uint64(0))
	if item := workDirItem(cfg, paths); item.OK || item.Hint == "" {
		t.Fatalf("low work space = %+v", item)
	}
	badPath := filepath.Join(home, "work-file")
	if err := os.WriteFile(badPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.WorkDir = badPath
	if item := workDirItem(cfg, paths); item.Detail == "" || item.Hint == "" {
		t.Fatalf("bad work path = %+v", item)
	}

	ram := filepath.Join(home, "ram")
	if err := os.Mkdir(ram, 0o700); err != nil {
		t.Fatal(err)
	}
	sys.Exists = func(path string) bool { return path == ram }
	w := &wiring{sys: sys}
	cfg.RAMDisk = ram
	if item := w.ramItem(cfg); !item.OK {
		t.Fatalf("RAM disk = %+v", item)
	}
	sys.Exists = func(string) bool { return false }
	w.sys = sys
	cfg.RAMDisk = "auto"
	if item := w.ramItem(cfg); item.OK {
		t.Fatalf("unavailable RAM disk = %+v", item)
	}
}

func TestPrivateDirectoryChecks(t *testing.T) {
	private := filepath.Join(t.TempDir(), "private")
	if err := privateDir(private); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := privateDir(file); err == nil {
		t.Fatal("regular file accepted as private directory")
	}
	if err := privateDir(filepath.Join(file, "child")); err == nil {
		t.Fatal("non-directory parent accepted")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(private, 0o755); err != nil { //nolint:gosec // intentionally insecure fixture
			t.Fatal(err)
		}
		if err := privateDir(private); err == nil {
			t.Fatal("world-readable private directory accepted")
		}
	}
}

func TestServiceTemplatesKeepDenoAndSetupAccountSafe(t *testing.T) {
	deploy := filepath.Join("..", "..", "deploy")
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(deploy, path)) // #nosec G304 -- fixed repository templates
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	systemd := read(filepath.Join("systemd", "yt2aorg.service"))
	if strings.Contains(systemd, "MemoryDenyWriteExecute=true") ||
		!strings.Contains(systemd, "EnvironmentFile=-") {
		t.Fatalf("unsafe systemd template:\n%s", systemd)
	}
	openrc := read(filepath.Join("openrc", "yt2aorg"))
	if strings.Contains(openrc, "supervisor_args=") ||
		!strings.Contains(openrc, "supervise_daemon_args=") {
		t.Fatalf("unsafe OpenRC template:\n%s", openrc)
	}
	installer := read("install.sh")
	for _, required := range []string{"runuser", "adduser"} {
		if !strings.Contains(installer, required) {
			t.Fatalf("Unix installer lacks %q", required)
		}
	}
	powershell := read("install.ps1")
	if strings.Contains(powershell, "$home") ||
		!strings.Contains(powershell, "$env:ProgramFiles") ||
		!strings.Contains(powershell, "Protect-ServiceTools") {
		t.Fatalf("unsafe PowerShell service installer")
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
	started := make(chan struct{}, 2)
	w.sys.BuildServer = func(
		ctx context.Context, cfg config.Config, paths config.Paths, logger *slog.Logger,
	) ([]ServerComponent, io.Closer, error) {
		components, closer, err := w.buildDefaultServer(ctx, cfg, paths, logger)
		if err != nil {
			return nil, closer, err
		}
		for i, component := range components {
			components[i] = func(ctx context.Context) error {
				started <- struct{}{}
				return component(ctx)
			}
		}
		return components, closer, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.serve(ctx, cfg, paths) }()
	for range 2 {
		select {
		case <-started:
		case err := <-done:
			t.Fatalf("server stopped before components started: %v", err)
		case <-ctx.Done():
			t.Fatalf("server startup: %v", ctx.Err())
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serve: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.Data, "jobs.sqlite")); err != nil {
		t.Fatalf("default database: %v", err)
	}
}

func TestServeRunsEveryInjectedComponentAndClosesIt(t *testing.T) {
	for _, test := range []struct {
		name    string
		workers int
		bot     bool
	}{
		{"one worker without bot", 1, false},
		{"three workers with bot", 3, true},
	} {
		t.Run(test.name, func(t *testing.T) {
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
			cfg := config.Default()
			cfg.Threads.Downloads = test.workers
			count := test.workers
			if test.bot {
				count++
			}
			started := make(chan struct{}, count)
			closed := make(chan struct{})
			closeOnce := sync.Once{}
			components := make([]ServerComponent, 0, count)
			for range count {
				components = append(components, func(ctx context.Context) error {
					started <- struct{}{}
					<-ctx.Done()
					return nil
				})
			}
			w.sys.BuildServer = func(
				context.Context, config.Config, config.Paths, *slog.Logger,
			) ([]ServerComponent, io.Closer, error) {
				return components, closerFunc(func() error {
					closeOnce.Do(func() { close(closed) })
					return nil
				}), nil
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- w.serve(ctx, cfg, paths) }()
			for range count {
				select {
				case <-started:
				case <-time.After(time.Second):
					t.Fatal("component did not start")
				}
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			select {
			case <-closed:
			default:
				t.Fatal("server assembly was not closed")
			}
		})
	}
}

func TestDefaultServerUsesConfiguredWorkerCount(t *testing.T) {
	for _, threads := range []config.Threads{{Downloads: 1, Live: 1}, {Downloads: 3, Live: 2}} {
		t.Run(fmt.Sprintf("%d workers", threads.Downloads), func(t *testing.T) {
			sys, _ := testSystem(t)
			w := &wiring{sys: sys}
			paths, err := w.paths()
			if err != nil {
				t.Fatal(err)
			}
			cfg := config.Default()
			cfg.Threads.Downloads, cfg.Threads.Live = threads.Downloads, threads.Live
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			components, closer, err := w.buildDefaultServer(t.Context(), cfg, paths, logger)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = closer.Close() })
			if want := threads.Downloads + threads.Live + 2; len(components) != want {
				t.Fatalf("got %d components; want %+v workers, one observer and one that deletes old downloads", len(components), threads)
			}
		})
	}
}

func TestServeCancelsInjectedComponentsOnFailure(t *testing.T) {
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
	componentErr := errors.New("component failed")
	closeErr := errors.New("close failed")
	cancelled := make(chan struct{}, 2)
	closed := false
	w.sys.BuildServer = func(
		context.Context, config.Config, config.Paths, *slog.Logger,
	) ([]ServerComponent, io.Closer, error) {
		wait := func(ctx context.Context) error {
			<-ctx.Done()
			cancelled <- struct{}{}
			return nil
		}
		return []ServerComponent{
			func(context.Context) error { return componentErr },
			wait,
			wait,
		}, closerFunc(func() error {
			closed = true
			return closeErr
		}), nil
	}
	err = w.serve(t.Context(), config.Default(), paths)
	if !errors.Is(err, componentErr) {
		t.Fatalf("serve error = %v", err)
	}
	if !errors.Is(err, closeErr) {
		t.Fatalf("serve close error = %v", err)
	}
	for range 2 {
		select {
		case <-cancelled:
		case <-time.After(time.Second):
			t.Fatal("component was not cancelled")
		}
	}
	if !closed {
		t.Fatal("failed server assembly was not closed")
	}
}

func TestBuildDefaultServerCleansUpTelegramFailure(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Telegram.Users = []config.TelegramUser{{ID: 1, Role: corebot.RoleAdmin}}
	cfg.Telegram.TokenFile = "../outside"
	logger, err := w.serverLogger(cfg)
	if err != nil {
		t.Fatal(err)
	}
	components, closer, err := w.buildDefaultServer(t.Context(), cfg, paths, logger)
	if err == nil || closer != nil || components != nil {
		t.Fatalf("build = components %v closer %v err %v", components, closer, err)
	}
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

type wireResolver struct {
	entries []ports.Entry
}

func (r *wireResolver) Entries(context.Context, string, domain.FetchOptions) ([]ports.Entry, error) {
	return append([]ports.Entry(nil), r.entries...), nil
}

func (r *wireResolver) Probe(context.Context, string, domain.FetchOptions) (domain.Info, error) {
	return domain.Info{}, errors.New("probe not configured")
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
	cfg.Log.Format = "text"
	cfg.Log.Level = "debug"
	text, err := w.serverLogger(cfg)
	if err != nil {
		t.Fatal(err)
	}
	text.Debug("text")
	w.sys.LogOutput = nil
	discarded, err := w.serverLogger(cfg)
	if err != nil {
		t.Fatal(err)
	}
	discarded.Info("discarded")
	cfg.Log.Level = "invalid"
	if _, err := w.serverLogger(cfg); err == nil {
		t.Fatal("invalid log level accepted")
	}
	cfg.Log.Level = "info"
	cfg.Log.Format = "invalid"
	if _, err := w.serverLogger(cfg); err == nil {
		t.Fatal("invalid log format accepted")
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
	cfg := config.Default()
	cfg.Web.Enabled = false // nobody could complete the setup
	if err := w.serve(t.Context(), cfg, paths); err == nil {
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
	cfg.MaxWork = 1 << 30
	cfg.DataCap.Limit = 1000
	status, err = w.serverStatus(t.Context(), cfg, paths)
	if err != nil || !checkNamed(status.Checks, "storage cap") || !checkNamed(status.Checks, "data cap") {
		t.Fatalf("cap status = %+v %v", status, err)
	}
	cfg.Telegram.TokenFile = "../outside"
	status, err = w.serverStatus(t.Context(), cfg, paths)
	if err != nil || status.BotReason != "invalid_config" {
		t.Fatalf("invalid bot status = %+v %v", status, err)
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
	runner, err := (&sharedArchiver{w: w, cfg: config.Default(), paths: paths}).runner(
		t.Context(), domain.Job{URL: "https://example.test/video"}, nil)
	if err != nil {
		t.Fatalf("job runner: %v", err)
	}
	archiver, ok := runner.(*app.Archiver)
	if !ok || archiver.WorkDir != paths.Work {
		t.Fatalf("runner = %+v", runner)
	}
}

func TestJobRunnerRetriesAfterConstructionFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	sys, _ := testSystem(t)
	w := &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	factory := (&sharedArchiver{w: w, cfg: config.Default(), paths: paths}).runner
	if _, err := factory(t.Context(), domain.Job{}, nil); err == nil {
		t.Fatal("runner built without yt-dlp")
	}
	fakeYtDlp(t, w, paths)
	if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
		t.Fatal(err)
	}
	runner, err := factory(t.Context(), domain.Job{}, nil)
	if err != nil {
		t.Fatalf("runner did not retry construction: %v", err)
	}
	if _, ok := runner.(*app.Archiver); !ok {
		t.Fatalf("runner = %T", runner)
	}
}

func TestSharedArchiverSelectsLiveRunner(t *testing.T) {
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
	cfg := config.Default()
	store, err := w.openJobs(t.Context(), cfg, paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	shared := &sharedArchiver{w: w, cfg: cfg, paths: paths, segments: store}
	runner, err := shared.runner(t.Context(), domain.Job{
		Kind: domain.JobLive, Options: domain.JobOptions{Fetch: domain.FetchOptions{}},
	}, func(app.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	live, ok := runner.(*app.LiveArchiver)
	if !ok || live.Segments != store || live.Recorder == nil {
		t.Fatalf("runner = %#v", runner)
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
	service, transport, err := w.telegram(
		t.Context(), cfg, paths, store, store,
		w.newLookupResolver(cfg, paths, nil), nil, nil)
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
	service, transport, err := w.telegram(
		t.Context(), cfg, paths, store, store,
		w.newLookupResolver(cfg, paths, nil), nil, nil)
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

// fakeYtDlp installs what the server needs to be ready: yt-dlp and ffmpeg.
func fakeYtDlp(t *testing.T, w *wiring, paths config.Paths) {
	t.Helper()
	fakeTools(t, w, paths, "yt-dlp", "ffmpeg")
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
