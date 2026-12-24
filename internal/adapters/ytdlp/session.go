package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// maxCookiesFile bounds the cookies file that is copied for every call.
	maxCookiesFile = 16 << 20
	// These patterns name the private files of a call; infoPattern is for the
	// metadata of a video.
	cookiesPattern = "yt2aorg-cookies-*.txt"
	configPattern  = "yt2aorg-ytdlp-*.conf"
	infoPattern    = "yt2aorg-info-*.json"
	// leftoverAge is the age from which a private file is a leftover. yt-dlp
	// reads these files when it starts and never again, so even a call that is
	// still running no longer needs a file this old.
	leftoverAge = time.Hour
)

// runSession runs one yt-dlp call for url: it appends the session options of
// opts, the configured extra arguments, "--" and url to c.args, and removes
// the private session files once yt-dlp has exited.
func (r *Runner) runSession(ctx context.Context, c runCall, url string, opts domain.FetchOptions) ([]byte, error) {
	args, cleanup, err := r.finishArgs(c.args, url, opts)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	c.args = args
	c.redactor = newRedactor(opts)
	return r.run(ctx, c)
}

// finishArgs appends the per-call session options, the configured extra
// arguments, "--" and the URL. The proxy URL may hold a password, and a
// process's arguments are visible to every local user (ps, /proc), so the
// proxy goes into a private yt-dlp config file named by --config-locations;
// yt-dlp loads such files even with --ignore-config. yt-dlp rewrites the file
// given with --cookies when it exits, so it gets a private copy: the user's
// file may be read-only, and a newer export must not be overwritten by a long
// download. The caller must call cleanup once yt-dlp has exited.
func (r *Runner) finishArgs(args []string, url string, opts domain.FetchOptions) (_ []string, cleanup func(), _ error) {
	r.removeLeftovers()
	var private []string
	cleanup = func() {
		for _, path := range private {
			_ = os.Remove(path)
		}
	}
	if opts.CookiesFile != "" {
		path, err := r.copyCookies(opts.CookiesFile)
		if err != nil {
			return nil, nil, err
		}
		private = append(private, path)
		args = append(args, "--cookies", path)
	}
	if opts.Proxy != "" {
		path, err := r.writePrivate(configPattern, strings.NewReader("--proxy "+configQuote(opts.Proxy)+"\n"))
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		private = append(private, path)
		args = append(args, "--config-locations", path)
	}
	args = append(args, r.opts.ExtraArgs...)
	if opts.SleepRequests > 0 {
		args = append(args, "--sleep-requests", strconv.FormatFloat(opts.SleepRequests.Seconds(), 'f', -1, 64))
	}
	return append(args, "--", url), cleanup, nil
}

// copyCookies copies the user's cookies file into a private file. A missing
// file is an error: yt-dlp itself would silently go on without the session.
func (r *Runner) copyCookies(path string) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("cookies file: %w", err)
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("cookies file %s is not a regular file", path)
	}
	if st.Size() > maxCookiesFile {
		return "", fmt.Errorf("cookies file %s is larger than %d bytes", path, maxCookiesFile)
	}
	src, err := os.Open(path) //nolint:gosec // G304: the cookies file the user configured
	if err != nil {
		return "", fmt.Errorf("cookies file: %w", err)
	}
	defer func() { _ = src.Close() }()
	return r.writePrivate(cookiesPattern, io.LimitReader(src, maxCookiesFile))
}

// removeLeftovers deletes private files that a killed process or a power loss
// left in TempDir: they hold a login session or a proxy password. The system's
// own temporary directory is left alone, because other users share it.
func (r *Runner) removeLeftovers() {
	if r.opts.TempDir == "" {
		return
	}
	entries, err := os.ReadDir(r.opts.TempDir)
	if err != nil {
		return // no directory yet, so no leftovers
	}
	for _, e := range entries {
		if !isPrivateFile(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		if st, err := e.Info(); err == nil && time.Since(st.ModTime()) > leftoverAge {
			_ = os.Remove(filepath.Join(r.opts.TempDir, e.Name())) // the next call tries again
		}
	}
}

func isPrivateFile(name string) bool {
	for _, pattern := range []string{cookiesPattern, configPattern, infoPattern} {
		if ok, err := filepath.Match(pattern, name); ok && err == nil {
			return true
		}
	}
	return false
}

// writePrivate writes content to a new file that only the current user can
// read (os.CreateTemp creates it with mode 0600) and returns its absolute path.
// It creates TempDir when a command runs before anything else has made it.
func (r *Runner) writePrivate(pattern string, content io.Reader) (string, error) {
	if r.opts.TempDir != "" {
		if err := os.MkdirAll(r.opts.TempDir, 0o700); err != nil {
			return "", fmt.Errorf("create directory for private files for yt-dlp: %w", err)
		}
	}
	f, err := os.CreateTemp(r.opts.TempDir, pattern)
	if err != nil {
		return "", fmt.Errorf("create private file for yt-dlp: %w", err)
	}
	_, copyErr := io.Copy(f, content)
	if err := errors.Join(copyErr, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("write private file for yt-dlp: %w", err)
	}
	// yt-dlp may run in another working directory (Download sets cmd.Dir).
	path, err := filepath.Abs(f.Name())
	if err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("resolve private file for yt-dlp: %w", err)
	}
	return path, nil
}

// configQuote quotes s as one argument of a yt-dlp config file. yt-dlp splits
// config files with Python's shlex in POSIX mode, where nothing inside single
// quotes is special (not "#", spaces or backslashes); a single quote is
// written as '"'"'.
func configQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
