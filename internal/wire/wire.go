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
	"github.com/4r04x4t/YT2Aorg/internal/adapters/itemclaim"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/telegram"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/terminal"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/tools"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/workdir"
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
	// Host replaces what the web interface asks of the computer.
	Host Host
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
	w := &wiring{sys: sys, info: info, pace: &ytdlp.Pace{}, shared: &sharedRoutes{}}
	return cli.Deps{
		Paths:        w.paths,
		NewRunner:    w.newLocalRunner,
		Checker:      w,
		Setup:        w,
		Prompt:       terminal.New(os.Stdin, os.Stdout, int(os.Stdin.Fd())), // #nosec G115 -- small file descriptor
		NewJobs:      w.newJobService,
		NewQueueRun:  w.newQueueRun,
		RestoreQueue: w.restoreQueue,
		NewChannels:  w.newChannelService,
		NewAccess:    w.newAccess,
		NewRoutes:    w.newRoutes,
		Serve:        w.serve,
		ServerStatus: w.serverStatus,
		WebLogin:     w.webLogin,

		ServiceCommand: w.serviceCommand,
		Care:           serverCare{w},
	}
}

// wiring builds adapters from the system and the configuration.
type wiring struct {
	sys  System
	info buildinfo.Info
	// knownTools are tools that toolItem does not have to run again.
	knownTools map[string]cli.CheckItem
	// pace is shared by every yt-dlp runner of the process: those of the jobs, the bot,
	// the web interface and the observer.
	pace *ytdlp.Pace
	// shared holds the routes to the video sites, for the same reason.
	shared *sharedRoutes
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

// archiveClient builds the Internet Archive client for creds. more are options of
// one use of the client; those of the system still win.
func (w *wiring) archiveClient(
	creds iarchive.Credentials, uploadLimit config.ByteSize, more ...iarchive.Option,
) (*iarchive.Client, error) {
	opts := append([]iarchive.Option{
		iarchive.WithIdentifier(items{}.Identifier),
		iarchive.WithUserAgent("YT2Aorg/" + w.info.Version),
		iarchive.WithUploadRateLimit(int64(min(uint64(uploadLimit), 1<<62))),
	}, more...)
	return iarchive.New(creds, append(opts, w.sys.ArchiveOptions...)...)
}

// archivedVideos finds what archive.org has already. That needs no access keys.
func (w *wiring) archivedVideos() (app.ArchivedVideos, error) {
	store, err := w.archiveClient(iarchive.Credentials{}, 0)
	return app.ArchivedVideos{Archive: twitchArchive{store}, Items: w.items()}, err
}

func (w *wiring) items() items {
	return items{scanner: "YT2Aorg " + w.info.Version, now: w.sys.Now}
}

// newRunner builds the archiving engine for one command. What yt-dlp leaves out
// is reported to onEvent.
func (w *wiring) newRunner(ctx context.Context, cfg config.Config, paths config.Paths, upload bool, onEvent func(app.Event)) (cli.Runner, error) {
	var a *app.Archiver
	built, err := w.newArchiver(ctx, cfg, paths, upload, func(text string) { a.Warn(text) })
	if err != nil {
		return nil, err
	}
	a = built
	a.OnEvent = onEvent
	a.Pause = a.AnnouncedPause(cfg.RateLimit.SleepMin.Std(), cfg.RateLimit.SleepMax.Std())
	if upload {
		w.showLeftovers(cfg, paths, onEvent)
	}
	return a, nil
}

// newArchiver builds the archiving engine for cfg. onWarning receives what
// yt-dlp leaves out.
func (w *wiring) newArchiver(
	ctx context.Context,
	cfg config.Config,
	paths config.Paths,
	upload bool,
	onWarning func(string),
) (*app.Archiver, error) {
	yt, err := w.newYtDlp(ctx, cfg, paths, onWarning)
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
	logger, err := w.serverLogger(cfg)
	if err != nil {
		return nil, err
	}
	jobList, err := jobDatabasePath(cfg.Server.Database, paths.Data)
	if err != nil {
		return nil, err
	}
	store, err := w.archiveClient(creds, cfg.RateLimit.Upload, iarchive.WithBusyNotice(logArchiveWait(logger)),
		iarchive.WithRefusalMemory(refusalMemory{path: jobList}))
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
	extras, err := w.extras(cfg, paths, yt)
	if err != nil {
		return nil, err
	}
	routes, err := w.siteRoutes(cfg, paths)
	if err != nil {
		return nil, err
	}
	ramDir := w.ramDir(cfg)
	sites := newSiteRunner(yt, cfg, w.sys.Now)
	a := &app.Archiver{
		Resolver:     sites,
		Downloader:   sites,
		Holds:        refusalMemory{path: jobList},
		Store:        twitchArchive{store},
		Disk:         disk.Space{},
		Items:        w.items(),
		WorkDir:      workDir,
		JobList:      jobList,
		Dirs:         workdir.Dirs{},
		Claims:       itemclaim.Dir{Path: filepath.Join(paths.Data, "items")},
		RAMDir:       ramDir,
		ReserveBytes: uint64(cfg.Reserve),
		MaxWorkBytes: uint64(cfg.MaxWork),
		Workers:      cfg.Threads.Downloads,
		Uploads:      cfg.Threads.Uploads,
		Pause:        app.RandomPause(cfg.RateLimit.SleepMin.Std(), cfg.RateLimit.SleepMax.Std()),
		Extras:       extras,
		Routes:       routes,
	}
	a.Budget = dataBudget(cfg, paths)
	if upload {
		a.Sent = sentMemory{refusalMemory{path: jobList}}
	}
	return a, nil
}

// newYtDlp finds yt-dlp and prepares its work directory. onWarning receives what
// a successful call left out; it may be called from several goroutines.
func (w *wiring) newYtDlp(
	ctx context.Context,
	cfg config.Config,
	paths config.Paths,
	onWarning func(string),
) (*ytdlp.Runner, error) {
	ytdlpTool, err := w.tools(paths).Detect(ctx, tools.YtDlp)
	if err != nil {
		return nil, fmt.Errorf("yt-dlp not found (run `yt2aorg setup`): %w: %w", domain.ErrToolMissing, err)
	}
	workDir, err := w.workDir(cfg, paths)
	if err != nil {
		return nil, err
	}
	// Commands such as `jobs add` may run before the first archive run.
	if err := ensureDirs(workDir); err != nil {
		return nil, err
	}
	routes, err := w.routes(cfg, paths)
	if err != nil {
		return nil, err
	}
	return ytdlp.New(ytdlp.Options{
		Routes:        routes,
		RefuseProxies: w.refuseProxies(),
		Binary:        ytdlpTool.Path,
		ExtraArgs:     ytdlpArgs(cfg),
		Env:           toolEnv(w.tools(paths).BinDir()),
		// The private yt-dlp config that carries a proxy password lives in
		// the owner-only work directory.
		TempDir:       workDir,
		OnWarning:     onWarning,
		SleepRequests: cfg.RateLimit.SleepRequests.Std(),
		Pace:          w.pace,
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
