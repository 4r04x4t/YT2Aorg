package ytdlp

import (
	"errors"
	"math"
	"time"
)

// This file decides where a round begins. yt-dlp counts fragments, the recorder
// knows media times, and the announced length of a fragment is only about right.
// So the first guess can miss, and a place can be empty.

const (
	// liveSearches is how often a round may start again because the first media
	// came after the wanted time.
	liveSearches = 3
	// liveWindow is the part of a stream that YouTube keeps.
	liveWindow = 120 * time.Hour
	// liveReplaySlack is how much shorter than the finished video a recording
	// may be and still count as complete, in seconds. Sites round the length.
	liveReplaySlack = 2
	// liveSkipLimit is how many fragments in a row a source may usually fail to
	// get. More means that the media address has expired or is refused.
	liveSkipLimit = 5
)

// liveSearch is what the rounds of this call found out about the way back into
// the stream. Everything but back is forgotten once there is new media.
type liveSearch struct {
	back  int // how many fragments earlier than computed to begin
	late  int // rounds whose media began after the wanted time
	empty int // rounds that began after the last fragment
	// uneven counts the rounds that brought nothing more for the source that
	// ended first, although the site calls the stream over.
	uneven int
	// holes are the places where each source, named by its format selector,
	// could not get fragments.
	holes map[string]liveHole
}

// liveHole is a place where fragments are missing.
type liveHole struct {
	first  int  // number of the first missing fragment
	rounds int  // rounds that ended there
	twice  bool // still empty after a later fragment had arrived
}

// persistent reports whether the fragments were also missing with a new media
// address. Then they are gone, and the source has to get past them.
func (h liveHole) persistent() bool { return h.rounds >= 2 }

// livePatience says how a source treats fragments that it cannot get.
type livePatience struct {
	retries int    // for one fragment
	pause   string // before a retry, as yt-dlp's --retry-sleep takes it
	limit   int    // missing fragments in a row that end the source
}

// patience is long usually, and gets shorter on the way past a hole: with 30
// seconds for every missing fragment, a long one would take hours.
func (h liveHole) patience() livePatience {
	switch {
	case !h.persistent():
		return livePatience{retries: 5, pause: "exp=1:16", limit: liveSkipLimit}
	case h.rounds == 2:
		return livePatience{retries: 1, pause: "1", limit: 10 * liveSkipLimit}
	case h.rounds == 3:
		return livePatience{retries: 1, pause: "0", limit: 100 * liveSkipLimit}
	default:
		return livePatience{retries: 1, pause: "0", limit: 1000 * liveSkipLimit}
	}
}

// liveResume says where a round begins.
type liveResume struct {
	again   bool    // something was recorded before
	end     float64 // media time of the last recorded media
	reached float64 // the same for the stream that was recorded further
	uneven  bool    // the end of one stream was cut off
	from    float64 // drop media before this time; 0 keeps everything
	skip    int     // fragments that yt-dlp can leave out
	earlier bool    // there are fragments before the ones after skip
	// alone lets the round publish the end that only one of two sources has: the
	// stream is over, and one more round brought nothing for the other source.
	alone bool
}

// resumePoint computes where the next round begins. ffmpeg drops everything
// before from, so beginning too early only costs time.
func (r *liveRecorder) resumePoint(plan livePlan) liveResume {
	state := r.ledger.snapshot()
	resume := liveResume{
		again: state.Started, end: state.End, reached: state.Reached, uneven: state.Uneven,
		alone: state.Uneven && !plan.live && r.search.uneven > 0,
	}
	overlap := r.limits.overlap.Seconds()
	from := state.End - overlap
	if !state.Started || !plan.rewindable() || from <= state.Base {
		return resume
	}
	resume.from = from
	length := fragmentLength(plan)
	if length == 0 {
		return resume
	}
	guess, first := state.fragmentAt(from, length), 0
	if guess > 0 && length <= overlap {
		// The first fragment is recorded, and yt-dlp fails when it is missing.
		first = 1
	}
	resume.skip = max(guess-2-r.search.back, first)
	resume.earlier = resume.skip > first
	return resume
}

// fragmentAt computes how many fragments of the given length lie between the
// first one that the site still has and a media time.
func (s liveState) fragmentAt(media, length float64) int {
	// Once a stream is older than the window, yt-dlp calls the oldest fragment
	// that is left number 1. After the end of the stream that no longer moves,
	// so this number is then rather too small.
	forgotten := max(time.Since(s.Origin.Add(liveWindow)).Seconds(), 0)
	return int(max(media-s.Base-forgotten, 0) / length)
}

// fragmentLength is the length of one fragment in seconds, or 0 when the
// formats are not made of numbered fragments.
func fragmentLength(plan livePlan) float64 {
	length := 0.0
	for _, format := range plan.formats {
		if !format.fragments() || format.Fragment <= 0 {
			return 0
		}
		if length == 0 || format.Fragment < length {
			length = format.Fragment
		}
	}
	return length
}

// missed reports whether a round began after the wanted media, and lets the
// next one begin earlier. Media that came too late tells how much. When there
// was none, the steps grow until the last one reaches the first fragment.
func (r *liveRecorder) missed(plan livePlan, resume liveResume, out liveOutcome) bool {
	switch {
	case out.late > 0:
		r.search.late++
		r.search.back += int(math.Ceil(out.late/fragmentLength(plan))) + 1
	case out.empty && resume.earlier:
		r.search.empty++
		switch r.search.empty {
		case 1:
			r.search.back += resume.skip/100 + 10
		case 2:
			r.search.back += resume.skip/10 + 100
		default:
			r.search.back += resume.skip
		}
	default:
		return false
	}
	return true
}

// learn keeps what a round that began at the right place tells about the next.
func (r *liveRecorder) learn(plan livePlan, out liveOutcome, progress bool) {
	state := r.ledger.snapshot()
	if progress {
		r.search = liveSearch{back: r.search.back}
	} else if state.Uneven && !plan.live && out.failure == nil {
		r.search.uneven++
	}
	if out.done > 0 {
		// The last fragment ended where the recording ends now.
		r.search.back = state.fragmentAt(state.End, fragmentLength(plan)) - out.done
	}
	if out.failure == nil || !errors.Is(out.failure, errLiveRefused) {
		return
	}
	if r.search.holes == nil {
		r.search.holes = make(map[string]liveHole)
	}
	for selector, first := range out.holes {
		r.search.holes[selector] = liveHole{first: first, rounds: r.search.holes[selector].rounds + 1}
	}
}

// maySearch reports whether a round that began too late may start again.
func (r *liveRecorder) maySearch() bool { return r.search.late < liveSearches }

// captured reports whether there is nothing to record of an ended stream: the
// site has nothing left, the recording began in the middle and its place in
// the finished video is unknown, or that video is not longer. Numbered
// fragments are always asked for, because a look at the last ones is cheap.
func (r *liveRecorder) captured(plan livePlan) (bool, error) {
	state := r.ledger.snapshot()
	switch {
	case plan.live || !state.Started:
		return false, nil
	case state.FromNow || len(plan.formats) == 0:
		// The stream went on while nobody recorded it.
		return true, r.ledger.update(func(s *liveState) { s.Known, s.MissedEnd = false, r.direct() && !s.SawEnd })
	default:
		return fragmentLength(plan) == 0 && plan.replay > 0 &&
			state.End-state.Base >= plan.replay-liveReplaySlack, nil
	}
}
