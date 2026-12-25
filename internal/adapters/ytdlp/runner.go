package ytdlp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/childenv"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

const (
	// defaultBinary is used when Options.Binary is empty.
	defaultBinary = "yt-dlp"
	// stderrLimit is how much of the end of stderr is kept for error messages.
	stderrLimit = 256 << 10
	// waitDelay bounds how long Wait waits for output pipes after a kill.
	waitDelay = 5 * time.Second
)

// Options configure a Runner.
type Options struct {
	// Binary is the yt-dlp executable: a path, or a name looked up in PATH.
	// Empty means "yt-dlp".
	Binary string
	// FFmpegBinary is used for segmented live recording. Empty means
	// "ffmpeg" on PATH.
	FFmpegBinary string
	// ExtraArgs are added to every call after YT2Aorg's own options and
	// before the "--" that precedes the URL.
	ExtraArgs []string
	// Env holds extra "KEY=value" entries added to the inherited environment,
	// e.g. a PATH that contains Deno and ffmpeg.
	Env []string
	// FFmpegEnv holds extra environment entries only for the live ffmpeg
	// process. It is primarily useful to isolate process tests.
	FFmpegEnv []string
	// SleepRequests is the shortest pause between two runs for one site when the
	// call sets none in FetchOptions. ExtraArgs hold the same pause for the
	// requests within a run.
	SleepRequests time.Duration
	// Pace keeps the runs for one site apart. Runners with the same one take turns; nil
	// gives this runner one of its own.
	Pace *Pace
	// TempDir is where the private yt-dlp config file that carries the proxy
	// and the private copy of the cookies file are written for the length of
	// one call. It is created when missing, and such files that a killed
	// process left there are removed. Empty means os.TempDir().
	TempDir string
	// Sessions opens the login session named by domain.FetchOptions.Session.
	Sessions ports.SessionFiles
	// Routes, when set, gives every run its way to the site. A proxy named in
	// domain.FetchOptions.Proxy takes its place for that call. nil uses that proxy, or
	// none.
	Routes *route.Gate
	// RefuseProxies, when set, is why no proxy may be used on this computer.
	RefuseProxies error
	// OnProgress, when set, receives download progress. It is called from
	// the goroutine that reads yt-dlp's output and must not block for long.
	OnProgress func(Progress)
	// OnWarning, when set, receives a message for everything that is left out
	// although the call succeeds: a subtitle or thumbnail that could not be
	// fetched, or a listing entry without a link. Secrets are already removed.
	// It must be safe for concurrent use and must not block for long.
	OnWarning func(string)
}

// Runner runs yt-dlp. It implements ports.Resolver and ports.Downloader and
// is safe for concurrent use.
type Runner struct {
	opts Options
	// grace is how long an interrupted yt-dlp may take to write what it has.
	grace time.Duration
}

var (
	_ ports.Resolver         = (*Runner)(nil)
	_ ports.ProbedDownloader = (*Runner)(nil)
	_ ports.Downloader       = (*Runner)(nil)
)

// New returns a Runner for opts.
func New(opts Options) *Runner {
	if opts.Binary == "" {
		opts.Binary = defaultBinary
	}
	if opts.FFmpegBinary == "" {
		opts.FFmpegBinary = "ffmpeg"
	}
	if opts.Pace == nil {
		opts.Pace = &Pace{}
	}
	opts.ExtraArgs = append([]string(nil), opts.ExtraArgs...)
	opts.Env = append([]string(nil), opts.Env...)
	opts.FFmpegEnv = append([]string(nil), opts.FFmpegEnv...)
	return &Runner{opts: opts, grace: interruptGrace}
}

// runCall is one yt-dlp invocation.
type runCall struct {
	// dir is the working directory, or "" for the current one.
	dir  string
	args []string
	// onLine, when set, receives stdout line by line and run returns no stdout.
	onLine func(string)
	// onErrLine, when set, also receives stderr line by line.
	onErrLine func(string)
	// onStart, when set, receives the started process.
	onStart func(*os.Process)
	// refused, when set, reports a bot check that yt-dlp did not end with.
	refused  func() bool
	redactor redactor
}

// run executes yt-dlp with c.args. It returns stdout, or an *Error built from
// stderr when yt-dlp fails, or the context's error when ctx ends first.
func (r *Runner) run(ctx context.Context, c runCall) ([]byte, error) {
	cmd := exec.CommandContext(ctx, r.opts.Binary, c.args...) //nolint:gosec // G204: operator-configured binary, arguments never pass through a shell
	cmd.Dir = c.dir
	cmd.Env = childenv.Environment(r.opts.Env)
	cmd.WaitDelay = waitDelay
	setProcessGroup(cmd)

	var stdout bytes.Buffer
	var lines *lineWriter
	if c.onLine != nil {
		lines = &lineWriter{fn: c.onLine}
		cmd.Stdout = lines
	} else {
		cmd.Stdout = &stdout
	}
	stderr := &tailBuffer{limit: stderrLimit}
	cmd.Stderr = stderr
	if c.onErrLine != nil {
		cmd.Stderr = io.MultiWriter(stderr, &lineWriter{fn: c.onErrLine})
	}

	if err := cmd.Start(); err != nil {
		if _, missing := exec.LookPath(cmd.Path); missing != nil {
			err = fmt.Errorf("%w: %w", domain.ErrToolMissing, err)
		}
		return nil, fmt.Errorf("start yt-dlp: %w", err)
	}
	if c.onStart != nil {
		c.onStart(cmd.Process)
	}
	err := cmd.Wait()
	if lines != nil {
		lines.flush()
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, fmt.Errorf("yt-dlp: %w", ctxErr)
	}
	if err != nil {
		return nil, r.failure(err, stderr.String(), c.redactor)
	}
	if lines != nil {
		return nil, nil
	}
	return stdout.Bytes(), nil
}

// failure turns a failed Wait into an *Error.
func (r *Runner) failure(err error, stderr string, red redactor) error {
	code := -1
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	}
	msg := message(stderr, red)
	if msg == "" {
		msg = err.Error()
	}
	return &Error{Kind: Classify(stderr), Message: msg, ExitCode: code, pieces: piecesLost(stderr)}
}

// lineWriter splits written bytes into lines (without "\n" or "\r\n").
type lineWriter struct {
	fn  func(string)
	buf []byte
}

// Write implements io.Writer.
func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		w.fn(strings.TrimSuffix(string(w.buf[:i]), "\r"))
		w.buf = w.buf[i+1:]
	}
}

// flush emits a final line that has no trailing newline.
func (w *lineWriter) flush() {
	if len(w.buf) > 0 {
		w.fn(strings.TrimSuffix(string(w.buf), "\r"))
		w.buf = nil
	}
}

// tailBuffer keeps the last limit bytes written to it.
type tailBuffer struct {
	limit int
	buf   []byte
}

var _ io.Writer = (*tailBuffer)(nil)

// Write implements io.Writer.
func (b *tailBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if over := len(b.buf) - b.limit; over > 0 {
		b.buf = append(b.buf[:0], b.buf[over:]...)
	}
	return len(p), nil
}

// String returns the kept bytes.
func (b *tailBuffer) String() string { return string(b.buf) }
