package ytdlp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// yt-dlp prints one line for every media file it sets out to write and one
// for every media file that is complete and in its final place. Comparing the
// two finds a missing file even when yt-dlp exits with status 0, as it does
// after skipping a stream that is larger than --max-filesize.
const (
	selectedPrefix   = "yt2aorg-selected "
	finishedPrefix   = "yt2aorg-finished "
	selectedTemplate = "before_dl:" + selectedPrefix + "%(filename)j %(requested_formats.:.{format_id,ext})j"
	finishedTemplate = "after_move:" + finishedPrefix + "%(filepath)j"
)

// limitPoll is how often the size of a limited download is measured.
const limitPoll = 500 * time.Millisecond

// mediaFile is one file yt-dlp selected to hold video or audio.
type mediaFile struct {
	name string
	// streams are the files that are joined into name, empty when name is
	// downloaded as it is. yt-dlp deletes them after joining.
	streams  []string
	finished bool
}

// transfer follows one running download through yt-dlp's output and stops it
// when it cannot succeed.
type transfer struct {
	dir      string
	limit    int64 // most bytes of media, or 0
	redactor redactor
	opts     *Options
	login    bool // the call has a login or a cookies file
	stop     context.CancelFunc
	report   func(Progress) // passes progress on to the caller of Download, or nil

	mu      sync.Mutex
	media   []mediaFile
	started bool  // some media bytes have arrived
	skipped bool  // yt-dlp skipped a file because of --max-filesize
	halted  error // why the download was stopped
}

// outputLine handles one line of yt-dlp's standard output.
func (t *transfer) outputLine(line string) {
	if rest, ok := strings.CutPrefix(line, selectedPrefix); ok {
		t.addSelected(rest)
		return
	}
	if rest, ok := strings.CutPrefix(line, finishedPrefix); ok {
		t.markFinished(rest)
		return
	}
	if strings.Contains(line, "larger than max-filesize") {
		t.mu.Lock()
		t.skipped = true
		t.mu.Unlock()
		return
	}
	p, ok := parseProgress(line)
	if !ok {
		return
	}
	if p.FormatID != "" && p.Downloaded > 0 {
		t.mu.Lock()
		t.started = true
		t.mu.Unlock()
	}
	if t.opts.OnProgress != nil {
		t.opts.OnProgress(p)
	}
	if t.report != nil {
		t.report(p)
	}
}

// errorLine handles one line of yt-dlp's standard error.
func (t *transfer) errorLine(line string) {
	switch {
	case !strings.HasPrefix(line, "WARNING:"):
	case t.login && strings.Contains(line, "extraction will be delegated to"):
		// yt-dlp starts ffmpeg right after this line, with the cookies among its
		// arguments. The other way is closed by downloadArgs.
		t.halt(domain.ErrLoginExposed)
	case strings.Contains(line, "merging of multiple formats but ffmpeg is not installed"):
		// Without this stop, every attempt would download the whole video
		// only to find that it cannot be joined.
		t.halt(fmt.Errorf("%w: ffmpeg is needed to join video and audio: install it, or set streams to separate", domain.ErrIncompleteDownload))
	case aboutSideFile(strings.ToLower(line)):
		t.warn(strings.TrimSpace(strings.TrimPrefix(line, "WARNING:")))
	}
}

// addSelected parses `"file name" [{"format_id": "137", "ext": "mp4"}, …]`;
// the list is empty for a file that is downloaded as it is.
func (t *transfer) addSelected(report string) {
	var path string
	var formats []struct {
		FormatID string `json:"format_id"`
		Ext      string `json:"ext"`
	}
	dec := json.NewDecoder(strings.NewReader(report))
	if dec.Decode(&path) != nil || dec.Decode(&formats) != nil {
		return
	}
	m := mediaFile{name: filepath.Base(path)}
	stem := strings.TrimSuffix(m.name, filepath.Ext(m.name))
	for _, f := range formats {
		m.streams = append(m.streams, stem+".f"+f.FormatID+"."+f.Ext)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.media = append(t.media, m)
}

func (t *transfer) markFinished(report string) {
	var path string
	if json.Unmarshal([]byte(report), &path) != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.media {
		if t.media[i].name == filepath.Base(path) {
			t.media[i].finished = true
		}
	}
}

// warn reports something that is missing from an otherwise complete download.
func (t *transfer) warn(text string) {
	if t.opts.OnWarning != nil {
		t.opts.OnWarning(t.redactor.redact(text))
	}
}

// halt stops yt-dlp; the download then fails with err.
func (t *transfer) halt(err error) {
	t.mu.Lock()
	if t.halted == nil {
		t.halted = err
	}
	t.mu.Unlock()
	t.stop()
}

func (t *transfer) haltError() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.halted
}

// state reports whether media bytes have arrived and whether yt-dlp skipped
// something that is larger than the limit.
func (t *transfer) state() (started, skipped bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.started, t.skipped
}

// allFinished reports whether yt-dlp finished every media file it selected.
func (t *transfer) allFinished() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.media) > 0 && !slices.ContainsFunc(t.media, func(m mediaFile) bool { return !m.finished })
}

// watchLimit stops the download once its media outgrows the limit, until ctx
// ends. --max-filesize cannot do this: yt-dlp ignores it for media served in
// fragments (HLS, DASH) and when the server does not tell the size. The
// returned function waits for the watcher to end.
func (t *transfer) watchLimit(ctx context.Context) (wait func()) {
	if t.limit <= 0 {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(limitPoll)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if t.downloaded() > t.limit {
					t.halt(t.limitError())
					return
				}
			}
		}
	}()
	return func() { <-done }
}

func (t *transfer) limitError() error {
	return fmt.Errorf("%w: the media is larger than the limit of %d bytes for this download", domain.ErrNeedsSpace, t.limit)
}

// downloaded returns how many bytes of media have been written so far. The
// file that streams are being joined into is not counted: it holds the same
// bytes again, for which the caller has already reserved room.
func (t *transfer) downloaded() int64 {
	entries, err := os.ReadDir(t.dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, e := range entries {
		if !t.isDownload(e.Name()) {
			continue
		}
		// On Windows e.Info repeats the size in the directory listing, which lags
		// behind while yt-dlp writes. The file may just have been renamed.
		if st, err := os.Lstat(filepath.Join(t.dir, e.Name())); err == nil {
			total += st.Size()
		}
	}
	return total
}

// isDownload reports whether name is a media file being downloaded, or a part
// of one (x.mp4.part, x.mp4.part-Frag7).
func (t *transfer) isDownload(name string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, m := range t.media {
		if strings.HasPrefix(name, m.name+".part") || len(m.streams) == 0 && name == m.name {
			return true
		}
		for _, stream := range m.streams {
			if name == stream || strings.HasPrefix(name, stream+".part") {
				return true
			}
		}
	}
	return false
}
