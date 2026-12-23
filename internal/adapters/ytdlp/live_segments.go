package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// liveFile is one numbered segment file.
type liveFile struct {
	sequence int
	path     string
}

func liveSegmentName(id string, sequence int) string {
	return fmt.Sprintf("%s-%06d.mkv", id, sequence)
}

// liveSegmentFiles lists the numbered segment files in dir, in order.
func liveSegmentFiles(dir, id string) ([]liveFile, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read live segment directory: %w", err)
	}
	var files []liveFile
	for _, entry := range entries {
		number, found := strings.CutPrefix(entry.Name(), id+"-")
		if !found || entry.IsDir() {
			continue
		}
		sequence, err := strconv.Atoi(strings.TrimSuffix(number, ".mkv"))
		if err != nil || sequence < 1 || entry.Name() != liveSegmentName(id, sequence) {
			continue
		}
		files = append(files, liveFile{sequence: sequence, path: filepath.Join(dir, entry.Name())})
	}
	slices.SortFunc(files, func(a, b liveFile) int { return a.sequence - b.sequence })
	return files, nil
}

// recover makes the state and the files of an earlier run agree, so that no
// leftover file can stop the job or be overwritten.
func (r *liveRecorder) recover(ctx context.Context) error {
	if err := r.deleteDropped(); err != nil {
		return err
	}
	files, err := liveSegmentFiles(r.dir, r.request.ID)
	if err != nil {
		return err
	}
	if len(files) > 0 && !r.ledger.snapshot().Started {
		// The program stopped before it had noted when these began.
		r.resumed = false
	}
	if err := r.renumber(len(files) > 0); err != nil {
		return err
	}
	return r.adoptOpenFiles(ctx)
}

// settleFiles deals with everything the last round left, so that the end of the
// recording is known before the next one.
func (r *liveRecorder) settleFiles(ctx context.Context) error {
	if err := r.deleteDropped(); err != nil {
		return err
	}
	if err := r.adoptOpenFiles(ctx); err != nil {
		return err
	}
	return r.checkTail(ctx)
}

// renumber closes holes in the numbers of the waiting segments and moves on to
// the caller's next number when the state is older than the caller's.
func (r *liveRecorder) renumber(leftovers bool) error {
	state := r.ledger.snapshot()
	resume := r.request.ResumeSequence
	if !r.resumed {
		// Without a state only the caller's count of segments is known. They
		// are at least as long as requested, so this rather repeats a little
		// than misses something, and the coverage stays unknown.
		played := float64(resume-1) * r.request.SegmentDuration.Seconds()
		origin := r.streamBegins(livePlan{})
		if origin.IsZero() {
			origin = time.Now().UTC().Add(-time.Duration(resume-1) * r.request.SegmentDuration)
		}
		return r.ledger.update(func(s *liveState) {
			s.Next, s.Delivered = resume, resume-1
			s.Started = resume > 1 || leftovers
			s.Open, s.End, s.Reached = played, played, played
			s.Origin = origin
		})
	}
	next := state.Delivered + 1
	for index, part := range state.Pending {
		if part.Sequence == next+index {
			continue
		}
		name := liveSegmentName(r.request.ID, next+index)
		if err := r.moveSegment(filepath.Join(r.dir, part.Name), name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		state.Pending[index].Sequence, state.Pending[index].Name = next+index, name
	}
	next += len(state.Pending)
	return r.ledger.update(func(s *liveState) {
		s.Pending, s.Next = state.Pending, max(next, resume)
		if resume > next {
			s.Known = false
			if len(s.Pending) == 0 {
				s.Delivered = resume - 1
			}
		}
	})
}

// adoptOpenFiles registers numbered files that ffmpeg wrote but nobody
// registered: the ones before the last are complete, the last one may be cut.
func (r *liveRecorder) adoptOpenFiles(ctx context.Context) error {
	// The state first: the caller may take a segment at any time, and its file
	// must not look like an unknown one then.
	state := r.ledger.snapshot()
	files, err := liveSegmentFiles(r.dir, r.request.ID)
	if err != nil {
		return err
	}
	files = slices.DeleteFunc(files, func(file liveFile) bool {
		return slices.ContainsFunc(state.Pending, func(part livePart) bool { return part.Sequence == file.sequence })
	})
	for index, file := range files {
		if file.sequence <= state.Delivered {
			// The caller has this segment already, or the file is older than
			// everything the state knows. Either way it is not new footage.
			err = r.setAside(file.path, "old")
		} else {
			err = r.adopt(ctx, file, index == len(files)-1)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// adopt registers one file as the next segment. A file nobody can read is
// kept under another name.
func (r *liveRecorder) adopt(ctx context.Context, file liveFile, cut bool) error {
	if cut {
		// A failed repair is no reason to lose the file: a full disk, for
		// example, leaves the original readable.
		if err := r.runner.repairLive(ctx, file.path, 0); err != nil {
			r.log.Warn("unfinished live segment was not repaired", "error", err)
		}
	}
	content, err := r.runner.inspectLive(ctx, file.path)
	if errors.Is(err, errLiveUnreadable) && ctx.Err() == nil {
		r.log.Warn("unfinished live segment holds no media", "error", err)
		return errors.Join(r.setAside(file.path, "unreadable"), r.ledger.update(func(s *liveState) { s.Known = false }))
	}
	if err != nil {
		return err
	}
	state := r.ledger.snapshot()
	name := liveSegmentName(r.request.ID, state.Next)
	if err := r.moveSegment(file.path, name); err != nil {
		return err
	}
	streams := state.Streams
	if !streams.Video && !streams.Audio {
		streams = liveStreams{Video: content.video != nil, Audio: content.audio != nil}
	}
	return r.register(livePart{
		Start: state.Open, End: state.Open + content.longest(), liveStreams: streams, Last: true,
	})
}

// register appends segments with the next numbers to the ones that wait for
// the caller.
func (r *liveRecorder) register(parts ...livePart) error {
	return r.ledger.update(func(s *liveState) {
		for _, part := range parts {
			part.Sequence, part.Name = s.Next, liveSegmentName(r.request.ID, s.Next)
			s.Pending = append(s.Pending, part)
			s.Next++
			s.Open, s.End, s.Reached, s.Uneven = part.End, part.End, part.End, false
		}
	})
}

// moveSegment gives a segment file another number, without replacing a file.
func (r *liveRecorder) moveSegment(path, name string) error {
	target := filepath.Join(r.dir, name)
	if target == path {
		return nil
	}
	if _, err := os.Lstat(target); err == nil {
		if err := r.setAside(target, "old"); err != nil {
			return err
		}
	}
	if err := os.Rename(path, target); err != nil {
		return fmt.Errorf("renumber live segment: %w", err)
	}
	return nil
}

// setAside renames a file so that it no longer counts as a segment.
func (r *liveRecorder) setAside(path, reason string) error {
	aside := fmt.Sprintf("%s.%s-%d", path, reason, time.Now().UnixNano())
	if err := os.Rename(path, aside); err != nil {
		return fmt.Errorf("set live segment aside: %w", err)
	}
	return nil
}
