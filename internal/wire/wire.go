package wire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/budget"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/disk"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/telegram"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/terminal"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/tools"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/ytdlp"
	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// System holds what the wiring reads from the operating system, so tests can
// replace it.
type System struct {
	GOOS, GOARCH string
	Getenv       func(string) string
	Home         func() (string, error)
	Now          func() time.Time
	Exists       func(string) bool
	// ToolOptions are passed to the tool manager (tests point it at fakes).
	ToolOptions []tools.Option
	// ArchiveOptions are passed to the Internet Archive client.
	ArchiveOptions []iarchive.Option
	// TelegramOptions are passed to the Telegram transport (tests use an
	// isolated Bot API server).
	TelegramOptions []telegram.Option
	// LogOutput receives structured server logs (stderr in OS).
	LogOutput io.Writer
	// BuildServer replaces the production server assembly in lifecycle tests.
	BuildServer func(context.Context, config.Config, config.Paths, *slog.Logger) ([]ServerComponent, io.Closer, error)
}

// ServerComponent runs until context cancellation or a fatal runtime failure.
type ServerComponent func(context.Context) error

// OS returns the real operating system.
func OS() System {
	return System{
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		Getenv:    os.Getenv,
		Home:      os.UserHomeDir,
		Now:       time.Now,
		Exists:    func(p string) bool { _, err := os.Stat(p); return err == nil },
		LogOutput: os.Stderr,
	}
}

// Deps returns the command-line dependencies wired to the real adapters.
func Deps(sys System, info buildinfo.Info) cli.Deps {
	w := &wiring{sys: sys, info: info}
	return cli.Deps{
		Paths:       w.paths,
		NewRunner:   w.newStandaloneRunner,
		Checker:     w,
		Setup:       w,
		Prompt:      terminal.New(os.Stdin, os.Stdout, int(os.Stdin.Fd())), // #nosec G115 -- small file descriptor
		NewJobs:     w.newJobService,
		NewChannels: w.newChannelService,
		NewAccess: func(ctx context.Context, cfg config.Config, paths config.Paths) (cli.AccessService, error) {
			return w.newAccessService(ctx, cfg, paths)
		},
		Serve:        w.serve,
		ServerStatus: w.serverStatus,
	}
}

type standaloneRunner struct {
	inner  cli.Runner
	wiring *wiring
	cfg    config.Config
	paths  config.Paths
}

func (w *wiring) newStandaloneRunner(ctx context.Context, cfg config.Config, paths config.Paths, upload bool, onEvent func(app.Event)) (cli.Runner, error) {
	inner, err := w.newRunner(ctx, cfg, paths, upload, onEvent)
	if err != nil {
		return nil, err
	}
	return &standaloneRunner{inner: inner, wiring: w, cfg: cfg, paths: paths}, nil
}

func (r *standaloneRunner) ArchiveMany(ctx context.Context, urls []string, options app.Options) (report app.Report, err error) {
	if options.Fetch.CookiesExplicit && options.Fetch.ProxyExplicit {
		return r.inner.ArchiveMany(ctx, urls, options)
	}
	path, err := jobDatabasePath(r.cfg.Server.Database, r.paths.Data)
	if err != nil {
		return app.Report{}, err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return r.inner.ArchiveMany(ctx, urls, options)
	} else if err != nil {
		return app.Report{}, fmt.Errorf("inspect access database: %w", err)
	}
	store, err := r.wiring.openJobStore(ctx, r.cfg, r.paths, false)
	if err != nil {
		return app.Report{}, err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	shared := r.wiring.localAccess(store, r.cfg)
	options.FetchForURL = func(ctx context.Context, url string, fetch domain.FetchOptions) (domain.FetchOptions, error) {
		return shared.previewFetch(ctx, domain.LocalAccessOwner, url, fetch)
	}
	return r.inner.ArchiveMany(ctx, urls, options)
}

// wiring builds adapters from the system and the configuration.
type wiring struct {
	sys  System
	info buildinfo.Info
}

// paths returns the platform directories.
func (w *wiring) paths() (config.Paths, error) {
	home, err := w.sys.Home()
	if err != nil {
		return config.Paths{}, fmt.Errorf("find home directory: %w", err)
	}
	return config.DefaultPaths(w.sys.GOOS, w.sys.Getenv, home), nil
}

// tools returns the tool manager for paths.
func (w *wiring) tools(paths config.Paths) *tools.Manager {
	return tools.New(paths.Data, w.sys.ToolOptions...)
}

// credentials loads the Internet Archive keys.
func (w *wiring) credentials() (iarchive.Credentials, error) {
	home, _ := w.sys.Home()
	return iarchive.LoadCredentials(w.sys.Getenv, iarchive.DefaultConfigPaths(w.sys.Getenv, home))
}

// newRunner builds the archiving engine for cfg.
func (w *wiring) newRunner(ctx context.Context, cfg config.Config, paths config.Paths, upload bool, onEvent func(app.Event)) (cli.Runner, error) {
	yt, err := w.newYtDlp(ctx, cfg, paths)
	if err != nil {
		return nil, err
	}
	creds, err := w.credentials()
	switch {
	case errors.Is(err, iarchive.ErrNoCredentials) && upload:
		return nil, fmt.Errorf("%w (or use --dry-run to try without keys)", err)
	case err != nil && !errors.Is(err, iarchive.ErrNoCredentials):
		return nil, err
	}
	opts := append([]iarchive.Option{
		iarchive.WithIdentifier(items{}.Identifier),
		iarchive.WithUserAgent("YT2Aorg/" + w.info.Version),
		iarchive.WithUploadRateLimit(int64(min(uint64(cfg.RateLimit.Upload), 1<<62))),
	}, w.sys.ArchiveOptions...)
	store, err := iarchive.New(creds, opts...)
	if err != nil {
		return nil, err
	}
	workDir, err := w.workDir(cfg, paths)
	if err != nil {
		return nil, err
	}
	if err := ensureDirs(workDir, paths.Data); err != nil {
		return nil, err
	}
	ramDir := w.ramDir(cfg)
	a := &app.Archiver{
		Resolver:     yt,
		Downloader:   yt,
		Store:        store,
		Disk:         disk.Space{},
		Items:        items{scanner: "YT2Aorg " + w.info.Version, now: w.sys.Now},
		WorkDir:      workDir,
		RAMDir:       ramDir,
		ReserveBytes: uint64(cfg.Reserve),
		MaxWorkBytes: uint64(cfg.MaxWork),
		Workers:      cfg.Threads.Downloads,
		Uploads:      cfg.Threads.Uploads,
		OnEvent:      onEvent,
		Pause:        app.RandomPause(cfg.RateLimit.SleepMin.Std(), cfg.RateLimit.SleepMax.Std()),
	}
	if cfg.DataCap.Limit > 0 {
		a.Budget = budget.New(filepath.Join(paths.Data, "usage.json"),
			int64(min(uint64(cfg.DataCap.Limit), 1<<62)), budget.Period(cfg.DataCap.Period))
	}
	return a, nil
}

func (w *wiring) newYtDlp(ctx context.Context, cfg config.Config, paths config.Paths) (*ytdlp.Runner, error) {
	ytdlpTool, err := w.tools(paths).Detect(ctx, tools.YtDlp)
	if err != nil {
		return nil, fmt.Errorf("yt-dlp not found (run `yt2aorg setup`): %w", err)
	}
	workDir, err := w.workDir(cfg, paths)
	if err != nil {
		return nil, err
	}
	return ytdlp.New(ytdlp.Options{
		Binary:    ytdlpTool.Path,
		ExtraArgs: ytdlpArgs(cfg),
		Env:       toolEnv(w.tools(paths).BinDir()),
		// The private yt-dlp config that carries a proxy password lives in
		// the owner-only work directory.
		TempDir: workDir,
	}), nil
}

// compile-time checks
var (
	_ cli.Checker      = (*wiring)(nil)
	_ cli.Setup        = (*wiring)(nil)
	_ cli.JobService   = (*queueService)(nil)
	_ ports.DiskSpace  = disk.Space{}
	_ ports.DataBudget = (*budget.File)(nil)
)

// workDir returns the absolute work directory: yt-dlp runs inside it and the
// archiver compares paths, so a relative work_dir is resolved once here.
func (w *wiring) workDir(cfg config.Config, paths config.Paths) (string, error) {
	dir := cfg.WorkDir
	if dir == "" {
		dir = paths.Work
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("work directory %s: %w", dir, err)
	}
	return abs, nil
}

// ramDir returns the RAM disk directory to use, or "" when none is set up or
// it is not safe: it must be a real directory owned by this user and not
// accessible to others (see privateDir).
func (w *wiring) ramDir(cfg config.Config) string {
	dir := config.ResolveRAMDisk(cfg.RAMDisk, w.sys.GOOS, w.sys.Exists)
	if dir == "" {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil || privateDir(abs) != nil {
		return ""
	}
	return abs
}
