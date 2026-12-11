// Package sessionfile provides short-lived, private files for session cookies.
package sessionfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// WithCookieFile exposes validated cookies from a private temporary directory
// only for the duration of run.
func WithCookieFile(workDir string, cookies []byte, run func(string) error) (err error) {
	if workDir == "" || len(cookies) == 0 || run == nil {
		return errors.New("cookie file needs a work directory, data and callback")
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return privateFileError("create work directory for cookies", err)
	}
	dir, err := os.MkdirTemp(workDir, ".yt2aorg-cookies-")
	if err != nil {
		return privateFileError("create private cookie directory", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			err = errors.Join(err, privateFileError("remove private cookie directory", removeErr))
		}
	}()
	path := filepath.Join(dir, "cookies.txt")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- path is inside a fresh private directory
	if err != nil {
		return privateFileError("create private cookie file", err)
	}
	if _, err := file.Write(cookies); err != nil {
		_ = file.Close()
		return privateFileError("write private cookie file", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return privateFileError("sync private cookie file", err)
	}
	if err := file.Close(); err != nil {
		return privateFileError("close private cookie file", err)
	}

	return run(path)
}

func privateFileError(action string, err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	return fmt.Errorf("%s: %w", action, err)
}
