package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

var (
	errLiveSecret = errors.New("the media server of this stream needs your cookies, " +
		"and yt-dlp would show them to other users of this computer")
)

// liveStartTicks is how often a round looks for the start times that ffmpeg
// prints before it does without them. Both come through different pipes.
const liveStartTicks = 40

// liveTail is how many segments may be written after one stream has ended.
const liveTail = 4

// liveOutcome is what one round achieved.
type liveOutcome struct {
	// clean means that every yt-dlp process and ffmpeg ended normally.
	clean bool
	// segments counts the new segments, and progress reports media that was not
	// there before.
	segments int
	progress bool
	// failure is why a source stopped early.
	failure *liveSourceError
	// plan is what the site offered after the first source had ended.
	plan *livePlan
	// late is by how many seconds the media began after the wanted time.
	late float64
	// empty means that a source had nothing from its first fragment on.
	empty bool
	// again means that the next round begins earlier, with the same plan.
	again bool
	// refused means that the site has just refused to be asked.
	refused bool
	// done is the last fragment that every source handed over, if known.
	done int
	// holes are the numbers of the first missing fragments of the sources that
	// ended with missing ones, by format selector.
	holes map[string]int
	// err ends the recording.
	err error
}

// liveRound is one ffmpeg process with the yt-dlp processes that feed it. All
// its fields belong to the goroutine that runs supervise.
type liveRound struct {
	rec    *liveRecorder
	queue  *liveQueue
	plan   livePlan
	resume liveResume
	gate   *liveGate
	feed   *liveFeed // of a direct Twitch stream, or nil

	sources  []*liveSource
	ffmpeg   *liveSegmenter
	stop     context.CancelFunc // stops the sources
	ended    chan sourceEnd
	probed   chan probeEnd
	running  int   // sources that have not ended
	ready    []int // ended sources whose ffmpeg input is still open
	over     bool  // the site says that the stream has ended
	probing  bool
	halted   bool
	closing  bool // at least one input has ended for ffmpeg too
	broken   bool // ffmpeg stopped reading
	unwanted bool // the round began too late and starts again
	deadline *time.Timer

	starts  map[int]float64
	shift   float64 // media time at which the finished video begins
	offset  float64 // media time of ffmpeg's time 0
	open    float64 // media time at which the next segment begins
	begun   bool
	entries []liveListEntry // announced, not known to be complete
	waited  int             // ticks since the first entry without a start time
	out     liveOutcome
}

type sourceEnd struct {
	index int
	err   error
}

type probeEnd struct {
	plan livePlan
	err  error
}

// round records until the sources end, one of them fails, the caller refuses a
// segment or ctx ends. It leaves no process, goroutine or directory behind.
func (r *liveRecorder) round(ctx context.Context, plan livePlan, resume liveResume, queue *liveQueue) liveOutcome {
	if !plan.ownClock() {
		exposed, err := r.runner.exposesCookies(ctx, r.request.Fetch, plan.formats)
		if exposed {
			err = errLiveSecret
		}
		if err != nil {
			return liveOutcome{err: err}
		}
	}
	dir, err := os.MkdirTemp(r.work, "round-*")
	if err != nil {
		return liveOutcome{err: fmt.Errorf("create live round directory: %w", err)}
	}
	defer func() { _ = os.RemoveAll(dir) }()
	d := &liveRound{
		rec: r, queue: queue, plan: plan, resume: resume,
		gate:   &liveGate{ledger: r.ledger, limit: r.limits.maxWaiting},
		ended:  make(chan sourceEnd),
		probed: make(chan probeEnd, 1),
		starts: make(map[int]float64),
		// The site has confirmed this end already.
		over: resume.alone,
	}
	if !plan.rewindable() {
		d.gate.limit = -1
	}
	sourceCtx, stop := context.WithCancel(ctx)
	defer stop()
	d.stop = stop
	if err := d.start(sourceCtx, dir); err != nil {
		return liveOutcome{err: err}
	}
	d.supervise(ctx, sourceCtx)
	d.collectNotes()
	return d.out
}

// collectNotes keeps what the sources learned about the fragment numbers.
func (d *liveRound) collectNotes() {
	d.collectGaps()
	d.out.holes = make(map[string]int)
	for index, source := range d.sources {
		if done := int(source.notes.done.Load()); index == 0 || done < d.out.done {
			d.out.done = done
		}
		if hole := int(source.notes.hole.Load()); hole > 0 {
			d.out.holes[source.selector] = hole
		}
	}
}

// start prepares the state for the new segment, then starts ffmpeg and the
// sources.
func (d *liveRound) start(ctx context.Context, dir string) error {
	selectors := make([]string, len(d.plan.formats))
	for index, format := range d.plan.formats {
		selectors[index] = exactFormat(format.ID)
	}
	if !d.plan.separate() && len(selectors) == 2 {
		selectors = []string{selectors[0] + "+" + selectors[1]}
	}
	inputs := []liveInput{&stdinInput{}}
	if len(selectors) == 2 {
		second, err := d.rec.limits.pipe()
		if err != nil {
			return err
		}
		inputs = append(inputs, second)
	}
	if !d.plan.live && fragmentLength(d.plan) == 0 {
		// The video that the site made of the stream counts from its own
		// beginning, wherever the clock of the stream was then.
		d.shift = d.rec.ledger.snapshot().Base
	}
	d.open = max(d.resume.from, d.shift)
	if !d.plan.rewindable() {
		d.open = d.rec.elapsed()
	}
	d.offset = d.open
	d.feed = d.rec.openFeed(ctx, d.plan)
	err := d.rec.ledger.update(func(s *liveState) {
		s.Streams, s.Open, s.Dropped, s.SawEnd = d.plan.streams(), d.open, 0, false
		if d.resume.earlier {
			// The computed start may be wrong. Until begin has seen the first
			// media, what ffmpeg writes has no known place in the stream.
			s.Dropped = s.Next + liveTail
		}
	})
	if err == nil {
		d.ffmpeg, err = d.rec.runner.startLiveSegmenter(liveCut{
			dir: d.rec.dir, id: d.rec.request.ID, maps: d.plan.maps(),
			keepClock: d.plan.ownClock(), from: max(d.resume.from-d.shift, 0),
			length: d.rec.request.SegmentDuration, sequence: d.rec.ledger.snapshot().Next,
			keepGaps: d.feed != nil,
		}, inputs)
	}
	if err != nil {
		for _, input := range inputs {
			err = errors.Join(err, input.Close())
		}
		return err
	}
	for index, selector := range selectors {
		source := &liveSource{
			rec: d.rec, gate: d.gate, dir: dir, selector: selector, skip: d.resume.skip,
			start: d.plan.start || !d.plan.live, numbered: fragmentLength(d.plan) > 0,
			hole: d.rec.search.holes[selector], feed: d.feed,
		}
		d.sources = append(d.sources, source)
		d.running++
		go func() { d.ended <- sourceEnd{index: index, err: source.run(ctx, inputs[index])} }()
	}
	return nil
}

// supervise runs until ffmpeg, every source and a running probe have ended.
func (d *liveRound) supervise(ctx, sourceCtx context.Context) {
	ticker := time.NewTicker(d.rec.limits.poll)
	defer ticker.Stop()
	cancelled, failed, events := ctx.Done(), d.queue.failed, d.ffmpeg.events
	for events != nil || d.running > 0 || d.probing {
		select {
		case <-cancelled:
			cancelled = nil
			d.halt()
		case <-failed:
			failed = nil
			d.halt()
		case event, ok := <-events:
			if !ok {
				events = nil
				d.ffmpegEnded()
			} else {
				d.observe(event)
			}
		case end := <-d.ended:
			d.sourceEnded(sourceCtx, end)
		case end := <-d.probed:
			d.siteAnswered(end)
		case <-ticker.C:
			d.tick()
		}
	}
	if d.deadline != nil {
		d.deadline.Stop()
	}
}

// expectEnd gives ffmpeg a limited time to finish its last file.
func (d *liveRound) expectEnd() {
	if d.deadline == nil {
		d.deadline = time.AfterFunc(d.rec.limits.grace, d.ffmpeg.kill)
	}
}

// halt ends the round early. ffmpeg still finishes its last file, because its
// inputs are closed as soon as the sources have stopped.
func (d *liveRound) halt() {
	if d.halted {
		return
	}
	d.halted = true
	d.stop()
	d.closeInputs()
	d.expectEnd()
}

func (d *liveRound) closeInputs() {
	d.closing = d.closing || len(d.ready) > 0
	for _, index := range d.ready {
		_ = d.ffmpeg.inputs[index].Close() // ffmpeg may have ended first
	}
	d.ready = nil
}

func (d *liveRound) fail(err error) {
	if d.out.err == nil {
		d.out.err = err
	}
	d.halt()
}

// sourceEnded decides what the end of one yt-dlp process means. Its input
// stays open while the others go on, so that ffmpeg cannot write anything that
// lacks this stream.
func (d *liveRound) sourceEnded(ctx context.Context, end sourceEnd) {
	d.running--
	d.ready = append(d.ready, end.index)
	notes := &d.sources[end.index].notes
	if notes.skipped.Load() {
		d.lostMedia()
	}
	var failure *liveSourceError
	switch {
	case d.halted:
	case notes.nothing() && (end.err == nil && !d.plan.live || errors.Is(end.err, errLiveSilent)):
		// On a live stream yt-dlp would have waited for more. When it ends there
		// without media, the media server did not answer.
		d.withoutMedia(notes)
	case errors.As(end.err, &failure):
		d.out.failure = failure
		d.halt()
	case errors.Is(end.err, errLiveInput):
		d.broken = true // ffmpeg ended first and will say why
		d.halt()
	case end.err != nil:
		d.fail(end.err)
	case d.over || d.running == 0:
		if d.running == 0 {
			d.out.clean = true
			d.expectEnd()
		}
	default:
		d.gate.hold(true)
		d.probing = true
		go func() {
			plan, err := d.rec.probe(ctx)
			d.probed <- probeEnd{plan: plan, err: err}
		}()
		return
	}
	d.closeInputs()
}

// withoutMedia ends a round in which a source had nothing. ffmpeg cannot open an
// empty input, so what the other source has is of no use either.
func (d *liveRound) withoutMedia(notes *liveNotes) {
	d.out.empty = notes.nothing()
	d.out.failure = &liveSourceError{err: errLiveSilent, hint: errLiveSilent}
	d.halt()
}

// siteAnswered continues or ends a round of which one source has ended.
func (d *liveRound) siteAnswered(end probeEnd) {
	d.probing = false
	if d.halted {
		return
	}
	if isFinal(end.err) {
		d.fail(end.err)
		return
	}
	if end.err == nil {
		d.out.plan = &end.plan
	}
	if end.err != nil || end.plan.live {
		// Unless every source has ended by now, the site stopped offering one
		// of the formats. The next round continues with what it offers now.
		if d.running > 0 {
			d.halt()
		}
		return
	}
	d.over = true
	for _, index := range d.ready {
		if notes := &d.sources[index].notes; !notes.delivered.Load() {
			d.withoutMedia(notes) // the next round asks an ended stream
			return
		}
	}
	d.closeInputs()
	d.gate.hold(false)
}

// alone reports whether the stream is over and what only one of its two sources
// still has may be published.
func (d *liveRound) alone() bool { return d.resume.alone && d.over }

func (d *liveRound) lostMedia() {
	d.check(d.rec.ledger.update(func(s *liveState) { s.Known = false }))
}

// tick looks for completed files.
func (d *liveRound) tick() {
	d.collectGaps()
	if len(d.entries) > 0 && !d.unwanted {
		if d.waited++; !d.begun && d.waited > liveStartTicks {
			d.begin() // ffmpeg writes already but has not said since when
		}
		if d.begun {
			d.completeFollowed()
		}
		if d.closing && !d.alone() && len(d.entries) > liveTail {
			d.halt() // one stream ended long before the other
		}
	}
}
