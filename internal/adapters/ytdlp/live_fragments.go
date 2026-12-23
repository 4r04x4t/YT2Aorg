package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// yt-dlp writes "media.part" and one file per fragment next to it, and it
// remembers in "media.ytdl" how many fragments are done.
const (
	spoolName     = "media"
	spoolFragment = spoolName + ".part-Frag"
)

var (
	// errLiveAgain asks for a new yt-dlp process that continues at the next
	// fragment: too many wait on disk, or a place without fragments is passed.
	errLiveAgain = errors.New("yt-dlp has to be started again")
	errLiveMoved = errors.New("fragment numbers of the stream have moved on")
)

// fromFiles reads fragments that yt-dlp keeps as files, beginning after the
// ones that are already recorded. While the gate is closed the files pile up;
// at the limit yt-dlp is stopped and later started again at the next fragment.
func (s *liveSource) fromFiles(ctx context.Context, w io.Writer) error {
	done := s.skip
	for {
		var err error
		done, err = s.spool(ctx, w, done)
		if !errors.Is(err, errLiveAgain) {
			return err
		}
		if s.notes.sliding.Load() {
			return &liveSourceError{err: errLiveMoved, hint: errLiveMoved}
		}
	}
}

// spool runs yt-dlp once and returns the number of the last fragment that was
// handed over.
func (s *liveSource) spool(ctx context.Context, w io.Writer, done int) (int, error) {
	p, err := s.process(ctx, spoolOutput())
	if err != nil {
		return done, err
	}
	p.cmd.Stdout = &liveLines{fn: p.watch.line}
	if err := writeSpoolStart(p.dir, done); err != nil {
		p.close()
		return done, err
	}
	if err := p.start(); err != nil {
		return done, err
	}
	defer p.close()
	run := &spoolRun{source: s, process: p, done: done, exited: make(chan struct{})}
	go run.wait()
	reason, err := run.forward(ctx, w)
	if err != nil || reason != nil {
		p.kill()
	}
	<-run.exited
	if errors.Is(reason, errLiveRefused) {
		s.notes.hole.Store(int64(run.done + 1)) // yt-dlp may have reported others since
	}
	switch {
	case ctx.Err() != nil:
		return run.done, ctx.Err()
	case err != nil:
		return run.done, err
	case run.full.Load() || errors.Is(reason, errLiveAgain):
		return run.done, errLiveAgain
	default:
		return run.done, p.watch.failure(s.rec.runner, run.status, reason, s.rec.request.Fetch)
	}
}

// writeSpoolStart makes yt-dlp believe that it already has done fragments. It
// only checks that the partial file is not empty. If that ever changes, yt-dlp
// starts from the beginning and ffmpeg drops what is already recorded.
func writeSpoolStart(dir string, done int) error {
	index := fmt.Sprintf(`{"downloader":{"current_fragment":{"index":%d}}}`, done)
	return errors.Join(
		os.WriteFile(filepath.Join(dir, spoolName+".part"), []byte{0}, 0o600),
		os.WriteFile(filepath.Join(dir, spoolName+".ytdl"), []byte(index), 0o600),
	)
}

// spoolRun is one yt-dlp process that writes fragments to its directory.
type spoolRun struct {
	source  *liveSource
	process *liveProcess
	done    int // last fragment handed over
	full    atomic.Bool
	exited  chan struct{}
	status  error // readable once exited is closed
}

// wait watches the size of the directory until yt-dlp has ended.
func (r *spoolRun) wait() {
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		r.status = r.process.cmd.Wait()
	}()
	defer close(r.exited)
	ticker := time.NewTicker(r.source.rec.limits.poll)
	defer ticker.Stop()
	for {
		select {
		case <-ended:
			return
		case <-ticker.C:
			if spoolSize(r.process.dir, r.source.rec.limits.spoolBytes) > r.source.rec.limits.spoolBytes {
				r.full.Store(true)
				r.process.kill()
			}
		}
	}
}

// spoolSize adds up the files of the directory. The partial file repeats what
// the fragment files hold and nobody reads it, so it is emptied when it gets
// large. Where yt-dlp's lock forbids that, it counts.
func spoolSize(dir string, limit int64) int64 {
	partial := filepath.Join(dir, spoolName+".part")
	if info, err := os.Stat(partial); err == nil && info.Size() > limit/4 {
		_ = os.Truncate(partial, 1)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil {
			total += info.Size()
		}
	}
	return total
}

// forward hands fragments over until yt-dlp has ended and none is left.
func (r *spoolRun) forward(ctx context.Context, w io.Writer) (reason, err error) {
	ticker := time.NewTicker(r.source.rec.limits.poll)
	defer ticker.Stop()
	last := time.Now()
	ended := false
	for {
		ready, err := r.ready(ended)
		if err != nil {
			return nil, err
		}
		for _, number := range ready {
			if r.checkAgain(number) {
				return errLiveAgain, nil
			}
			if r.refused(number) {
				return errLiveRefused, nil
			}
			if err := r.hand(ctx, w, number); err != nil {
				return nil, err
			}
			last = time.Now()
			if r.passed(number) {
				return errLiveAgain, nil
			}
		}
		if ended {
			return nil, nil
		}
		if time.Since(last) > r.source.rec.limits.silence {
			return errLiveSilent, nil
		}
		select {
		case <-r.exited:
			ended = true
		case <-ticker.C:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// checkAgain reports whether the source has to go back to the missing fragments
// before the given one, which is the first after them. The site may have refused
// everything until now; then they are no longer missing.
func (r *spoolRun) checkAgain(number int) bool {
	hole := &r.source.hole
	if !hole.persistent() || hole.twice || number == r.done+1 {
		return false
	}
	hole.twice = true
	return true
}

// refused reports whether so many fragments are missing before the given one
// that the site has to be asked again with a new address. yt-dlp is stopped at
// that point, but on a busy machine it can fetch more before that happens. Taking
// those would give up the missing ones for good.
func (r *spoolRun) refused(number int) bool {
	return !r.source.hole.persistent() && number-r.done > r.process.watch.limit
}

// passed reports whether the source is past the missing fragments, or has got
// them. From here on every fragment is worth a long wait again.
func (r *spoolRun) passed(number int) bool {
	hole := &r.source.hole
	if !hole.persistent() || number < hole.first {
		return false
	}
	*hole = liveHole{}
	return true
}

// ready lists the complete fragments that were not handed over yet and deletes
// the ones that were.
func (r *spoolRun) ready(ended bool) ([]int, error) {
	entries, err := os.ReadDir(r.process.dir)
	if err != nil {
		return nil, fmt.Errorf("read live fragments: %w", err)
	}
	return r.waiting(entries, ended)
}

// waiting is ready for a listing of the directory.
//
// A listing is no snapshot. The system reads a large directory in pieces, and a
// fragment that gets its final name between two of them can be absent although a
// later one is there. yt-dlp finishes every fragment before it begins the next.
// So once a later one is listed, a look for the file itself tells for certain
// whether a fragment is missing.
func (r *spoolRun) waiting(entries []os.DirEntry, ended bool) ([]int, error) {
	listed, newest := listedFragments(entries)
	var waiting []int
	next := r.done + 1
	for _, number := range listed {
		if number <= r.done {
			if number < newest || ended { // yt-dlp still reads the newest one
				_ = os.Remove(r.path(number))
			}
			continue
		}
		for ; next < number; next++ {
			_, err := os.Stat(r.path(next))
			if err == nil {
				waiting = append(waiting, next)
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("look for live fragment: %w", err)
			}
		}
		waiting = append(waiting, number)
		next = number + 1
	}
	return waiting, nil
}

// listedFragments returns the numbers of the complete fragments in order, and
// the highest number, which may belong to a fragment that is still written.
func listedFragments(entries []os.DirEntry) (complete []int, newest int) {
	for _, entry := range entries {
		if number, ok := fragmentNumber(entry.Name(), spoolFragment); ok {
			complete = append(complete, number)
			newest = max(newest, number)
		} else if number, ok := fragmentNumber(strings.TrimSuffix(entry.Name(), ".part"), spoolFragment); ok {
			newest = max(newest, number)
		}
	}
	slices.Sort(complete)
	return complete, newest
}

func (r *spoolRun) path(number int) string {
	return filepath.Join(r.process.dir, fmt.Sprintf("%s%d", spoolFragment, number))
}

func (r *spoolRun) hand(ctx context.Context, w io.Writer, number int) error {
	var data []byte
	err := whenFree(func() (err error) {
		data, err = os.ReadFile(r.path(number)) //nolint:gosec // G304: a fragment in this process's private directory
		return err
	})
	if err != nil {
		return fmt.Errorf("read live fragment: %w", err)
	}
	if number != r.done+1 {
		r.source.notes.skipped.Store(true)
	}
	r.process.watch.delivered(number)
	if err := r.source.forward(ctx, w, data); err != nil {
		return err
	}
	r.done = number
	r.source.notes.done.Store(int64(number))
	return nil
}
