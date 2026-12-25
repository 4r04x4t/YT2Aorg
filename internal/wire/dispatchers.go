package wire

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/stops"
)

// dispatcherParts exist once per process and are shared by every worker.
type dispatcherParts struct {
	store    ports.JobStore
	runner   app.JobRunnerFactory
	notifier ports.Notifier
	cooldown *app.SiteCooldown
	pauses   *app.PauseNotices
	archived app.ArchivedVideos
	pacer    *app.SitePacer
	routes   app.SiteRoutes
	running  *app.RunningJobs
	access   *access.Guard
	logger   *slog.Logger
	// downloaded returns the jobs whose video is on the disk already.
	downloaded func() []string
	// onPause, when set, is told how long the pause before the next video takes.
	onPause func(time.Duration)
}

// stopExplainer puts reasons into words for the log, which is in English.
func stopExplainer() (func(domain.Job, time.Time) app.StopText, error) {
	bundle, err := i18n.Load()
	if err != nil {
		return nil, err
	}
	return stops.Texts{Bundle: bundle, Lang: i18n.Fallback}.Job, nil
}

// newDispatchers returns one dispatcher per video worker, then one per live
// worker. Streams have workers of their own because a stream can run for days:
// it must neither wait behind videos nor hold them up.
func newDispatchers(cfg config.Config, parts dispatcherParts) ([]*app.Dispatcher, error) {
	kinds := slices.Concat(
		slices.Repeat([]domain.JobKind{domain.JobVideo}, max(cfg.Threads.Downloads, 1)),
		slices.Repeat([]domain.JobKind{domain.JobLive}, max(cfg.Threads.Live, 1)),
	)
	if parts.pacer != nil {
		parts.pacer.Pauses = sitePauses(cfg.RateLimit, parts.onPause)
	}
	explain, err := stopExplainer()
	if err != nil {
		return nil, err
	}
	hold, sweep := &app.QueueHold{}, &app.PauseSweep{Archived: parts.archived}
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
			TakesRecorded:  kind == domain.JobVideo,
			LeavesRecorded: kind == domain.JobLive,
			RunnerFactory:  parts.runner,
			Notifier:       parts.notifier,
			Cooldown:       parts.cooldown,
			Pauses:         parts.pauses,
			Pacer:          parts.pacer,
			Routes:         parts.routes,
			Running:        parts.running,
			Access:         parts.access,
			Hold:           hold,
			Downloaded:     parts.downloaded,
			Sweep:          sweep,
			DataCap:        int64(min(uint64(cfg.DataCap.Limit), 1<<62)),
			LeaseTTL:       cfg.Server.Lease.Std(),
			HeartbeatEvery: cfg.Server.Heartbeat.Std(),
			PollInterval:   cfg.Server.Poll.Std(),
			BackoffBase:    cfg.Server.BackoffBase.Std(),
			BackoffMax:     cfg.Server.BackoffMax.Std(),
			MaxAttempts:    cfg.Server.MaxAttempts,
			Logger:         parts.logger,
			Explain:        explain,
			Pause:          app.TellingPause(cfg.RateLimit.SleepMin.Std(), cfg.RateLimit.SleepMax.Std(), parts.onPause),
			RuntimeFetch:   siteFetch(cfg),
		}
	}
	return dispatchers, nil
}

// sitePauses returns the pauses between jobs of the sites that have their own.
func sitePauses(limits config.RateLimit, onPause func(time.Duration)) map[string]func(context.Context) error {
	pauses := make(map[string]func(context.Context) error, len(limits.Sites))
	for site, pause := range limits.Sites {
		pauses[app.SiteKey(site)] = app.TellingPause(pause.SleepMin.Std(), pause.SleepMax.Std(), onPause)
	}
	return pauses
}

func dispatcherOwner(index int) (string, error) {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("generate dispatcher owner: %w", err)
	}
	return fmt.Sprintf("pid-%d-worker-%d-%s", os.Getpid(), index, hex.EncodeToString(random[:])), nil
}
