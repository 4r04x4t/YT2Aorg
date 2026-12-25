package wire

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/workdir"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// removeLeftovers deletes the videos that runs which were killed left in the work
// directory and on the RAM disk. A command that archives calls it once, before
// anything is downloaded. report gets every directory it found.
func (w *wiring) removeLeftovers(cfg config.Config, paths config.Paths, report func(workdir.Leftover)) error {
	work, err := w.workDir(cfg, paths)
	if err != nil {
		return err
	}
	bases := []string{work}
	if ram := w.ramDir(cfg); ram != "" && ram != work {
		bases = append(bases, ram)
	}
	var failed error
	for _, base := range bases {
		found, err := workdir.Dirs{}.RemoveLeftovers(base)
		failed = errors.Join(failed, err)
		for _, leftover := range found {
			report(leftover)
		}
	}
	return failed
}

// logLeftovers cleans up for the server. What cannot be deleted is no reason not
// to start.
func (w *wiring) logLeftovers(cfg config.Config, paths config.Paths, logger *slog.Logger) {
	err := w.removeLeftovers(cfg, paths, func(found workdir.Leftover) {
		if found.Err != nil {
			logger.Warn("files of an earlier run stay in the work directory", "path", found.Path, "error", found.Err)
			return
		}
		logger.Info("removed the files of an interrupted run", "path", found.Path, "bytes", found.Size)
	})
	if err != nil {
		logger.Warn("the work directory was not cleaned up", "error", err)
	}
}

// showLeftovers cleans up for one command and shows it to the user.
func (w *wiring) showLeftovers(cfg config.Config, paths config.Paths, onEvent func(app.Event)) {
	if onEvent == nil {
		onEvent = func(app.Event) {}
	}
	err := w.removeLeftovers(cfg, paths, func(found workdir.Leftover) {
		event := app.Event{Kind: app.EventRemoved, Detail: found.Path}
		switch {
		case errors.Is(found.Err, workdir.ErrNoOwner):
			event.Kind = app.EventLeftover
		case found.Err != nil:
			event = app.Event{Kind: app.EventWarning, Detail: fmt.Sprintf("%s: %v", found.Path, found.Err)}
		case found.Size > 0:
			event.Detail += fmt.Sprintf(" (%s)", config.ByteSize(found.Size)) // #nosec G115 -- positive
		}
		onEvent(event)
	})
	if err != nil {
		onEvent(app.Event{Kind: app.EventWarning, Detail: err.Error()})
	}
}

// keptDownloads are the downloads that wait in the work directory for another attempt of
// their jobs in store, or for a person.
func (w *wiring) keptDownloads(
	cfg config.Config, paths config.Paths, store ports.JobStore, logger *slog.Logger,
) (app.KeptDownloads, error) {
	workDir, err := w.workDir(cfg, paths)
	if err != nil {
		return app.KeptDownloads{}, err
	}
	list, err := jobDatabasePath(cfg.Server.Database, paths.Data)
	if err != nil {
		return app.KeptDownloads{}, err
	}
	return app.KeptDownloads{
		WorkDir: workDir, List: list, Jobs: store, Now: w.now,
		OnErr: func(err error) { logger.Warn("downloads of ended jobs were not removed", "error", err) },
		OnRemoved: func(kept app.KeptDownload) {
			logger.Info("removed the download of an ended job", "job_id", kept.Job, "path", kept.Path, "bytes", kept.Size)
		},
		OnForeign: func(kept app.KeptDownload) {
			logger.Warn("a downloaded video belongs to a job that is not in this job list, so it stays; "+
				"delete it by hand when no other yt2aorg uses this work directory", "path", kept.Path, "bytes", kept.Size)
		},
	}, nil
}
