package ytdlp

import (
	"bytes"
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
// the private session files once yt-dlp has exited. It first keeps the pause since
// the last run for the same site.
func (r *Runner) runSession(ctx context.Context, c runCall, url string, opts domain.FetchOptions) ([]byte, error) {
	end, err := r.opts.Pace.begin(ctx, url, r.gap(opts.SleepRequests))
	if err != nil {
		return nil, fmt.Errorf("yt-dlp: %w", err)
	}
	defer end()
	way, err := r.enter(ctx, url, opts)
	if err != nil {
		return nil, fmt.Errorf("yt-dlp: %w", err)
	}
	defer way.release()
	args, cleanup, err := r.finishArgs(ctx, way.args(c.args), url, way.opts)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	c.args = args
	c.redactor = newRedactor(way.opts).withCookies(args)
	out, err := r.run(ctx, c)
	if c.refused != nil && c.refused() {
		_ = way.end(domain.ErrBotCheck)
		return out, err
	}
	return out, way.end(err)
}

// finishArgs appends the per-call session options, the configured extra
// arguments, "--" and the URL. The proxy URL may hold a password, and a
// process's arguments are visible to every local user (ps, /proc), so the
// proxy goes into a private yt-dlp config file named by --config-locations;
// yt-dlp loads such files even with --ignore-config. yt-dlp rewrites the file
// given with --cookies when it exits, so it gets a private copy: the user's
// file may be read-only, and a newer export must not be overwritten by a long
// download. A stored login session takes the place of that file; its private
// file is given back instead. The caller must call cleanup once yt-dlp has
// exited.
func (r *Runner) finishArgs(ctx context.Context, args []string, url string, opts domain.FetchOptions) (_ []string, cleanup func(), _ error) {
	r.removeLeftovers()
	var private []string
	giveBack := func() {}
	cleanup = func() {
		giveBack()
		for _, path := range private {
			_ = os.Remove(path)
		}
	}
	switch {
	case !opts.Session.IsZero():
		path, done, err := r.openSession(ctx, opts.Session)
		if err != nil {
			return nil, nil, err
		}
		giveBack = done
		args = append(args, "--cookies", path)
	case opts.CookiesFile != "":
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

// copyCookies copies the user's cookies file into a private file. A file that
// cannot be used fails with domain.ErrCookiesFile: yt-dlp itself would silently
// go on without the session.
func (r *Runner) copyCookies(path string) (string, error) {
	src, err := openCookies(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = src.Close() }()
	return r.writePrivate(cookiesPattern, io.LimitReader(src, maxCookiesFile))
}

// CheckCookies reports with domain.ErrCookiesFile why the cookies file at path
// cannot be used, or nil. It does not look at the content.
func CheckCookies(path string) error {
	file, err := openCookies(path)
	if err != nil {
		return err
	}
	_ = file.Close()
	return nil
}

func openCookies(path string) (*os.File, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrCookiesFile, err)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", domain.ErrCookiesFile, path)
	}
	if st.Size() > maxCookiesFile {
		return nil, fmt.Errorf("%w: %s is larger than %d bytes", domain.ErrCookiesFile, path, maxCookiesFile)
	}
	file, err := os.Open(path) //nolint:gosec // G304: the cookies file the user configured
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrCookiesFile, err)
	}
	return file, nil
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

// writePrivate writes content to a new private file in TempDir.
func (r *Runner) writePrivate(pattern string, content io.Reader) (string, error) {
	return privateFile(r.opts.TempDir, pattern, content)
}

// writeInfo writes the metadata of a video to a private file for --load-info-json.
// It can hold cookies of the site and addresses with signatures. In the directory of
// the video it goes with it when this process is killed, and its name is hidden, so
// that it is no file of the item. Without such a directory it lies in TempDir.
func (r *Runner) writeInfo(videoDir string, raw []byte) (string, error) {
	if videoDir == "" {
		return r.writePrivate(infoPattern, bytes.NewReader(raw))
	}
	return privateFile(videoDir, "."+infoPattern, bytes.NewReader(raw))
}

// privateFile writes content to a new file in dir that only the current user can
// read (os.CreateTemp creates it with mode 0600) and returns its absolute path.
// It creates dir when a command runs before anything else has made it. An empty
// dir is the system's directory for temporary files.
func privateFile(dir, pattern string, content io.Reader) (string, error) {
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", fmt.Errorf("create directory for private files for yt-dlp: %w", err)
		}
	}
	f, err := os.CreateTemp(dir, pattern)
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
