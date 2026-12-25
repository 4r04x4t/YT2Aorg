package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// liveQueue hands complete segments to the caller, one at a time and in order,
// while the recording goes on.
type liveQueue struct {
	rec       *liveRecorder
	onSegment func(context.Context, domain.LiveSegment) error
	closing   chan struct{} // no more segments will be registered
	failed    chan struct{} // a segment could not be handed over
	done      chan struct{} // run has returned
	err       error         // readable once failed or done is closed
}

func newLiveQueue(rec *liveRecorder, onSegment func(context.Context, domain.LiveSegment) error) *liveQueue {
	return &liveQueue{
		rec: rec, onSegment: onSegment,
		closing: make(chan struct{}), failed: make(chan struct{}), done: make(chan struct{}),
	}
}

// run hands over segments until finish is called, one of them fails or ctx ends.
func (q *liveQueue) run(ctx context.Context) {
	defer close(q.done)
	closing := q.closing
	for {
		changed := q.rec.ledger.watch()
		pending := q.rec.ledger.snapshot().Pending
		if len(pending) == 0 {
			if closing == nil {
				return
			}
			select {
			case <-changed:
			case <-closing:
				closing = nil // look once more: the last segment may be new
			case <-ctx.Done():
				return
			}
			continue
		}
		err := ctx.Err()
		if err == nil {
			err = q.hand(ctx, pending[0])
		}
		if err != nil {
			q.err = err
			close(q.failed)
			return
		}
	}
}

// finish waits until every registered segment was handed over.
func (q *liveQueue) finish() error {
	close(q.closing)
	<-q.done
	return q.err
}

// drain waits until no segment is left, without ending the queue. It reports
// false when that will not happen.
func (q *liveQueue) drain(ctx context.Context) bool {
	for {
		changed := q.rec.ledger.watch()
		if q.rec.ledger.waiting() == 0 {
			return true
		}
		select {
		case <-changed:
		case <-q.failed:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// hasFailed reports whether the caller refused a segment.
func (q *liveQueue) hasFailed() bool {
	select {
	case <-q.failed:
		return true
	default:
		return false
	}
}

func (q *liveQueue) hand(ctx context.Context, part livePart) error {
	path := filepath.Join(q.rec.dir, part.Name)
	part, wanted, err := q.rec.check(ctx, part)
	if err != nil || !wanted {
		return err
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		// The caller deletes a segment only after it is safe. The program
		// stopped between that and saving the state.
		return q.taken(part)
	}
	if err != nil {
		return fmt.Errorf("stat live segment: %w", err)
	}
	state := q.rec.ledger.snapshot()
	if err := q.onSegment(ctx, domain.LiveSegment{
		JobID: q.rec.request.JobID, Sequence: part.Sequence, Name: part.Name,
		Path: path, Size: info.Size(),
		StartedAt: state.at(part.Start), EndedAt: state.at(part.End),
		CoverageKnown: state.Known, LiveFromStart: state.Known && state.FromStart,
		CapturedAt: state.CapturedAt,
	}); err != nil {
		return err
	}
	return q.taken(part)
}

func (q *liveQueue) taken(part livePart) error {
	return q.rec.ledger.update(func(s *liveState) {
		s.Delivered = max(s.Delivered, part.Sequence)
		s.Pending = slices.DeleteFunc(s.Pending, func(p livePart) bool { return p.Sequence == part.Sequence })
	})
}

// checkTail examines the segments from the end of the last round. Their real
// end decides where the next round begins.
func (r *liveRecorder) checkTail(ctx context.Context) error {
	for _, part := range r.ledger.snapshot().Pending {
		if !part.Last {
			continue
		}
		if _, _, err := r.check(ctx, part); err != nil {
			return err
		}
	}
	return nil
}

// check looks at the packets of a waiting segment before it is published. A
// stream the site announced must be there. wanted is false when nothing is
// left to publish.
func (r *liveRecorder) check(ctx context.Context, part livePart) (_ livePart, wanted bool, err error) {
	r.checking.Lock()
	defer r.checking.Unlock()
	pending := r.ledger.snapshot().Pending
	index := slices.IndexFunc(pending, func(p livePart) bool { return p.Sequence == part.Sequence })
	if index < 0 {
		return part, false, nil // with the caller already, or dropped
	}
	part = pending[index]
	path := filepath.Join(r.dir, part.Name)
	if _, err := os.Stat(path); part.Checked || errors.Is(err, os.ErrNotExist) {
		return part, true, nil
	}
	content, err := r.runner.inspectLive(ctx, path)
	switch {
	case errors.Is(err, errLiveUnreadable) && ctx.Err() == nil:
		return part, false, errors.Join(err, r.reject(part, path))
	case err != nil:
		return part, false, err
	case part.Alone:
		return r.settleAlone(part, content, lastEnd(pending))
	case !content.lacks(part.liveStreams):
		return r.settle(ctx, part, path, content, lastEnd(pending))
	case part.Last && (part.Separate || !longer(content.longest(), liveSkew)):
		// The recording stopped just after this file was opened, or the other
		// source had ended before.
		return part, false, r.dropFrom(part, part.known(), longer(lastEnd(pending)-part.known(), liveSkew))
	default:
		return part, false, errors.Join(fmt.Errorf("%w: %s", errLiveNoStream, part.Name), r.reject(part, path))
	}
}

// lastEnd is the media time at which the waiting segments end.
func lastEnd(pending []livePart) float64 { return pending[len(pending)-1].End }

// settle finds out where a segment from the end of a round really ends. until
// is the end of all segments of the round. A round without new media is
// dropped. Where one of two separate sources ended before the other, the
// recording ends: a long one-sided rest is cut off, later segments are dropped,
// and the next round fetches that part again.
func (r *liveRecorder) settle(ctx context.Context, part livePart, path string, content liveContent, until float64) (_ livePart, wanted bool, err error) {
	if !part.Last {
		return part, true, r.ledger.update(part.checked(part.End, false, content.gap()))
	}
	part.End = part.contentEnd(content)
	until = max(until, part.End)
	end, rest := part.End, 0.0
	if part.Separate {
		end, rest = part.Start+content.shortest(), content.longest()-content.shortest()
	}
	uneven := longer(rest, liveEven) && longer(until-end, liveSkew)
	if part.Known > 0 && end <= part.Known+liveSeam && (uneven || until <= max(part.Known, part.Reached)+liveSeam) {
		return part, false, r.dropFrom(part, part.Known, uneven)
	}
	if longer(rest, liveSkew) {
		if err := r.runner.repairLive(ctx, path, content.shortest()); err != nil {
			return part, false, fmt.Errorf("cut one-sided end of live segment: %w", err)
		}
		part.End = end
	}
	checked := part.checked(end, uneven, content.gap())
	if longer(rest, liveEven) {
		return part, true, r.dropAfter(part.Sequence, checked)
	}
	return part, true, r.ledger.update(checked)
}

// settleAlone publishes what only one of two sources still had at the end of
// the stream, unless even that is no longer there. until is the end of all
// segments of the round: the first one may only repeat what is known, while the
// ones after it are new.
func (r *liveRecorder) settleAlone(part livePart, content liveContent, until float64) (_ livePart, wanted bool, err error) {
	missing := content.gap() || content.lacks(part.liveStreams) || longer(content.longest()-content.shortest(), liveEven)
	if !part.Last {
		return part, true, r.ledger.update(part.checked(part.End, false, missing))
	}
	part.End = part.contentEnd(content)
	if part.Known > 0 && max(until, part.End) <= max(part.Known, part.Reached)+liveSeam {
		return part, false, r.dropFrom(part, part.Known, false)
	}
	return part, true, r.ledger.update(part.checked(part.End, false, missing))
}

// contentEnd is where the last segment of a round ends. ffmpeg's list, from
// which End was taken, only follows the video.
func (p livePart) contentEnd(content liveContent) float64 {
	return max(p.End, p.Start+content.longest())
}

// checked is the change of the state after a look at a segment that can be
// published. end is how far both streams reach, which only matters when it is
// the last segment.
func (p livePart) checked(end float64, uneven, missing bool) func(*liveState) {
	p.Checked = true
	return func(s *liveState) {
		s.Known = s.Known && !missing
		for index := range s.Pending {
			if s.Pending[index].Sequence == p.Sequence {
				s.Pending[index] = p
			}
		}
		if s.Next == p.Sequence+1 {
			s.Open, s.End, s.Reached, s.Uneven = end, end, p.End, uneven
		}
	}
}

// dropFrom deletes a segment from the end of a round, and everything after it,
// because it holds nothing that can be published: only one of two streams, or
// only what was recorded before. The recording is known up to end; uneven says
// whether something is missing after it.
func (r *liveRecorder) dropFrom(part livePart, end float64, uneven bool) error {
	r.log.Info("live segment without new media was dropped", "segment", part.Name)
	return r.dropAfter(part.Sequence-1, func(s *liveState) {
		s.Open, s.End, s.Reached, s.Uneven = end, end, max(end, part.Reached), uneven
		// What only one source had was cut off, and now it is gone.
		s.Known = s.Known && (uneven || !part.Rest)
	})
}

// dropAfter deletes the waiting segments after the given number and changes the
// state. No round is running when the end of the last one is examined, so the
// numbers are free afterwards. The state is saved first: a missing file counts
// as delivered, so a crash must not come between the files and the state.
func (r *liveRecorder) dropAfter(sequence int, change func(*liveState)) error {
	err := r.ledger.update(func(s *liveState) {
		if s.Next > sequence+1 {
			s.Dropped = max(s.Dropped, s.Next-1)
			s.Pending = slices.DeleteFunc(s.Pending, func(p livePart) bool { return p.Sequence > sequence })
			s.Next = sequence + 1
		}
		change(s)
	})
	if err != nil {
		return err
	}
	return r.deleteDropped()
}

// deleteDropped deletes the files of dropped segments, also those that an
// interrupted run left.
func (r *liveRecorder) deleteDropped() error {
	state := r.ledger.snapshot()
	if state.Dropped == 0 {
		return nil
	}
	for sequence := state.Next; sequence <= state.Dropped; sequence++ {
		if err := removeIfExists(filepath.Join(r.dir, liveSegmentName(r.request.ID, sequence))); err != nil {
			return err
		}
	}
	return r.ledger.update(func(s *liveState) { s.Dropped = 0 })
}

// reject takes a bad segment out of the queue. The next run records that part
// of the stream again when the site still has it.
func (r *liveRecorder) reject(part livePart, path string) error {
	err := r.ledger.update(func(s *liveState) {
		s.Known = false
		s.Pending = slices.DeleteFunc(s.Pending, func(p livePart) bool { return p.Sequence == part.Sequence })
		if s.Next == part.Sequence+1 {
			s.Open, s.End, s.Reached = part.known(), part.known(), part.known()
		}
	})
	if err != nil {
		return err
	}
	return r.setAside(path, "incomplete")
}
