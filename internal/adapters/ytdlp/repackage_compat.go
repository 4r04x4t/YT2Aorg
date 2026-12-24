package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// This file exists only in the version for the owner's test server. The merged
// program has these helpers in its live recorder.

func (r *Runner) runFFmpeg(ctx context.Context, args []string, _ any, messages int) error {
	cmd := exec.CommandContext(ctx, r.opts.FFmpegBinary, args...) //nolint:gosec // G204: operator-configured binary, arguments never pass through a shell
	cmd.Env = r.opts.Env
	cmd.WaitDelay = waitDelay
	stderr := &tailBuffer{limit: messages}
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func moveFile(from, to string) error { return os.Rename(from, to) }

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", filepath.Base(path), err)
	}
	return nil
}

// RepackageCopy writes a repackaged copy and leaves the original alone. It
// refuses a file that is not in fragments.
func (r *Runner) RepackageCopy(ctx context.Context, from, to string) (int64, error) {
	shape, err := readMP4(from)
	if err != nil {
		return 0, err
	}
	if !shape.fragments || shape.length {
		return 0, fmt.Errorf("%s needs no repackaging: %+v", filepath.Base(from), shape)
	}
	fmt.Printf("media bytes in the original: %d\n", shape.media)
	size, err := r.writeRepackaged(ctx, from, to, shape.media)
	if err != nil {
		return 0, errors.Join(err, removeIfExists(to))
	}
	return size, nil
}
