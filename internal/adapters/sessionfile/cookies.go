// Package sessionfile provides short-lived, private files for session cookies.
package sessionfile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// WithCookieFile exposes validated cookies from a private temporary directory
// only for the duration of run.
func WithCookieFile(workDir string, cookies []byte, run func(string) error) (err error) {
	return withCookieFile(workDir, cookies, run, osCookieFiles{})
}

func withCookieFile(workDir string, cookies []byte, run func(string) error, files cookieFiles) (err error) {
	if workDir == "" || len(cookies) == 0 || run == nil {
		return errors.New("cookie file needs a work directory, data and callback")
	}
	if err := files.mkdirAll(workDir, 0o700); err != nil {
		return privateFileError("create work directory for cookies", err)
	}
	dir, err := files.mkdirTemp(workDir, ".yt2aorg-cookies-")
	if err != nil {
		return privateFileError("create private cookie directory", err)
	}
	defer func() {
		if removeErr := files.removeAll(dir); removeErr != nil {
			err = errors.Join(err, privateFileError("remove private cookie directory", removeErr))
		}
	}()
	path := filepath.Join(dir, "cookies.txt")
	file, err := files.openFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return privateFileError("create private cookie file", err)
	}
	written, err := file.Write(cookies)
	if err != nil {
		_ = file.Close()
		return privateFileError("write private cookie file", err)
	}
	if written != len(cookies) {
		_ = file.Close()
		return privateFileError("write private cookie file", io.ErrShortWrite)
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

type cookieFile interface {
	Write([]byte) (int, error)
	Sync() error
	Close() error
}

type cookieFiles interface {
	mkdirAll(string, os.FileMode) error
	mkdirTemp(string, string) (string, error)
	openFile(string, int, os.FileMode) (cookieFile, error)
	removeAll(string) error
}

type osCookieFiles struct{}

func (osCookieFiles) mkdirAll(path string, perm os.FileMode) error {
	return os.MkdirAll(path, perm)
}

func (osCookieFiles) mkdirTemp(dir, pattern string) (string, error) {
	return os.MkdirTemp(dir, pattern)
}

func (osCookieFiles) openFile(path string, flag int, perm os.FileMode) (cookieFile, error) {
	file, err := os.OpenFile(path, flag, perm) // #nosec G304 -- path is under a fresh private directory
	if err != nil {
		return nil, err
	}
	return file, nil
}

func (osCookieFiles) removeAll(path string) error {
	return os.RemoveAll(path)
}

func privateFileError(action string, err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	return fmt.Errorf("%s: %w", action, err)
}
