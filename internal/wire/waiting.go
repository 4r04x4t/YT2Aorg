package wire

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/budget"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// dataBudget returns the data cap of cfg, or nil when there is none.
func dataBudget(cfg config.Config, paths config.Paths) ports.DataBudget {
	if cfg.DataCap.Limit == 0 {
		return nil
	}
	return budget.New(filepath.Join(paths.Data, "usage.json"),
		int64(min(uint64(cfg.DataCap.Limit), 1<<62)), budget.Period(cfg.DataCap.Period)) // #nosec G115 -- capped
}

// reviewWaitingJobs looks at a queue that the server has just opened: jobs that
// a raised data cap has room for run now, and the log says which sites are still
// paused. Trouble with either is no reason not to start.
func (w *wiring) reviewWaitingJobs(
	ctx context.Context, cfg config.Config, paths config.Paths, store *sqlstore.Store, logger *slog.Logger,
) {
	woken, err := app.WakeDataCapJobs(ctx, store, dataBudget(cfg, paths), w.now().UTC())
	if err != nil {
		logger.Warn("jobs that wait for the data cap stay as they are", "error", err)
	}
	if woken > 0 {
		logger.Info("the data cap has room again; waiting jobs run now", "jobs", woken)
	}
	pauses, err := store.SitePauses(ctx)
	if err != nil {
		logger.Warn("cannot read which sites are paused", "error_type", fmt.Sprintf("%T", err))
	}
	for _, pause := range pauses {
		logger.Warn("queue still paused: the site asked for a bot check or for fewer requests", "site", pause.Site,
			"until", pause.Until.UTC().Format(time.RFC3339), "help", app.PauseHelp())
	}
}

func (w *wiring) now() time.Time {
	if w.sys.Now != nil {
		return w.sys.Now()
	}
	return time.Now()
}
