package wire

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"slices"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// dispatcherParts exist once per process and are shared by every worker.
type dispatcherParts struct {
	store    ports.JobStore
	runner   app.JobRunnerFactory
	notifier ports.Notifier
	cooldown *app.SiteCooldown
	pacer    *app.SitePacer
	running  *app.RunningJobs
	logger   *slog.Logger
}

// newDispatchers returns one dispatcher per video worker, then one per live
// worker. Streams have workers of their own because a stream can run for days:
// it must neither wait behind videos nor hold them up.
func newDispatchers(cfg config.Config, parts dispatcherParts) ([]*app.Dispatcher, error) {
	kinds := slices.Concat(
		slices.Repeat([]domain.JobKind{domain.JobVideo}, max(cfg.Threads.Downloads, 1)),
		slices.Repeat([]domain.JobKind{domain.JobLive}, max(cfg.Threads.Live, 1)),
	)
	dispatchers := make([]*app.Dispatcher, len(kinds))
	for index, kind := range kinds {
		owner, err := dispatcherOwner(index)
		if err != nil {
			return nil, err
		}
		dispatchers[index] = &app.Dispatcher{
			Store:          parts.store,
			Owner:          owner,
			Kinds:          []domain.JobKind{kind},
			RunnerFactory:  parts.runner,
			Notifier:       parts.notifier,
			Cooldown:       parts.cooldown,
			Pacer:          parts.pacer,
			Running:        parts.running,
			DataCap:        int64(min(uint64(cfg.DataCap.Limit), 1<<62)),
			LeaseTTL:       cfg.Server.Lease.Std(),
			HeartbeatEvery: cfg.Server.Heartbeat.Std(),
			PollInterval:   cfg.Server.Poll.Std(),
			BackoffBase:    cfg.Server.BackoffBase.Std(),
			BackoffMax:     cfg.Server.BackoffMax.Std(),
			MaxAttempts:    cfg.Server.MaxAttempts,
			Logger:         parts.logger,
			Pause:          app.RandomPause(cfg.RateLimit.SleepMin.Std(), cfg.RateLimit.SleepMax.Std()),
			RuntimeFetch: domain.FetchOptions{
				Proxy:       cfg.Proxy,
				CookiesFile: cfg.Cookies,
			},
		}
	}
	return dispatchers, nil
}

func dispatcherOwner(index int) (string, error) {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("generate dispatcher owner: %w", err)
	}
	return fmt.Sprintf("pid-%d-worker-%d-%s", os.Getpid(), index, hex.EncodeToString(random[:])), nil
}
