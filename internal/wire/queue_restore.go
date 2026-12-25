package wire

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/queuebackup"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// queueDrive returns the directory with the copies of this computer's queue, and
// the path of that queue.
func (w *wiring) queueDrive(cfg config.Config, paths config.Paths, dir string) (*queuebackup.Drive, string, error) {
	path, err := jobDatabasePath(cfg.Server.Database, paths.Data)
	if err != nil {
		return nil, "", err
	}
	session, err := queuebackup.Session(path)
	if err != nil {
		return nil, "", err
	}
	// A session that is silent for longer than its jobs are its own is gone. A
	// cloud drive needs some time more to show that it is not.
	return &queuebackup.Drive{Dir: dir, Session: session, Quiet: cfg.Server.Lease.Std() * 5 / 2}, path, nil
}

// restoreQueue implements `yt2aorg jobs restore`.
func (w *wiring) restoreQueue(
	ctx context.Context, cfg config.Config, paths config.Paths, options cli.RestoreOptions,
) (cli.Restored, error) {
	drive, path, err := w.queueDrive(cfg, paths, options.Dir)
	if err != nil {
		return cli.Restored{}, err
	}
	mine, err := drive.Free(ctx, options.OnWait)
	if err != nil {
		return cli.Restored{}, err
	}
	if _, err := os.Stat(path); mine && err == nil {
		return cli.Restored{How: cli.RestoredOwn}, nil
	}
	newest, err := drive.Newest(ctx)
	if errors.Is(err, domain.ErrNoQueueCopy) && !errors.Is(err, domain.ErrQueueCopyDamaged) {
		return cli.Restored{How: cli.RestoredNothing}, drive.Take(ctx)
	}
	if err != nil {
		return cli.Restored{}, err
	}
	restored, err := w.useCopy(ctx, cfg, paths, newest)
	if err != nil {
		return cli.Restored{}, err
	}
	return restored, drive.Take(ctx)
}

// useCopy makes the queue of this computer go on with a copy. A queue that has work
// of its own only takes over what nobody else can find out again. The login sessions,
// choices and confirmations of this computer stay, and none ever comes from a copy.
func (w *wiring) useCopy(
	ctx context.Context, cfg config.Config, paths config.Paths, newest queuebackup.Copy,
) (restored cli.Restored, err error) {
	dir, err := os.MkdirTemp("", "yt2aorg-restore-")
	if err != nil {
		return cli.Restored{}, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	inspected := filepath.Join(dir, "jobs.sqlite")
	if err := newest.WriteTo(inspected); err != nil {
		return cli.Restored{}, err
	}
	other, err := sqlstore.Open(ctx, inspected) // this also brings an older copy to the format of now
	if errors.Is(err, domain.ErrQueueTooNew) {
		return cli.Restored{}, fmt.Errorf("%w: %w", domain.ErrQueueCopyTooNew, err)
	}
	if err != nil {
		return cli.Restored{}, fmt.Errorf("%w: %w", domain.ErrQueueCopyDamaged, err)
	}
	defer func() { err = errors.Join(err, other.Close()) }()
	adopted, uploads, err := w.adopt(ctx, cfg, paths, inspected, other)
	if err != nil {
		return cli.Restored{}, err
	}
	if !adopted {
		return cli.Restored{How: cli.RestoredUploads, SavedAt: newest.SavedAt, Uploads: uploads}, nil
	}
	stats, err := other.Stats(ctx)
	return cli.Restored{How: cli.RestoredAll, SavedAt: newest.SavedAt, Stats: stats}, err
}

// adopt makes the queue of this computer go on with other, which is open and lies at
// path. A queue without work takes everything and returns true. Any other takes only the
// uploads that were cut off, and returns their number, and what must not be sent again.
func (w *wiring) adopt(
	ctx context.Context, cfg config.Config, paths config.Paths, path string, other *sqlstore.Store,
) (whole bool, uploads int, err error) {
	own, err := w.openJobs(ctx, cfg, paths)
	if err != nil {
		return false, 0, err
	}
	defer func() { err = errors.Join(err, own.Close()) }()
	if whole, err = own.Adopt(ctx, path); err != nil || whole {
		return whole, 0, err
	}
	uploads, err = app.TakeOver(ctx, own, other)
	return false, uploads, err
}
