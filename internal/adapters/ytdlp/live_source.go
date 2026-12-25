package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync/atomic"
	"time"
)

// liveBuffer is how much a source reads and hands over at once. It is small,
// because an audio stream needs seconds for this much.
const liveBuffer = 64 << 10

var (
	errLiveSilent = errors.New("the site delivered no media for too long")
	errLiveInput  = errors.New("ffmpeg stopped reading")
)

// liveGate stops the sources of a round while the caller is behind, or while
// the recorder finds out why one of them ended.
type liveGate struct {
	ledger *liveLedger
	limit  int // complete segments that may wait; negative means no limit
	held   atomic.Bool
}

// wait returns when more media may be handed over.
func (g *liveGate) wait(ctx context.Context) error {
	for {
		changed := g.ledger.watch()
		if !g.held.Load() && (g.limit < 0 || g.ledger.waiting() <= g.limit) {
			return ctx.Err()
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (g *liveGate) hold(held bool) {
	g.held.Store(held)
	g.ledger.wake()
}

// liveSource delivers one format, or two that yt-dlp merges, to ffmpeg.
type liveSource struct {
	rec      *liveRecorder
	gate     *liveGate
	dir      string // the round's directory
	selector string // the format
	start    bool   // from the beginning of the stream
	numbered bool   // the format is made of numbered fragments
	// skip is the number of fragments that are already recorded. yt-dlp can
	// leave them out only when it writes to a file.
	skip int
	// hole is where fragments were missing in the rounds before.
	hole  liveHole
	notes liveNotes
	// feed, when set, fetches the media instead of yt-dlp.
	feed *liveFeed
}

// process prepares a yt-dlp process that treats missing fragments the way the
// rounds before suggest.
func (s *liveSource) process(ctx context.Context, output []string) (*liveProcess, error) {
	patience := s.hole.patience()
	args := append(liveMediaArgs(s.selector, s.start, patience), s.rec.onlyThisStream()...)
	p, err := s.rec.newProcess(ctx, s.dir, slices.Concat(args, output), &s.notes)
	if err != nil {
		return nil, err
	}
	p.watch.limit, p.watch.pass = patience.limit, s.hole.persistent()
	return p, nil
}

// run feeds input until yt-dlp ends or ctx does. nil means that yt-dlp ended
// normally, which does not say that the stream has ended.
func (s *liveSource) run(ctx context.Context, input liveInput) error {
	w, err := input.writer(ctx)
	if err != nil {
		return err
	}
	if s.feed != nil {
		return s.fromPlaylist(ctx, w)
	}
	if s.skip > 0 || s.numbered && s.hole.persistent() {
		return s.fromFiles(ctx, w)
	}
	return s.fromPipe(ctx, w)
}

// fromPipe copies yt-dlp's standard output. A closed gate blocks yt-dlp.
func (s *liveSource) fromPipe(ctx context.Context, w io.Writer) error {
	p, err := s.process(ctx, livePipeOutput())
	if err != nil {
		return err
	}
	stdout, err := p.cmd.StdoutPipe()
	if err != nil {
		p.close()
		return fmt.Errorf("connect yt-dlp live output: %w", err)
	}
	if err := p.start(); err != nil {
		return err
	}
	reason, err := s.relay(ctx, p, stdout, w)
	if err != nil || reason != nil {
		p.kill()
	}
	status := p.wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	return p.watch.failure(s.rec.runner, status, reason, s.rec.request.Fetch)
}

// relay copies until yt-dlp closes its output. reason is set when the source
// was silent for too long; time spent waiting for the gate or for ffmpeg does
// not count.
func (s *liveSource) relay(ctx context.Context, p *liveProcess, r io.Reader, w io.Writer) (reason, err error) {
	var silent atomic.Bool
	watchdog := time.AfterFunc(s.rec.limits.silence, func() {
		silent.Store(true)
		p.kill()
	})
	defer watchdog.Stop()
	buffer := make([]byte, liveBuffer)
	for {
		watchdog.Reset(s.rec.limits.silence)
		n, readErr := r.Read(buffer)
		watchdog.Stop()
		if n > 0 {
			if s.start && s.numbered && p.watch.gaveUp() {
				// This may come from after the missing fragments. The next round
				// asks for all of it again.
				return errLiveRefused, nil
			}
			p.watch.delivered(0)
			if err := s.forward(ctx, w, buffer[:n]); err != nil {
				return nil, err
			}
		}
		switch {
		case readErr == nil:
		case silent.Load():
			return errLiveSilent, nil
		default:
			return nil, nil // the exit status tells the rest
		}
	}
}

func (s *liveSource) forward(ctx context.Context, w io.Writer, data []byte) error {
	if err := s.gate.wait(ctx); err != nil {
		return err
	}
	if _, err := w.Write(data); err != nil {
		return fmt.Errorf("%w: %w", errLiveInput, err)
	}
	s.notes.delivered.Store(true)
	return nil
}
