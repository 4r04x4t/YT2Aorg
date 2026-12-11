package wire

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/rss"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/secretbox"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	telegramadapter "github.com/4r04x4t/YT2Aorg/internal/adapters/telegram"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/tools"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/urlcheck"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	coreaccess "github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	corebot "github.com/4r04x4t/YT2Aorg/internal/core/bot"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func (w *wiring) newJobService(ctx context.Context, cfg config.Config, paths config.Paths) (cli.JobService, error) {
	store, err := w.openJobs(ctx, cfg, paths)
	if err != nil {
		return nil, err
	}
	shared := w.localAccess(store, cfg)
	return &queueService{
		Store: store,
		newResolver: func(ctx context.Context) (ports.Resolver, error) {
			resolver, err := w.newYtDlp(ctx, cfg, paths)
			if err != nil {
				return nil, err
			}
			return &scopedResolver{inner: resolver, fetch: shared.previewFetch, owner: domain.LocalAccessOwner}, nil
		},
	}, nil
}

func (w *wiring) localAccess(store *sqlstore.Store, cfg config.Config) *sharedArchiver {
	return &sharedArchiver{
		cfg: cfg, accessStore: store,
		sessions: &coreaccess.SessionPool{Store: store, Now: w.sys.Now},
		proxies:  &coreaccess.ProxyPool{Store: store, Now: w.sys.Now},
	}
}

type queueService struct {
	*sqlstore.Store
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
	return (app.JobSubmitter{Store: s.Store, Resolver: s.resolver}).Submit(
		ctx, urls, options, domain.LocalAccessOwner, 0)
}

func (w *wiring) jobRunner(cfg config.Config, paths config.Paths) app.JobRunnerFactory {
	shared := &sharedArchiver{w: w, cfg: cfg, paths: paths}
	return shared.runner
}

func (w *wiring) openJobs(ctx context.Context, cfg config.Config, paths config.Paths) (*sqlstore.Store, error) {
	return w.openJobStore(ctx, cfg, paths, true)
}

func (w *wiring) openJobStore(ctx context.Context, cfg config.Config, paths config.Paths, prune bool) (*sqlstore.Store, error) {
	path, err := jobDatabasePath(cfg.Server.Database, paths.Data)
	if err != nil {
		return nil, err
	}
	var opts []sqlstore.Option
	if w.sys.Now != nil {
		opts = append(opts, sqlstore.WithNow(w.sys.Now))
	}
	getenv := w.sys.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	key, keyErr := secretbox.LoadKey(getenv, paths.SecretKeyFile())
	if keyErr == nil {
		box, err := secretbox.New(key)
		if err != nil {
			return nil, err
		}
		opts = append(opts, sqlstore.WithSecretBox(box))
	} else if !errors.Is(keyErr, os.ErrNotExist) || getenv("YT2AORG_SECRET_KEY") != "" {
		return nil, fmt.Errorf("load access-data encryption key: %w", keyErr)
	}
	store, err := sqlstore.Open(ctx, path, opts...)
	if err != nil {
		return nil, fmt.Errorf("open job queue %s: %w", path, err)
	}
	if prune && cfg.Server.Retention > 0 {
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
	status, err := w.serverStatus(ctx, cfg, paths)
	if err != nil {
		return err
	}
	if !status.Ready {
		return errors.New("server is not ready; run `yt2aorg setup`")
	}
	logger.Info(
		"server ready",
		"version", w.info.Version,
		"database", status.Database,
		"workers", max(cfg.Threads.Downloads, 1),
	)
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
	return runServerComponents(ctx, components)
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
	return w.buildDefaultServer(ctx, cfg, paths, logger)
}

func (w *wiring) buildDefaultServer(
	ctx context.Context,
	cfg config.Config,
	paths config.Paths,
	logger *slog.Logger,
) (components []ServerComponent, closer io.Closer, err error) {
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
	shared := &sharedArchiver{
		w: w, cfg: cfg, paths: paths, segments: store, accessStore: store,
		sessions: &coreaccess.SessionPool{Store: store},
		proxies:  &coreaccess.ProxyPool{Store: store},
	}
	telegramBot, telegramTransport, err := w.telegram(ctx, cfg, paths, store, shared, logger)
	if err != nil {
		return nil, nil, err
	}
	workers := max(cfg.Threads.Downloads, 1)
	cooldown := &app.SiteCooldown{}
	owners := make([]string, workers)
	for index := range workers {
		owner, err := dispatcherOwner(index)
		if err != nil {
			return nil, nil, err
		}
		owners[index] = owner
	}
	for _, owner := range owners {
		dispatcher := &app.Dispatcher{
			Store:          store,
			Owner:          owner,
			RunnerFactory:  shared.runner,
			Notifier:       telegramBot,
			Cooldown:       cooldown,
			LeaseTTL:       cfg.Server.Lease.Std(),
			HeartbeatEvery: cfg.Server.Heartbeat.Std(),
			PollInterval:   cfg.Server.Poll.Std(),
			BackoffBase:    cfg.Server.BackoffBase.Std(),
			BackoffMax:     cfg.Server.BackoffMax.Std(),
			MaxAttempts:    cfg.Server.MaxAttempts,
			Logger:         logger,
			Pause:          app.RandomPause(cfg.RateLimit.SleepMin.Std(), cfg.RateLimit.SleepMax.Std()),
			RuntimeFetch: domain.FetchOptions{
				Proxy:       cfg.Proxy,
				CookiesFile: cfg.Cookies,
			},
		}
		components = append(components, dispatcher.Run)
	}
	observer := &app.Observer{
		Channels:        store,
		Jobs:            store,
		Cooldown:        cooldown,
		Feed:            rss.New("https://www.youtube.com"),
		Resolver:        shared,
		Archive:         shared,
		FetchForChannel: shared.channelFetch,
		Fetch: domain.FetchOptions{
			CookiesFile:   cfg.Cookies,
			Proxy:         cfg.Proxy,
			Streams:       domain.StreamMode(cfg.Streams),
			SleepRequests: cfg.RateLimit.SleepRequests.Std(),
		},
		Now: w.sys.Now,
		OnErr: func(err error) {
			logger.Error("observer check failed", "error", err)
		},
	}
	components = append(components, func(ctx context.Context) error {
		return observer.Run(ctx, 30*time.Second)
	})
	if telegramTransport != nil {
		components = append(components, func(ctx context.Context) error {
			return telegramTransport.Run(ctx, telegramBot, telegramadapter.RunOptions{
				PublicURL: cfg.Telegram.PublicURL,
				Listen:    cfg.Telegram.WebhookListen,
			})
		})
	}
	return components, closer, nil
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
		if workerErr != nil {
			runErr = errors.Join(runErr, workerErr)
			cancel()
		}
	}
	return runErr
}

func (w *wiring) serverStatus(
	ctx context.Context,
	cfg config.Config,
	paths config.Paths,
) (cli.ServerStatus, error) {
	manager := w.tools(paths)
	checks := []cli.CheckItem{
		w.toolItem(ctx, manager, tools.YtDlp, "run `yt2aorg setup`"),
		w.toolItem(ctx, manager, tools.Deno, "run `yt2aorg setup`"),
		w.toolItem(ctx, manager, tools.FFmpeg, ffmpegHint(w.sys.GOOS)),
		w.keysItem(),
		workDirItem(cfg, paths),
	}
	if cfg.MaxWork > 0 {
		checks = append(checks, cli.CheckItem{
			Name: "storage cap", OK: true, Optional: true,
			Detail: fmt.Sprintf("%s maximum work size", cfg.MaxWork),
		})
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
	status.Ready = checkNamed(checks, "yt-dlp") && checkNamed(checks, "Internet Archive keys") &&
		checkNamed(checks, "work directory")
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
	store *sqlstore.Store,
	resolver ports.Resolver,
	logger *slog.Logger,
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
		resolver, err = w.newYtDlp(ctx, cfg, paths)
		if err != nil {
			return nil, nil, err
		}
	}
	users := make([]corebot.User, len(cfg.Telegram.Users))
	for i, user := range cfg.Telegram.Users {
		users[i] = corebot.User{ID: user.ID, Role: user.Role, Language: user.Language}
	}
	var previewFetch func(context.Context, int64, string, domain.FetchOptions) (domain.FetchOptions, error)
	if shared, ok := resolver.(*sharedArchiver); ok {
		previewFetch = shared.previewFetch
	}
	service, err := corebot.New(corebot.Options{
		Store:        store,
		Resolver:     resolver,
		Client:       transport.Client(),
		Users:        users,
		PreviewFetch: previewFetch,
		Channels: &app.ChannelManager{
			Channels: store,
			Resolver: resolver,
			Fetch: domain.FetchOptions{
				CookiesFile:   cfg.Cookies,
				Proxy:         cfg.Proxy,
				Streams:       domain.StreamMode(cfg.Streams),
				SleepRequests: cfg.RateLimit.SleepRequests.Std(),
			},
			Now: w.sys.Now,
		},
		DefaultOptions: domain.JobOptions{
			Collection: cfg.Collection,
			Fetch: domain.FetchOptions{
				CookiesFile:   cfg.Cookies,
				Proxy:         cfg.Proxy,
				Streams:       domain.StreamMode(cfg.Streams),
				SleepRequests: cfg.RateLimit.SleepRequests.Std(),
			},
			IncludeMembersOnly: cfg.IncludeMembersOnly,
		},
		MaxPendingPreviews:    cfg.Telegram.MaxPendingPreviews,
		MaxQueuedJobs:         cfg.Telegram.MaxQueuedJobs,
		MaxEntriesPerLink:     cfg.Telegram.MaxEntriesPerLink,
		MaxConcurrentResolves: cfg.Telegram.MaxConcurrentResolves,
		ResolveTimeout:        cfg.Telegram.ResolveTimeout.Std(),
		PreviewTTL:            cfg.Telegram.PreviewTTL.Std(),
		URLPolicy:             urlcheck.New(urlcheck.WithAllowGeneric(cfg.Telegram.AllowGenericURLs)),
		Check: func(ctx context.Context) (string, error) {
			return w.telegramCheck(ctx, paths)
		},
	})
	if err != nil {
		return nil, nil, err
	}
	return service, transport, nil
}

func (w *wiring) telegramCheck(ctx context.Context, paths config.Paths) (string, error) {
	items, err := w.Check(ctx, paths)
	if err != nil {
		return "", err
	}
	lines := make([]string, 0, len(items))
	for _, item := range items {
		status := "!"
		if item.OK {
			status = "✓"
		}
		lines = append(lines, fmt.Sprintf("%s %s: %s", status, item.Name, item.Detail))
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

func dispatcherOwner(index int) (string, error) {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("generate dispatcher owner: %w", err)
	}
	return fmt.Sprintf("pid-%d-worker-%d-%s", os.Getpid(), index, hex.EncodeToString(random[:])), nil
}
