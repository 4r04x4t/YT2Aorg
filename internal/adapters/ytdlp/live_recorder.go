package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// liveIdleRounds is how many rounds without new media are needed before the
// recorder believes that there is nothing more.
const liveIdleRounds = 3

// liveRecorder is one Record call.
type liveRecorder struct {
	runner  *Runner
	request ports.LiveRecordRequest
	limits  liveLimits
	log     *slog.Logger
	dir     string // request.Dir as an absolute path
	work    string // private directory of this call
	ledger  *liveLedger
	resumed bool // an earlier run left its state

	checking  sync.Mutex // held while a segment file is examined
	fromStart bool       // ask for formats that reach back to the beginning
	noStart   int        // rounds that failed because the beginning is gone
	search    liveSearch // where the next round begins

	// These belong to a direct Twitch stream, see live_feed.go.
	feed   *liveFeed
	noFeed bool // yt-dlp has to fetch the media
	clock  feedClock
	// offline is when the site first said that a direct stream does not run.
	offline time.Time
	// shown is how long a running past broadcast was at the last look.
	shown float64
}

func newLiveRecorder(runner *Runner, request ports.LiveRecordRequest, limits liveLimits) (*liveRecorder, error) {
	dir, err := filepath.Abs(request.Dir)
	if err != nil {
		return nil, fmt.Errorf("resolve live work directory: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create live work directory: %w", err)
	}
	r := &liveRecorder{
		runner: runner, request: request, limits: limits, dir: dir,
		log: slog.Default().With("job", request.JobID),
	}
	if err := r.cleanStale(); err != nil {
		return nil, err
	}
	var warning error
	r.ledger, r.resumed, warning = openLiveLedger(dir, request.ID)
	if warning != nil {
		r.log.Warn("live recording state was not usable", "error", warning)
	}
	r.fromStart = !r.ledger.snapshot().FromNow && !r.direct()
	if r.work, err = os.MkdirTemp(dir, "work-*"); err != nil {
		return nil, fmt.Errorf("create live work directory: %w", err)
	}
	return r, nil
}

// close removes the private files of this call. Windows may need a moment
// until a stopped process lets go of them; whatever stays is removed by the
// next call.
func (r *liveRecorder) close() {
	var err error
	for range 20 {
		if err = os.RemoveAll(r.work); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	r.log.Warn("live work directory was not removed", "error", err)
}

// cleanStale removes what a killed run left behind, after saving its chat.
func (r *liveRecorder) cleanStale() error {
	root := os.DirFS(r.dir)
	chats, err := fs.Glob(root, "work-*/"+chatDir+"/*/data/"+chatFile)
	if err != nil {
		return fmt.Errorf("find interrupted live chat: %w", err)
	}
	for _, chat := range chats {
		path := filepath.Join(r.dir, filepath.FromSlash(chat))
		if err := r.keepChat(path); err != nil {
			return err
		}
		if err := removeIfExists(path); err != nil {
			return err // otherwise it would be added twice
		}
	}
	for _, pattern := range []string{"work-*", ".live-state-*", ".live-chat-*", "*.mkv.repair"} {
		stale, err := fs.Glob(root, pattern)
		if err != nil {
			return fmt.Errorf("find interrupted live work: %w", err)
		}
		for _, name := range stale {
			if err := os.RemoveAll(filepath.Join(r.dir, name)); err != nil {
				r.log.Warn("leftover of an interrupted recording was not removed", "error", err)
			}
		}
	}
	return nil
}

// result describes what all runs of this job recorded together. The chat is
// returned only at the end, because it is one file.
func (r *liveRecorder) result(ended bool) (ports.LiveRecordResult, error) {
	state := r.ledger.snapshot()
	result := ports.LiveRecordResult{
		CoverageKnown:   state.Known,
		LiveFromStart:   state.Known && state.FromStart,
		FirstCapturedAt: state.CapturedAt,
		Ended:           ended,
	}
	if !ended {
		return result, nil
	}
	report, err := r.reportFiles()
	if err != nil {
		return ports.LiveRecordResult{}, err
	}
	result.Files = report
	if !chatWanted(r.request) {
		return result, nil
	}
	files, err := collectLiveFiles(r.dir, r.request.ID)
	if err != nil {
		return ports.LiveRecordResult{}, err
	}
	if len(files) == 0 {
		r.log.Warn("live chat was requested but not captured")
	}
	result.Files = append(files, report...)
	return result, nil
}

// loop records round after round until the stream has ended (true), nothing
// new arrives any more (false), or an error ends it. It also returns false
// when the caller refused a segment; the queue has that error.
func (r *liveRecorder) loop(ctx context.Context, queue *liveQueue, chat *liveChat) (bool, error) {
	if r.ledger.snapshot().Ended {
		return true, nil
	}
	pace := &livePace{limits: r.limits, last: time.Now()}
	plan, err := r.openStream(ctx, pace, queue)
	if err != nil {
		return false, err
	}
	// A stream that can be rewound loses nothing while old segments are
	// uploaded. Any other must be recorded now.
	if plan.rewindable() && !queue.drain(ctx) {
		return false, ctx.Err()
	}
	chat.start(ctx, plan)
	for {
		ended, err := r.captured(plan)
		if ended || err != nil {
			return ended, err
		}
		next, ended, err := r.advance(ctx, plan, queue, pace)
		if next == nil {
			return ended, err
		}
		plan = *next
	}
}

// advance records one round and returns what to record next. next is nil when
// the call is over, and then ended says whether the stream is, too.
func (r *liveRecorder) advance(ctx context.Context, plan livePlan, queue *liveQueue, pace *livePace) (next *livePlan, ended bool, err error) {
	var out liveOutcome
	if r.nothingNew(plan) {
		r.waitForMore(plan, pace)
	} else if out, err = r.recordRound(ctx, plan, queue, pace); err != nil || queue.hasFailed() && !out.clean {
		return nil, false, err
	}
	next = &plan // from an earlier fragment
	if !out.again {
		// Even after a failed upload it matters whether the stream has ended,
		// so that the next call does not record it again.
		offered, ended, err := r.conclude(ctx, out, pace, queue)
		if ended || err != nil || queue.hasFailed() || pace.exhausted() {
			return nil, ended, err
		}
		next = &offered
	}
	if err := pace.wait(ctx, queue); err != nil || queue.hasFailed() {
		return nil, false, err
	}
	return next, false, nil
}

// openStream returns what can be recorded of a stream that has begun.
func (r *liveRecorder) openStream(ctx context.Context, pace *livePace, queue *liveQueue) (livePlan, error) {
	plan, err := r.awaitStart(ctx)
	if err != nil && !r.final(err) && errors.Is(err, domain.ErrBotCheck) {
		plan, err = r.nextPlan(ctx, liveOutcome{refused: true}, pace, queue)
	}
	if err != nil {
		return livePlan{}, err
	}
	if len(plan.formats) == 0 && !r.ledger.snapshot().Started {
		if r.direct() {
			return livePlan{}, fmt.Errorf("%w: the stream is over and nothing of it was recorded", domain.ErrNotLive)
		}
		return livePlan{}, fmt.Errorf("%w: the stream is over and nothing of it is left", domain.ErrUnavailable)
	}
	return plan, r.dateStream(plan)
}

// conclude finds out what the site offers after a round and whether the
// recording is done.
func (r *liveRecorder) conclude(ctx context.Context, out liveOutcome, pace *livePace, queue *liveQueue) (livePlan, bool, error) {
	next, err := r.nextPlan(ctx, out, pace, queue)
	if err != nil {
		return livePlan{}, false, err
	}
	done, err := r.finished(out, next, pace)
	if err == nil && !done && pace.exhausted() && out.failure != nil {
		err = out.failure.err
		if !r.ledger.snapshot().Started {
			err = out.failure.hint
		}
	}
	return next, done, err
}

// recordRound runs one round and draws the conclusions for the next one.
func (r *liveRecorder) recordRound(ctx context.Context, plan livePlan, queue *liveQueue, pace *livePace) (liveOutcome, error) {
	if err := r.settleFiles(ctx); err != nil {
		return liveOutcome{}, err
	}
	resume := r.resumePoint(plan)
	out := r.round(ctx, plan, resume, queue)
	switch {
	case out.err != nil:
		return out, out.err
	case ctx.Err() != nil:
		return out, ctx.Err()
	case out.failure != nil && r.final(out.failure):
		return out, out.failure
	case r.missed(plan, resume, out):
		out.again = true
		return out, nil
	case out.failure != nil && out.failure.noStart:
		// The beginning may only have expired between two requests.
		r.noStart++
		r.fromStart = r.noStart < 2
	}
	if err := r.checkTail(ctx); err != nil {
		return out, err
	}
	progress := out.segments > 0 && r.ledger.snapshot().End > resume.end+liveSeam
	out.progress = progress
	r.learn(plan, out, progress)
	pace.round(progress)
	out.again = r.feedGoesOn(out)
	return out, nil
}

// nextPlan asks the site what comes after a round, unless the round already
// did. A site that does not answer is asked again for a while. When the caller
// has refused a segment, one unanswered question is enough: the stream counts
// as live, and the next call asks again.
func (r *liveRecorder) nextPlan(ctx context.Context, out liveOutcome, pace *livePace, queue *liveQueue) (livePlan, error) {
	if out.plan != nil {
		return *out.plan, nil
	}
	// A rest after a refusal must not hold up the round that follows the answer.
	defer func(pause time.Duration) { pace.pause = min(pace.pause, max(pause, r.limits.retryFirst)) }(pace.pause)
	if out.refused {
		pace.rest(r.limits.refused)
		if err := pace.wait(ctx, queue); err != nil {
			return livePlan{}, err
		}
	}
	for {
		// The answer brings new addresses, so another route may take over.
		r.request.Fetch.Route.Loosen()
		plan, err := r.probe(ctx)
		if err == nil || ctx.Err() != nil || r.final(err) || isNotStarted(err) {
			return plan, err
		}
		pace.round(false)
		if pace.exhausted() {
			return plan, err
		}
		if errors.Is(err, domain.ErrBotCheck) {
			pace.rest(r.limits.refused)
		}
		if waitErr := pace.wait(ctx, queue); waitErr != nil {
			return plan, waitErr
		}
		if queue.hasFailed() {
			return livePlan{live: true}, nil
		}
	}
}

// finished reports whether an ended stream is recorded completely, or as far
// as the site still allows. While the site refuses media that it lists, the
// recording is not finished; the caller gets an error and can try again later.
func (r *liveRecorder) finished(out liveOutcome, next livePlan, pace *livePace) (bool, error) {
	state := r.ledger.snapshot()
	switch {
	case next.live, r.cutShort(out, next):
		return false, nil
	case out.clean && !state.Uneven:
		return true, nil
	case len(next.formats) == 0, out.empty && state.Started && pace.idle >= liveIdleRounds:
		return true, r.ledger.update(func(s *liveState) { s.Known = false })
	default:
		return false, nil
	}
}

// firstMedia notes where and when the recording of this job began.
func (r *liveRecorder) firstMedia(plan livePlan, media float64, sliding bool) error {
	now, dated := r.mediaBegan()
	begins := r.streamBegins(plan)
	return r.ledger.update(func(s *liveState) {
		s.Started, s.Known = true, true
		s.Base, s.End, s.Reached, s.Open = media, media, media, media
		s.FromNow = !plan.rewindable()
		s.FromStart = !s.FromNow && !sliding
		s.Origin, s.CapturedAt, s.Dated = now, now, dated
		switch {
		case sliding:
			s.Origin = now.Add(-liveWindow)
			s.CapturedAt = s.Origin
		case s.FromStart:
			s.CapturedAt = begins
			if !begins.IsZero() {
				s.Origin = begins
			}
		}
	})
}

// streamBegins returns when the site says the stream began, or the zero time.
func (r *liveRecorder) streamBegins(plan livePlan) time.Time {
	if plan.begins.IsZero() && r.request.Info.ReleaseTimestamp > 0 {
		return time.Unix(r.request.Info.ReleaseTimestamp, 0).UTC()
	}
	return plan.begins
}

// dateStream replaces the guessed beginning of a recording by what the site
// says, for example when the state was lost.
func (r *liveRecorder) dateStream(plan livePlan) error {
	begins, state := r.streamBegins(plan), r.ledger.snapshot()
	if begins.IsZero() || !state.Started || state.FromNow || !state.CapturedAt.IsZero() {
		return nil
	}
	return r.ledger.update(func(s *liveState) { s.Origin = begins })
}

// elapsed is the position on the media clock of a source that has no clock of
// its own and can only be recorded from now on.
func (r *liveRecorder) elapsed() float64 {
	state := r.ledger.snapshot()
	if !state.Started {
		return 0
	}
	return max(state.End, state.Base+time.Since(state.Origin).Seconds())
}

// final is isFinal for this recording. When Twitch wants no more questions for a
// moment, a direct stream is asked for again a little later: nobody can fetch
// afterwards what is not recorded now, and one question is all it takes.
func (r *liveRecorder) final(err error) bool {
	return isFinal(err) && (!r.direct() || !errors.Is(err, domain.ErrBotCheck))
}

// isFinal reports whether err says that trying again now is pointless or not
// allowed: a bot check, an access limit or a video that is gone.
func isFinal(err error) bool {
	for _, kind := range []error{
		domain.ErrBotCheck, domain.ErrAgeRestricted, domain.ErrLoginRequired, domain.ErrMembersOnly,
		domain.ErrUnavailable, domain.ErrNotLive, domain.ErrUnsupportedURL, domain.ErrAccessUnverified,
		domain.ErrRouteNotAllowed, domain.ErrRoutesForbidden,
	} {
		if errors.Is(err, kind) {
			return true
		}
	}
	return false
}

// livePace spaces the rounds and notices when nothing new arrives any more.
type livePace struct {
	limits liveLimits
	last   time.Time // when new media was last recorded
	pause  time.Duration
	idle   int // rounds without new media since then
}

func (p *livePace) round(progress bool) {
	if progress {
		p.last, p.pause, p.idle = time.Now(), 0, 0
		return
	}
	p.idle++
}

// rest makes the next pause at least this long.
func (p *livePace) rest(least time.Duration) { p.pause = max(p.pause, least/2) }

func (p *livePace) exhausted() bool {
	return p.idle >= liveIdleRounds && time.Since(p.last) > p.limits.giveUp
}

// wait pauses before the next round or question. It returns early when the
// caller refuses a segment.
func (p *livePace) wait(ctx context.Context, queue *liveQueue) error {
	p.pause = min(max(2*p.pause, p.limits.retryFirst), p.limits.retryMax)
	timer := time.NewTimer(p.pause)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-queue.failed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
