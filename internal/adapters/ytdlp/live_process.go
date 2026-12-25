package ytdlp

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/4r04x4t/YT2Aorg/internal/childenv"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

const (
	// liveLineLimit is how much of one output line is kept.
	liveLineLimit = 8 << 10
	// liveProgressLine is printed by yt-dlp while it writes fragments to disk.
	// Its only purpose is that yt-dlp notices when this program is gone.
	liveProgressLine = "progress"
)

// liveLines splits output into lines at "\n" and "\r". It never fails and
// drops the rest of an over-long line, so a child process cannot block on it.
type liveLines struct {
	fn  func(string)
	buf []byte
}

// Write implements io.Writer.
func (w *liveLines) Write(p []byte) (int, error) {
	rest := p
	for len(rest) > 0 {
		end := bytes.IndexAny(rest, "\r\n")
		part := rest
		if end >= 0 {
			part = rest[:end]
		}
		w.buf = append(w.buf, part[:min(len(part), liveLineLimit-len(w.buf))]...)
		if end < 0 {
			break
		}
		w.flush()
		rest = rest[end+1:]
	}
	return len(p), nil
}

// flush emits what is left after the last line end.
func (w *liveLines) flush() {
	if len(w.buf) > 0 {
		w.fn(string(w.buf))
		w.buf = w.buf[:0]
	}
}

// liveProcess is one yt-dlp process with its own private files.
type liveProcess struct {
	cmd     *exec.Cmd
	tree    *liveTree
	dir     string // working directory, empty at the start
	kill    context.CancelFunc
	watch   *liveWatch
	cleanup func()
	release sync.Once
	way     *way
}

// newProcess prepares a yt-dlp process below parent. yt-dlp keeps fragments in
// its working directory and would mix them with those of any other process
// there; it also rewrites the cookie file when it ends, so it gets a copy.
func (r *liveRecorder) newProcess(ctx context.Context, parent string, args []string, notes *liveNotes) (*liveProcess, error) {
	base, err := os.MkdirTemp(parent, "yt-dlp-*")
	if err != nil {
		return nil, fmt.Errorf("create yt-dlp directory: %w", err)
	}
	removeBase := func() { _ = os.RemoveAll(base) }
	fetch, err := privateLiveCookies(base, r.request.Fetch)
	if err != nil {
		removeBase()
		return nil, err
	}
	way, err := r.runner.enter(ctx, r.request.URL, fetch)
	if err != nil {
		removeBase()
		return nil, err
	}
	args, cleanConfig, err := r.runner.finishArgs(ctx, way.args(args), r.request.URL, way.opts)
	if err != nil {
		way.release()
		removeBase()
		return nil, err
	}
	p := &liveProcess{
		way:   way,
		dir:   filepath.Join(base, "data"),
		watch: &liveWatch{notes: notes, limit: liveSkipLimit, tail: tailBuffer{limit: 4 * liveLineLimit}},
	}
	p.cleanup = func() { way.release(); cleanConfig(); removeBase() }
	if err := os.Mkdir(p.dir, 0o700); err != nil {
		p.cleanup()
		return nil, fmt.Errorf("create yt-dlp directory: %w", err)
	}
	ctx, p.kill = context.WithCancel(ctx)
	p.cmd = exec.CommandContext(ctx, r.runner.opts.Binary, oneFragmentAtATime(args)...) //nolint:gosec // G204: operator-configured binary, arguments never pass through a shell
	p.tree = newLiveTree(p.cmd)
	p.cmd.Dir = p.dir
	p.cmd.Env = childenv.Environment(r.runner.opts.Env)
	p.cmd.WaitDelay = waitDelay
	p.watch.stop = p.kill
	// A recording starts at once, because what is not recorded now can be lost.
	// Only the runs after it keep their distance.
	r.runner.opts.Pace.note(links.Site(r.request.URL))
	p.cmd.Stderr = &liveLines{fn: p.watch.line}
	return p, nil
}

func (p *liveProcess) start() error {
	if err := p.cmd.Start(); err != nil {
		p.close()
		return fmt.Errorf("start live yt-dlp: %w", err)
	}
	p.tree.started()
	return nil
}

// wait returns the exit status and removes the private files.
func (p *liveProcess) wait() error {
	err := p.cmd.Wait()
	p.close()
	return err
}

func (p *liveProcess) close() {
	p.release.Do(func() {
		p.kill()
		p.tree.release()
		p.cleanup()
	})
}

// failure turns the end of the process into an error, or nil when it ended normally.
// When the route is to blame and not the site, the error says so.
func (p *liveProcess) failure(r *Runner, status, reason error) error {
	err := p.watch.failure(r, status, reason, p.way.opts)
	var source *liveSourceError
	if !errors.As(err, &source) {
		return p.way.end(err)
	}
	if source.err = p.way.end(source.err); errors.Is(source.err, domain.ErrRouteDown) {
		source.hint = source.err
	}
	return source
}

// privateLiveCookies copies the cookie file into dir and returns options that
// use the copy.
func privateLiveCookies(dir string, fetch domain.FetchOptions) (domain.FetchOptions, error) {
	if fetch.CookiesFile == "" {
		return fetch, nil
	}
	data, err := os.ReadFile(fetch.CookiesFile) //nolint:gosec // G304: the operator's cookie file
	if err != nil {
		return fetch, fmt.Errorf("read cookies file: %w", errors.Unwrap(err))
	}
	copied := filepath.Join(dir, "cookies.txt")
	if err := os.WriteFile(copied, data, 0o600); err != nil { //nolint:gosec // G703: a fixed name in a directory made for this process
		return fetch, fmt.Errorf("copy cookies file: %w", err)
	}
	fetch.CookiesFile = copied
	return fetch, nil
}

// cookiesReach reports whether a cookie of the file belongs to the server of
// one of the formats.
func cookiesReach(file string, formats []liveFormat) (bool, error) {
	if file == "" {
		return false, nil
	}
	data, err := os.ReadFile(file) //nolint:gosec // G304: the operator's cookie file
	if err != nil {
		return false, fmt.Errorf("read cookies file: %w", errors.Unwrap(err))
	}
	for line := range strings.Lines(string(data)) {
		// domain, subdomains, path, secure, expiry, name, value
		fields := strings.Split(strings.TrimPrefix(strings.TrimSpace(line), "#HttpOnly_"), "\t")
		if len(fields) < 7 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		domain := strings.TrimPrefix(fields[0], ".")
		for _, format := range formats {
			if strings.Contains(format.Cookies, fields[5]+"=") &&
				(strings.Contains(format.Cookies, "Domain="+domain) || strings.Contains(format.Cookies, "Domain=."+domain)) {
				return true, nil
			}
		}
	}
	return false, nil
}

var errLiveRefused = errors.New("the site refused too many fragments in a row")

var liveSkipLine = regexp.MustCompile(`Skipping fragment (\d+)`)

// liveNotes is what the processes of one source found out about the stream.
type liveNotes struct {
	skipped atomic.Bool // at least one fragment is missing
	sliding atomic.Bool // the site no longer has the beginning
	retried atomic.Bool // a request failed and was repeated
	// delivered is set once ffmpeg got the first bytes.
	delivered atomic.Bool
	// done is the number of the last fragment that was handed over, if the
	// fragments came as files.
	done atomic.Int64
	// hole is the number of the first fragment that is missing after the last
	// one that arrived, or 0.
	hole atomic.Int64
}

// nothing reports whether the site had no media for the source although every
// request succeeded.
func (n *liveNotes) nothing() bool {
	return !n.delivered.Load() && !n.skipped.Load() && !n.retried.Load()
}

// liveWatch reads what one yt-dlp process says about the recording.
type liveWatch struct {
	stop  func() // ends the process
	notes *liveNotes
	limit int // missing fragments in a row that end the process
	// pass means that a new media address did not help against the missing
	// fragments. A source that ends with them may then be at its end.
	pass bool

	mu      sync.Mutex
	errors  []string
	tail    tailBuffer
	inARow  int
	last    int  // number of the last missing fragment
	gone    bool // the site says that none of those in a row exists
	absent  bool // the same about the fragment that is asked for now
	refused bool // too many fragments in a row are missing
	noStart bool // the first fragment is gone
}

func (w *liveWatch) line(line string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	line = stripANSI(line)
	if line == liveProgressLine {
		return
	}
	_, _ = io.WriteString(&w.tail, line+"\n")
	skipped := liveSkipLine.FindStringSubmatch(line)
	switch {
	case strings.HasPrefix(line, "ERROR:"):
		w.noStart = w.noStart || strings.Contains(line, "unable to continue")
		if len(w.errors) < 20 {
			w.errors = append(w.errors, line)
		}
	case skipped != nil:
		w.notes.skipped.Store(true)
		number, _ := strconv.Atoi(skipped[1])
		if w.inARow++; w.inARow == 1 || number != w.last+1 {
			// The fragments between two missing ones may still wait on disk.
			w.inARow, w.gone = 1, true
			w.notes.hole.Store(int64(number))
		}
		w.last = number
		w.gone, w.absent = w.gone && w.absent, false
		if w.inARow >= w.limit && !w.refused {
			w.refused = true
			w.stop()
		}
	case strings.Contains(line, "Retrying"):
		w.notes.retried.Store(true)
		w.absent = strings.Contains(line, "HTTP Error 404") || strings.Contains(line, "HTTP Error 410")
	case strings.Contains(line, "from the last 120 hours"):
		w.notes.sliding.Store(true)
	}
}

// delivered notes that the source got media again. number is that of the
// fragment, or 0 when it is unknown: one from before the missing ones may still
// have waited.
func (w *liveWatch) delivered(number int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if number == 0 || number > w.last {
		w.inARow = 0
		w.notes.hole.Store(0)
	}
}

// gaveUp reports whether too many fragments in a row were missing.
func (w *liveWatch) gaveUp() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.refused
}

// liveSourceError explains why a source stopped before the stream did.
type liveSourceError struct {
	// err is what yt-dlp reported as an error. Warnings about requests that
	// were repeated do not count: they would turn any failure of a long
	// recording into a bot check.
	err error
	// hint also counts the warnings. It is used when nothing could be recorded.
	hint error
	// noStart means that the first fragment of the stream is gone.
	noStart bool
}

func (e *liveSourceError) Error() string { return e.err.Error() }

func (e *liveSourceError) Unwrap() error { return e.err }

// failure turns the exit status of a yt-dlp process into an error, or nil when
// it ended normally. reason is set when the recorder itself stopped it.
func (w *liveWatch) failure(r *Runner, err, reason error, fetch domain.FetchOptions) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.refused || w.inARow > 0 && (errors.Is(reason, errLiveSilent) || err == nil && reason == nil && !w.atEnd()) {
		reason = errLiveRefused
	}
	if err == nil && reason == nil {
		return nil
	}
	red := newRedactor(fetch)
	hint := r.failure(cmp.Or(err, reason), w.tail.String(), red)
	strict := error(&Error{Message: message(w.tail.String(), red), ExitCode: exitCode(err)})
	switch {
	case reason != nil:
		strict = reason
	case len(w.errors) > 0:
		strict = r.failure(err, strings.Join(w.errors, "\n"), red)
	}
	return &liveSourceError{err: strict, hint: hint, noStart: w.noStart}
}

// atEnd reports whether a source that ended with missing fragments is at the
// end of the stream. Its media address may have expired instead, or the site
// may refuse everything for a while. Then the rest must not be given up.
func (w *liveWatch) atEnd() bool {
	return w.pass && (w.gone || w.inARow <= liveSkipLimit)
}

func exitCode(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}

func fragmentNumber(name, prefix string) (int, bool) {
	digits, found := strings.CutPrefix(name, prefix)
	if !found {
		return 0, false
	}
	number, err := strconv.Atoi(digits)
	return number, err == nil && number > 0
}
