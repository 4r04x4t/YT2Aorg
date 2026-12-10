package wire

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/rss"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	telegramadapter "github.com/4r04x4t/YT2Aorg/internal/adapters/telegram"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func (w *wiring) newJobService(ctx context.Context, cfg config.Config, paths config.Paths) (cli.JobService, error) {
	return w.openJobs(ctx, cfg, paths)
}

func (w *wiring) jobRunner(cfg config.Config, paths config.Paths) app.JobRunnerFactory {
	shared := &sharedArchiver{w: w, cfg: cfg, paths: paths}
	return shared.runner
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
	return store, nil
}

func (w *wiring) serve(ctx context.Context, cfg config.Config, paths config.Paths) (err error) {
	if err := cfg.Validate(); err != nil {
		return err
	}
	store, err := w.openJobs(ctx, cfg, paths)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()

	shared := &sharedArchiver{w: w, cfg: cfg, paths: paths}
	telegramBot, telegramTransport, err := w.telegram(ctx, cfg, paths, store, shared)
	if err != nil {
		return err
	}
	workers := max(cfg.Threads.Downloads, 1)
	components := workers + 1
	if telegramTransport != nil {
		components++
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cooldown := &app.SiteCooldown{}
	results := make(chan error, components)
	owners := make([]string, workers)
	for index := range workers {
		owner, err := dispatcherOwner(index)
		if err != nil {
			return err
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
		}
		observer := &app.Observer{
			Channels: store,
			Jobs:     store,
			Feed:     rss.New("https://www.youtube.com"),
			Resolver: shared,
			Archive:  shared,
			Fetch: domain.FetchOptions{
				CookiesFile:   cfg.Cookies,
				Proxy:         cfg.Proxy,
				Streams:       domain.StreamMode(cfg.Streams),
				SleepRequests: cfg.RateLimit.SleepRequests.Std(),
			},
			ResumeFiles: cfg.ResumeFiles,
			Now:         w.sys.Now,
			OnErr: func(err error) {
				_, _ = fmt.Fprintln(os.Stderr, "yt2aorg observer:", err)
			},
		}
		go func() { results <- observer.Run(runCtx, 30*time.Second) }()
		go func() { results <- dispatcher.Run(runCtx) }()
	}
	if telegramTransport != nil {
		go func() {
			results <- telegramTransport.Run(runCtx, telegramBot, telegramadapter.RunOptions{
				PublicURL: cfg.Telegram.PublicURL,
				Listen:    cfg.Telegram.WebhookListen,
			})
		}()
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

func (w *wiring) telegram(
	_ context.Context,
	cfg config.Config,
	paths config.Paths,
	store *sqlstore.Store,
	resolver ports.Resolver,
) (*app.TelegramBot, *telegramadapter.Transport, error) {
	if len(cfg.Telegram.Users) == 0 {
		return nil, nil, nil
	}
	tokenPath, err := telegramTokenPath(cfg.Telegram.TokenFile, paths.Config)
	if err != nil {
		return nil, nil, err
	}
	token, err := telegramadapter.LoadToken(w.sys.Getenv, tokenPath)
	if err != nil {
		return nil, nil, fmt.Errorf(
			"load Telegram bot token (set YT2AORG_TELEGRAM_TOKEN or a private token file): %w", err)
	}
	transport, err := telegramadapter.New(token, w.sys.TelegramOptions...)
	if err != nil {
		return nil, nil, err
	}
	users := make([]app.TelegramUser, len(cfg.Telegram.Users))
	for i, user := range cfg.Telegram.Users {
		users[i] = app.TelegramUser{ID: user.ID, Role: user.Role, Language: user.Language}
	}
	service, err := app.NewTelegramBot(app.TelegramBotOptions{
		Store:    store,
		Resolver: resolver,
		Client:   transport.Client(),
		Users:    users,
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
			ResumeFiles:        cfg.ResumeFiles,
		},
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
		status := "ERROR"
		if item.OK {
			status = "OK"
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
