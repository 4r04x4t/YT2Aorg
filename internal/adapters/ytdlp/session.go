package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sessionfile"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// runSession runs one yt-dlp call for url: it appends the session options of
// opts, the configured extra arguments, "--" and url to c.args, and removes
// any temporary config file once yt-dlp has exited.
func (r *Runner) runSession(ctx context.Context, c runCall, url string, opts domain.FetchOptions) ([]byte, error) {
	if len(opts.CookieData) > 0 {
		var output []byte
		err := sessionfile.WithCookieFile(r.opts.TempDir, opts.CookieData, func(path string) error {
			opts.CookiesFile = path
			var err error
			output, err = r.runSessionCall(ctx, c, url, opts)
			return err
		})
		return output, err
	}
	return r.runSessionCall(ctx, c, url, opts)
}

func (r *Runner) runSessionCall(ctx context.Context, c runCall, url string, opts domain.FetchOptions) (_ []byte, err error) {
	args, cleanup, err := r.finishArgs(c.args, url, opts)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, cleanup()) }()
	c.args = args
	c.redactor = newRedactor(opts)
	return r.run(ctx, c)
}

// finishArgs appends the per-call session options, the configured extra
// arguments, "--" and the URL. The proxy URL may hold a password, and a
// process's arguments are visible to every local user (ps, /proc), so the
// proxy goes into a private yt-dlp config file named by --config-locations;
// yt-dlp loads such files even with --ignore-config. The caller must call
// cleanup once yt-dlp has exited.
func (r *Runner) finishArgs(args []string, url string, opts domain.FetchOptions) (_ []string, cleanup func() error, _ error) {
	cleanup = func() error { return nil }
	if opts.CookiesFile != "" {
		args = append(args, "--cookies", opts.CookiesFile)
	}
	if opts.Proxy != "" {
		path, remove, err := r.writeConfig("--proxy " + configQuote(opts.Proxy) + "\n")
		if err != nil {
			return nil, nil, err
		}
		args = append(args, "--config-locations", path)
		cleanup = remove
	}
	args = append(args, r.opts.ExtraArgs...)
	if opts.SleepRequests > 0 {
		args = append(args, "--sleep-requests", strconv.FormatFloat(opts.SleepRequests.Seconds(), 'f', -1, 64))
	}
	return append(args, "--", url), cleanup, nil
}

// writeConfig writes content to a new yt-dlp config file that only the
// current user can read (os.CreateTemp creates it with mode 0600) and returns
// its absolute path and a function that deletes it.
func (r *Runner) writeConfig(content string) (string, func() error, error) {
	f, err := os.CreateTemp(r.opts.TempDir, "yt2aorg-ytdlp-*.conf")
	if err != nil {
		return "", nil, fmt.Errorf("create yt-dlp config file: %w", err)
	}
	remove := func() error {
		if err := os.Remove(f.Name()); err != nil {
			var pathErr *os.PathError
			if errors.As(err, &pathErr) {
				err = pathErr.Err
			}
			return fmt.Errorf("remove private yt-dlp config: %w", err)
		}
		return nil
	}
	_, werr := f.WriteString(content)
	if err := errors.Join(werr, f.Close()); err != nil {
		return "", nil, errors.Join(fmt.Errorf("write yt-dlp config file: %w", err), remove())
	}
	// yt-dlp may run in another working directory (Download sets cmd.Dir).
	path, err := filepath.Abs(f.Name())
	if err != nil {
		return "", nil, errors.Join(fmt.Errorf("resolve yt-dlp config file: %w", err), remove())
	}
	return path, remove, nil
}

// configQuote quotes s as one argument of a yt-dlp config file. yt-dlp splits
// config files with Python's shlex in POSIX mode, where nothing inside single
// quotes is special (not "#", spaces or backslashes); a single quote is
// written as '"'"'.
func configQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
