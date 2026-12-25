package wire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	telegramadapter "github.com/4r04x4t/YT2Aorg/internal/adapters/telegram"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/tools"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/urlcheck"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/ytdlp"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	corebot "github.com/4r04x4t/YT2Aorg/internal/core/bot"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func (w *wiring) newJobService(ctx context.Context, cfg config.Config, paths config.Paths) (cli.JobService, error) {
	store, err := w.openJobs(ctx, cfg, paths)
	if err != nil {
		return nil, err
	}
	logger, err := w.serverLogger(cfg)
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	archived, err := w.archivedVideos()
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	parts, err := w.newAccessParts(cfg, paths, store, w.reportAccess)
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	kept, err := w.keptDownloads(cfg, paths, store, logger)
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	routes, err := w.siteRoutes(cfg, paths)
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	return &queueService{
		Store: store, access: parts.guard, kept: kept, holds: w.holdDesk(cfg, paths, store), routes: routes,
		newResolver: func(ctx context.Context) (ports.Resolver, error) { return w.newLookup(ctx, cfg, paths, parts.files) },
		archived:    archived,
		logger:      logger,
	}, nil
}

// newLookup builds the yt-dlp of a command that only looks up links. It has no
// progress to show, so what yt-dlp leaves out goes to the log. files, when set,
// opens the login sessions.
func (w *wiring) newLookup(
	ctx context.Context,
	cfg config.Config,
	paths config.Paths,
	files ports.SessionFiles,
) (ports.Resolver, error) {
	logger, err := w.serverLogger(cfg)
	if err != nil {
		return nil, err
	}
	yt, err := w.newYtDlp(ctx, cfg, paths, logYtDlpWarning(logger))
	if err != nil {
		return nil, err
	}
	yt.UseSessions(files)
	return newSiteRunner(yt, cfg, w.sys.Now), nil
}

type queueService struct {
	*sqlstore.Store
	kept        app.KeptDownloads
	holds       *app.HoldDesk
	archived    app.ArchivedVideos
	logger      *slog.Logger
	access      *access.Guard
	routes      app.SiteRoutes
	newResolver func(context.Context) (ports.Resolver, error)
	once        sync.Once
	resolver    ports.Resolver
	resolverErr error
}

func (s *queueService) Add(
	ctx context.Context,
	urls []string,
	options app.Options,
) ([]domain.Job, error) {
	s.once.Do(func() { s.resolver, s.resolverErr = s.newResolver(ctx) })
	if s.resolverErr != nil {
		return nil, fmt.Errorf("open job resolver: %w", s.resolverErr)
	}
	return (app.JobSubmitter{
		Store: s.Store, Resolver: s.resolver, Access: s.access, Archived: s.archived, Routes: s.routes,
		OnWarning: func(err error) { s.logger.Warn("jobs add", "error", withoutAddresses(err.Error())) },
	}).Submit(ctx, urls, options, 0, 0)
}

// Downloaded returns the video of a job that is on the disk of this computer.
func (s *queueService) Downloaded(jobID string) (app.KeptDownload, bool) { return s.kept.Of(jobID) }

// HoldState describes a hold of the uploads.
func (s *queueService) HoldState(ctx context.Context) (app.UploadHoldState, error) {
	return s.holds.State(ctx)
}

func (w *wiring) openJobs(ctx context.Context, cfg config.Config, paths config.Paths) (*sqlstore.Store, error) {
	path, err := jobDatabasePath(cfg.Server.Database, paths.Data)
	if err != nil {
		return nil, err
	}
	var opts []sqlstore.Option
	if w.sys.Now != nil {
		opts = append(opts, sqlstore.WithNow(w.sys.Now))
	}
	store, err := sqlstore.Open(ctx, path, opts...)
	if err != nil {
		return nil, fmt.Errorf("open job queue %s: %w", path, err)
	}
	if cfg.Server.Retention > 0 {
		now := time.Now()
		if w.sys.Now != nil {
			now = w.sys.Now()
		}
		if _, err := store.Prune(ctx, now.Add(-cfg.Server.Retention.Std())); err != nil {
			_ = store.Close()
			return nil, err
		}
	}
	return store, nil
}

func (w *wiring) serve(ctx context.Context, cfg config.Config, paths config.Paths) (err error) {
	if err := cfg.Validate(); err != nil {
		return err
	}
	logger, err := w.serverLogger(cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, w.closeRoutes()) }()
	// The live recorder and Go's HTTP server write to the default logger.
	slog.SetDefault(logger)
	status, err := w.serverStatus(ctx, cfg, paths)
	if err != nil {
		return err
	}
	if !status.Ready && !status.WebEnabled {
		return errors.New("server is not ready; run `yt2aorg setup`")
	}
	message := "server ready"
	if !status.Ready {
		message = "server waits for its setup"
	}
	logger.Info(
		message,
		"version", w.info.Version,
		"database", status.Database,
		"workers", max(cfg.Threads.Downloads, 1),
		"live_workers", max(cfg.Threads.Live, 1),
	)
	w.logLeftovers(cfg, paths, logger)
	components, closer, err := w.buildServer(ctx, cfg, paths, logger)
	if err != nil {
		if closer != nil {
			err = errors.Join(err, closer.Close())
		}
		return err
	}
	defer func() {
		if closer != nil {
			err = errors.Join(err, closer.Close())
		}
	}()
	err = runServerComponents(ctx, components)
	const next = "jobs that were in work are in the queue again and go on when the server runs again"
	if ctx.Err() != nil {
		logger.Info("server stopped", "reason", "it was told to stop", "goes_on", next, "help", "start it again with `yt2aorg serve`")
	} else if err != nil {
		logger.Error("server stopped", "reason", "a part of it failed", "error", withoutAddresses(err.Error()),
			"goes_on", next, "help", "solve the problem, then start it again with `yt2aorg serve`")
	}
	return err
}

func (w *wiring) buildServer(
	ctx context.Context,
	cfg config.Config,
	paths config.Paths,
	logger *slog.Logger,
) ([]ServerComponent, io.Closer, error) {
	if w.sys.BuildServer != nil {
		return w.sys.BuildServer(ctx, cfg, paths, logger)
	}
	return w.assembleServer(ctx, cfg, paths, logger, cfg.Web.Enabled)
}

// buildDefaultServer builds the queue, the observer and the bot without the web
// interface.
func (w *wiring) buildDefaultServer(
	ctx context.Context,
	cfg config.Config,
	paths config.Paths,
	logger *slog.Logger,
) (components []ServerComponent, closer io.Closer, err error) {
	return w.assembleServer(ctx, cfg, paths, logger, false)
}

func (w *wiring) assembleServer(
	ctx context.Context,
	cfg config.Config,
	paths config.Paths,
	logger *slog.Logger,
	withWeb bool,
) (components []ServerComponent, closer io.Closer, err error) {
	if w.pace == nil {
		w.pace = &ytdlp.Pace{}
	}
	store, err := w.openJobs(ctx, cfg, paths)
	if err != nil {
		return nil, nil, err
	}
	closer = store
	defer func() {
		if err != nil {
			err = errors.Join(err, store.Close())
			closer = nil
		}
	}()
	ways, err := w.newSiteWays(cfg, paths)
	if err != nil {
		return nil, nil, err
	}
	logIgnoredSettings(ctx, ways.desk, logger)
	if err := w.offerTunnels(); err != nil {
		logger.Warn("commands beside the server cannot use its VPN", "error", err)
	}
	parts, err := w.newAccessParts(cfg, paths, store, func(err error) {
		logger.Warn("login session", "error", err)
	})
	if err != nil {
		return nil, nil, err
	}
	archived, err := w.archivedVideos()
	if err != nil {
		return nil, nil, err
	}
	web := w.newInterfaces(ctx, cfg, paths, interfaceParts{
		store: store, access: parts, archived: archived, logger: logger, ways: ways,
	}, withWeb)
	parts.sessions.Waiters = web.store // the page shows the jobs that start with a new login
	shared := &sharedArchiver{w: w, cfg: cfg, paths: paths, segments: web.store, jobs: web.store, logger: logger, access: parts}
	w.reviewWaitingJobs(ctx, cfg, paths, store, logger)
	running := &app.RunningJobs{}
	telegramBot, telegramTransport, err := w.telegram(
		ctx, cfg, paths, running.Store(web.store), store, web.lookup, parts, logger, web.extendBot)
	if err != nil {
		return nil, nil, err
	}
	cooldown, pacer := &app.SiteCooldown{}, &app.SitePacer{}
	pauses := &app.PauseNotices{Jobs: web.store, Logger: logger, Now: w.sys.Now}
	if telegramBot != nil {
		pauses.Notifier = telegramBot
	}
	kept, err := w.keptDownloads(cfg, paths, store, logger)
	if err != nil {
		return nil, nil, err
	}
	dispatchers, err := newDispatchers(cfg, dispatcherParts{
		store:    web.store,
		runner:   web.hub.Runner(shared.runner),
		notifier: jobNotifier(telegramBot),
		cooldown: cooldown,
		pauses:   pauses,
		archived: archived,
		pacer:    pacer,
		routes:   ways.routes,
		running:  running,
		access:   parts.guard,
		logger:   logger,

		downloaded: kept.Ready,
	})
	if err != nil {
		return nil, nil, err
	}
	web.hold = dispatchers[0].Hold // all of them have the same one
	web.hold.OnChange = web.holdChanged
	for _, dispatcher := range dispatchers {
		components = append(components, whenReady(web.gate, dispatcher.Run))
	}
	watch := web.holdWatch(telegramBot, logger)
	components = append(components, func(ctx context.Context) error { // what looks after the disk
		return runServerComponents(ctx, []ServerComponent{kept.Run, watch.Run})
	})
	observer := &app.Observer{
		Channels: store,
		Jobs:     web.store,
		Feed:     ways.feed,
		Resolver: web.lookup,
		Archive:  shared,
		Archived: archived,
		Cooldown: cooldown,
		Routes:   ways.routes,
		Pacer:    pacer,
		Pause:    app.RandomPause(cfg.RateLimit.SleepMin.Std(), cfg.RateLimit.SleepMax.Std()),
		Pauses:   pauses,
		Access:   parts.guard,
		// Sources of bot users were checked when they were added. The address
		// behind a name can change, so every request checks again.
		URLPolicy: ways.sources,
		Fetch:     siteFetch(cfg),
		Comments:  cfg.CommentOptions(),
		Chat:      cfg.ChatMode(),
		Now:       w.sys.Now,
		OnErr:     logObserverError(logger),
		OnTrouble: channelTrouble(telegramBot),
	}
	components = append(components, whenReady(web.gate, func(ctx context.Context) error {
		return observer.Run(ctx, 30*time.Second)
	}))
	if withWeb {
		components = append(components, web.components(ctx, shared, running, cooldown, pauses, telegramBot)...)
	}
	if telegramTransport != nil {
		components = append(components, func(ctx context.Context) error {
			return telegramTransport.Run(ctx, telegramBot, telegramadapter.RunOptions{
				PublicURL: cfg.Telegram.PublicURL,
				Listen:    cfg.Telegram.WebhookListen,
			})
		}, pauses.Run)
	}
	return components, closer, nil
}

// channelTrouble returns nil when Telegram is off.
func channelTrouble(telegramBot *corebot.Bot) func(context.Context, domain.Channel, app.ChannelHealth) error {
	if telegramBot == nil {
		return nil
	}
	return telegramBot.ChannelTrouble
}

// jobNotifier returns nil when Telegram is off. Storing the nil *Bot in the
// interface instead would make it non-nil and crash the dispatcher.
func jobNotifier(telegramBot *corebot.Bot) ports.Notifier {
	if telegramBot == nil {
		return nil
	}
	return telegramBot
}

func runServerComponents(ctx context.Context, components []ServerComponent) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan error, len(components))
	for _, component := range components {
		component := component
		go func() { results <- component(runCtx) }()
	}
	var runErr error
	for range components {
		workerErr := <-results
		// Once the server stops, a cancellation is only the echo of that stop.
		// Reporting it would make a fatal error look like a normal shutdown.
		if workerErr != nil && (runCtx.Err() == nil || !errors.Is(workerErr, context.Canceled)) {
			runErr = errors.Join(runErr, workerErr)
			cancel()
		}
	}
	return runErr
}

// queueStatus checks what the queue needs, without the web interface.
func (w *wiring) queueStatus(
	ctx context.Context,
	cfg config.Config,
	paths config.Paths,
) (cli.ServerStatus, error) {
	manager := w.tools(paths)
	work := workDirItem(cfg, paths)
	checks := []cli.CheckItem{
		w.managedItem(ctx, manager, tools.YtDlp),
		w.managedItem(ctx, manager, tools.Deno),
		w.ffmpegItem(ctx, manager, cfg),
		w.uncheckedKeysItem(cfg),
		work,
	}
	required := []string{"yt-dlp", "Internet Archive keys"}
	if work.DetailKey == fullDiskText {
		// The queue waits until there is room, and the interfaces can say so meanwhile.
		checks[len(checks)-1].Optional = true
	} else {
		required = append(required, workDirName)
	}
	if joinsStreams(cfg) {
		required = append(required, tools.FFmpeg)
	}
	if cfg.Cookies != "" {
		checks = append(checks, cookiesItem(cfg.Cookies))
		required = append(required, cookiesFileName)
	}
	if cfg.MaxWork > 0 {
		checks = append(checks, storageCapItem(cfg))
	}
	if cfg.DataCap.Limit > 0 {
		checks = append(checks, dataCapItem(ctx, cfg, paths))
	}
	database, err := jobDatabasePath(cfg.Server.Database, paths.Data)
	if err != nil {
		return cli.ServerStatus{}, err
	}
	status := cli.ServerStatus{
		Version:   w.info.Version,
		DataDir:   paths.Data,
		Database:  database,
		Workers:   cfg.Threads.Downloads,
		Checks:    checks,
		BotUsers:  len(cfg.Telegram.Users),
		BotReason: "no_users",
	}
	status.Ready = !slices.ContainsFunc(required, func(name string) bool { return !checkNamed(checks, name) })
	here := w.place()
	status.JobsCommand, status.ChannelsCommand = here.command("jobs", "add"), here.command("channels", "add")
	if len(cfg.Telegram.Users) > 0 {
		tokenPath, err := telegramTokenPath(cfg.Telegram.TokenFile, paths.Config)
		switch {
		case err != nil:
			status.BotReason = "invalid_config"
		case tokenMissing(w.sys.Getenv, tokenPath):
			status.BotReason = "missing_token"
		default:
			status.BotEnabled = true
			status.BotReason = ""
		}
	}
	return status, nil
}

func tokenMissing(getenv func(string) string, path string) bool {
	_, err := telegramadapter.LoadToken(getenv, path)
	return err != nil
}

func checkNamed(checks []cli.CheckItem, name string) bool {
	for _, check := range checks {
		if check.Name == name {
			return check.OK
		}
	}
	return false
}

func (w *wiring) telegram(
	ctx context.Context,
	cfg config.Config,
	paths config.Paths,
	jobs ports.JobStore,
	channels ports.ChannelStore,
	resolver ports.Resolver,
	parts *accessParts,
	logger *slog.Logger,
	extend ...func(*corebot.Options),
) (*corebot.Bot, *telegramadapter.Transport, error) {
	if len(cfg.Telegram.Users) == 0 {
		return nil, nil, nil
	}
	tokenPath, err := telegramTokenPath(cfg.Telegram.TokenFile, paths.Config)
	if err != nil {
		return nil, nil, err
	}
	token, err := telegramadapter.LoadToken(w.sys.Getenv, tokenPath)
	if err != nil {
		return nil, nil, nil
	}
	transportOptions := append([]telegramadapter.Option(nil), w.sys.TelegramOptions...)
	transportOptions = append(transportOptions, telegramadapter.WithLogger(logger))
	transport, err := telegramadapter.New(token, transportOptions...)
	if err != nil {
		return nil, nil, err
	}
	if resolver == nil {
		yt, err := w.newYtDlp(ctx, cfg, paths, logYtDlpWarning(logger))
		if err != nil {
			return nil, nil, err
		}
		resolver = newSiteRunner(yt, cfg, w.sys.Now)
	}
	archived, err := w.archivedVideos()
	if err != nil {
		return nil, nil, err
	}
	routes, err := w.siteRoutes(cfg, paths)
	if err != nil {
		return nil, nil, err
	}
	links, err := w.linkCheck(cfg, paths, urlcheck.WithAllowGeneric(cfg.Telegram.AllowGenericURLs))
	if err != nil {
		return nil, nil, err
	}
	desk, err := w.routeDesk(cfg, paths, nil)
	if err != nil {
		return nil, nil, err
	}
	pauses, _ := channels.(corebot.PauseLister) // jobs and channels are one database
	users := make([]corebot.User, len(cfg.Telegram.Users))
	for i, user := range cfg.Telegram.Users {
		users[i] = corebot.User{ID: user.ID, Role: user.Role, Language: user.Language}
	}
	if parts == nil {
		parts = &accessParts{}
	}
	options := corebot.Options{
		Logins:   parts.sessions,
		Access:   parts.guard,
		Store:    jobs,
		Pauses:   pauses,
		Routes:   desk,
		Resolver: resolver,
		Archived: archived,
		Client:   transport.Client(),
		Users:    users,

		ServerCommand: w.place().job,
		Channels: &app.ChannelManager{
			Channels: channels,
			Resolver: resolver,
			Fetch:    siteFetch(cfg),
			Routes:   routes,
			Now:      w.sys.Now,
		},
		DefaultOptions: domain.JobOptions{
			Collection: cfg.Collection,
			Fetch:      siteFetch(cfg),
			Comments:   cfg.CommentOptions(),
			Chat:       cfg.ChatMode(),
		},
		MaxPendingPreviews:    cfg.Telegram.MaxPendingPreviews,
		MaxQueuedJobs:         cfg.Telegram.MaxQueuedJobs,
		MaxEntriesPerLink:     cfg.Telegram.MaxEntriesPerLink,
		MaxConcurrentResolves: cfg.Telegram.MaxConcurrentResolves,
		ResolveTimeout:        cfg.Telegram.ResolveTimeout.Std(),
		PreviewTTL:            cfg.Telegram.PreviewTTL.Std(),
		URLPolicy:             links,
		Check: func(ctx context.Context, lang string) (string, error) {
			return w.telegramCheck(ctx, lang, paths)
		},
	}
	for _, change := range extend {
		change(&options)
	}
	service, err := corebot.New(options)
	if err != nil {
		return nil, nil, err
	}
	return service, transport, nil
}

// telegramCheck lists the readiness checks for a chat in lang, and how to repair
// what is missing.
func (w *wiring) telegramCheck(ctx context.Context, lang string, paths config.Paths) (string, error) {
	items, err := w.Check(ctx, paths)
	if err != nil {
		return "", err
	}
	bundle, err := i18n.Load()
	if err != nil {
		return "", err
	}
	lines := make([]string, 0, len(items))
	for _, item := range items {
		status := "!"
		if item.OK {
			status = "✓"
		}
		item = translated(bundle, lang, item)
		lines = append(lines, fmt.Sprintf("%s %s: %s", status, cli.CheckName(bundle, lang, item.Name), item.Detail))
		if !item.OK && item.Hint != "" {
			lines = append(lines, "   "+bundle.T(lang, "cli.check.fix", map[string]string{"hint": item.Hint}))
		}
	}
	return strings.Join(lines, "\n"), nil
}

func telegramTokenPath(setting, configDir string) (string, error) {
	path := setting
	if path == "" {
		path = "telegram-token"
	}
	return pathInside(configDir, path, "telegram.token_file")
}

func jobDatabasePath(setting, dataDir string) (string, error) {
	path := setting
	if path == "" {
		path = "jobs.sqlite"
	}
	return pathInside(dataDir, path, "server.database")
}

func pathInside(baseDir, path, name string) (string, error) {
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	base, err := filepath.Abs(baseDir)
	if err != nil {
		return "", fmt.Errorf("resolve %s directory: %w", name, err)
	}
	absolute := filepath.Clean(filepath.Join(base, path))
	relative, err := filepath.Rel(base, absolute)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", name, err)
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("%s must stay inside its configured directory when relative", name)
	}
	return absolute, nil
}
