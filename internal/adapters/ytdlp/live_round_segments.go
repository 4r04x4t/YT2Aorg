package ytdlp

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
)

// This file follows what ffmpeg writes during a round: when the media begins
// and which segments are complete.

func (d *liveRound) path(sequence int) string {
	return filepath.Join(d.rec.dir, liveSegmentName(d.rec.request.ID, sequence))
}

func (d *liveRound) observe(event segmenterEvent) {
	if event.entry != nil {
		d.entries = append(d.entries, *event.entry)
		return
	}
	d.starts[event.input] = event.start
	if !d.begun && len(d.starts) == len(d.sources) {
		d.begin()
	}
}

// mediaStart returns when the first and the last input begin, on the clock of
// the stream. ffmpeg starts at 0 by itself unless it keeps the stream's own clock.
func (d *liveRound) mediaStart() (first, last float64) {
	if !d.plan.ownClock() || len(d.starts) == 0 {
		return d.open, d.open
	}
	first, last = math.Inf(1), math.Inf(-1)
	for _, start := range d.starts {
		first, last = min(first, start), max(last, start)
	}
	return first + d.shift, last + d.shift
}

// begin notes where the media of this round really starts.
func (d *liveRound) begin() {
	d.begun = true
	d.beginDirect()
	first, last := d.mediaStart()
	if d.plan.ownClock() && d.resume.from == 0 {
		d.offset = d.shift // the list shows the clock of the media
	}
	if d.resume.again {
		d.beginAgain(first, last)
		return
	}
	d.open = first
	sliding := slices.ContainsFunc(d.sources, func(s *liveSource) bool { return s.notes.sliding.Load() })
	d.check(d.rec.firstMedia(d.plan, first, sliding))
}

// beginAgain compares the start of a later round with the wanted one.
func (d *liveRound) beginAgain(first, last float64) {
	late := last > d.resume.end+liveSeam
	if late && d.resume.earlier && d.rec.maySearch() {
		d.out.late = last - d.resume.from
		d.unwanted = true
		d.halt()
		return
	}
	finished := !d.plan.live && !d.plan.formats[0].fragments() && !d.rec.stored()
	if late || !d.plan.rewindable() || finished {
		// Something was missed, or the clock of the finished video need not be
		// the one of the live stream. Twitch goes on with the same video.
		d.lostMedia()
	}
	d.open = max(first, d.open)
	if !d.plan.rewindable() {
		d.check(d.rec.missedFrom(d.resume.end, d.open, d.reason()))
	}
	d.check(d.rec.ledger.update(func(s *liveState) { s.Open, s.Dropped = d.open, 0 }))
}

// check ends the round when the state cannot be saved.
func (d *liveRound) check(err error) {
	if err != nil {
		d.fail(err)
	}
}

// completeFollowed registers the segments after which ffmpeg has already
// opened the next file. Only then is a segment closed and complete. Once an
// input has ended, a segment may lack a stream, so the rest has to wait until
// ffmpeg has ended too, unless that stream is known to be over.
func (d *liveRound) completeFollowed() {
	for len(d.entries) > 0 && (!d.closing || d.alone()) && !d.unwanted {
		if _, err := os.Stat(d.path(d.entries[0].sequence + 1)); err != nil {
			return
		}
		d.check(d.rec.register(d.nextPart(false)))
	}
}

// nextPart takes the first announced segment.
func (d *liveRound) nextPart(last bool) livePart {
	entry := d.entries[0]
	d.entries = d.entries[1:]
	if d.feed != nil {
		// Something may have been left out just where this file begins. The end of
		// the file before does not show that.
		d.open = max(d.open, d.offset+entry.start)
	}
	part := livePart{
		Start: d.open, End: d.offset + entry.end, liveStreams: d.plan.streams(), Last: last,
		Alone: d.closing && d.alone(),
	}
	if d.resume.again && d.out.segments == 0 {
		part.Known, part.Reached, part.Rest = d.resume.end, d.resume.reached, d.resume.uneven
	}
	d.open = part.End
	d.out.segments++
	return part
}

// completeRest registers the segments that ffmpeg wrote at the end, all at
// once: whether a later one counts depends on the one before it. When ffmpeg
// failed, its last file is not complete; the next round or run looks after it.
func (d *liveRound) completeRest(failed bool) {
	if len(d.entries) > 0 && !d.begun {
		if d.begin(); d.unwanted {
			d.discard()
			return
		}
	}
	var parts []livePart
	for len(d.entries) > 0 {
		sequence := d.entries[0].sequence
		if _, err := os.Stat(d.path(sequence + 1)); failed && err != nil {
			break
		}
		parts = append(parts, d.nextPart(true))
	}
	if len(parts) > 0 {
		d.check(d.rec.register(parts...))
	}
}

// ffmpegEnded registers the last segments, or notes why ffmpeg failed.
func (d *liveRound) ffmpegEnded() {
	if d.unwanted {
		d.discard()
		return
	}
	err := d.ffmpeg.err
	d.completeRest(err != nil)
	if err == nil && !d.broken {
		return
	}
	d.out.clean = false
	switch {
	case err == nil:
		d.out.failure = &liveSourceError{err: errLiveInput, hint: errLiveInput}
	case d.broken || !d.halted && (d.running > 0 || d.fed()):
		d.fail(err)
	case !d.halted:
		// Every source ended normally but at least one brought nothing.
		d.out.failure = &liveSourceError{err: errLiveSilent, hint: errLiveSilent}
	}
}

// fed reports whether ffmpeg got something from every source.
func (d *liveRound) fed() bool {
	return !slices.ContainsFunc(d.sources, func(s *liveSource) bool { return !s.notes.delivered.Load() })
}

// discard deletes what a round that began too late has written.
func (d *liveRound) discard() {
	files, err := liveSegmentFiles(d.rec.dir, d.rec.request.ID)
	next := d.rec.ledger.snapshot().Next
	for _, file := range files {
		if file.sequence >= next {
			err = errors.Join(err, removeIfExists(file.path))
		}
	}
	d.check(err)
}
