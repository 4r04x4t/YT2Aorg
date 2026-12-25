package budget

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/filelock"
)

func lockUsage(ctx context.Context, path string) (func() error, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- configured data-cap path
	if err != nil {
		return nil, fmt.Errorf("open data cap lock: %w", err)
	}
	closeWithError := func(err error) (func() error, error) {
		return nil, errors.Join(err, file.Close())
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return closeWithError(err)
		}
		locked, err := filelock.TryLock(file)
		if err != nil {
			return closeWithError(fmt.Errorf("lock data cap usage: %w", err))
		}
		if locked {
			return func() error {
				return errors.Join(filelock.Unlock(file), file.Close())
			}, nil
		}
		select {
		case <-ctx.Done():
			return closeWithError(ctx.Err())
		case <-ticker.C:
		}
	}
}
