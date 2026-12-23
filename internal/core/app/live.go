package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	defaultLiveSegmentDuration = 45 * time.Minute
	// defaultLiveTries and the backoff keep one step going for more than an
	// hour, which covers most outages.
	defaultLiveTries = 10
	liveBackoffBase  = 30 * time.Second
	liveBackoffMax   = 15 * time.Minute
	// liveDurationSlack is how much shorter than the finished video the
	// segments may be and still count as the whole stream.
	liveDurationSlack = time.Minute
)

// ErrLiveInterrupted reports a recording that stopped before the stream ended.
// Recorded footage is kept, and the next attempt continues the recording.
var ErrLiveInterrupted = errors.New("live recording stopped before the stream ended")

// errLiveEmpty reports a stream that ended without delivering any footage.
var errLiveEmpty = errors.New("live stream ended without any recorded footage")

// LiveArchiver records one live stream, appends each closed segment to one
// Internet Archive item, and deletes the local file only after its checkpoint
// is durable.
type LiveArchiver struct {
	Job             domain.Job
	Recorder        ports.LiveRecorder
	Resolver        ports.Resolver
	Archive         ports.Archive
	Segments        ports.LiveSegmentStore
	Items           ItemFactory
	WorkDir         string
	Chat            domain.ChatMode
	ChatProcessor   *livechat.Processor
	OnWarning       func(error)
	SegmentDuration time.Duration
	OnEvent         func(Event)
	// Disk keeps the recording within the free-space reserve and the storage
	// cap. nil means no limits.
	Disk *LiveDisk
	// MaxTries is how often a step that fails for a temporary reason (upload,
	// verification, access check) runs before it is given up. 0 means the
	// default, 1 means no repetition.
	MaxTries int
	// Wait pauses between two tries; nil waits for real. Tests replace it.
	Wait func(context.Context, time.Duration) error
	// Now returns the current time; nil means time.Now. Tests replace it.
	Now func() time.Time
}

// liveRun is one call of LiveArchiver.ArchiveMany.
type liveRun struct {
	*LiveArchiver
	options Options
	url     string
	dir     string

	// mu guards the fields below while the recorder runs, because it may call
	// onSegment from another goroutine, and publishBacklog runs in its own.
	mu       sync.Mutex
	state    liveState
	info     domain.Info
	metadata domain.Metadata
	result   Result
	// last is the highest segment number in the ledger.
	last int
	// owned reports that this job may append to the item, see destination.
	owned bool
	// gone is why the site no longer serves the stream, when that was already
	// so at the start of this run. Then nothing new is recorded; the recorder
	// only hands over leftovers, the files an earlier run left in dir, by name
	// and with the time they were last written.
	gone      error
	leftovers map[string]time.Time
	// backlog reports that segments of earlier runs wait in the ledger.
	backlog bool
	// failure is the first segment that could not be taken over.
	failure error
	// until limits the repetitions while something is recorded, see limitTime.
	// It is zero at all other times.
	until time.Time
	// once switches repetitions off.
	once bool
}

// ArchiveMany implements ArchiveJobRunner. Live jobs contain exactly one URL.
// Besides invalid input it returns an error only when ctx ended before the
// recording was finished; the report then still tells what was achieved.
func (a *LiveArchiver) ArchiveMany(
	ctx context.Context,
	urls []string,
	options Options,
) (Report, error) {
	if len(urls) != 1 {
		return Report{}, fmt.Errorf("live job contains %d URLs, want one", len(urls))
	}
	if err := a.validate(); err != nil {
		return Report{}, err
	}
	run := &liveRun{
		LiveArchiver: a, options: options, url: urls[0],
		dir: filepath.Join(a.WorkDir, a.Job.ID), result: Result{URL: urls[0]},
	}
	result := run.archive(ctx)
	report := Report{Results: []Result{result}}
	if err := ctx.Err(); err != nil && result.Status == StatusFailed {
		return report, err
	}
	return report, nil
}

func (r *liveRun) archive(ctx context.Context) Result {
	r.emit(EventChecking, r.result)
	if !r.options.DryRun {
		if err := r.loadState(); err != nil {
			return r.fail(err)
		}
	}
	segments, err := r.readLedger(ctx)
	if err != nil {
		return r.fail(err)
	}
	if !r.state.Ended {
		if result, decided := r.prepare(ctx, segments); decided {
			return result
		}
		if err := r.record(ctx); err != nil {
			return r.giveUp(ctx, fmt.Errorf("record live stream: %w", err))
		}
	}
	if err := r.publishAllowed(ctx); err != nil {
		return r.fail(fmt.Errorf("publish live segment: %w", err))
	}
	if err := r.publishChat(ctx); err != nil {
		return r.fail(fmt.Errorf("publish live chat: %w", err))
	}
	return r.finish(ctx)
}

// readLedger learns what earlier runs recorded.
func (r *liveRun) readLedger(ctx context.Context) ([]domain.LiveSegment, error) {
	segments, err := r.Segments.ListLiveSegments(ctx, r.Job.ID)
	if err != nil {
		return nil, err
	}
	for _, segment := range segments {
		r.last = max(r.last, segment.Sequence)
		r.owned = r.owned || !segment.UploadedAt.IsZero()
	}
	return segments, nil
}

// prepare identifies the stream, takes over what earlier runs recorded and
// decides whether there is anything to record. decided is true when the result
// is final.
func (r *liveRun) prepare(ctx context.Context, segments []domain.LiveSegment) (result Result, decided bool) {
	over, err := r.identify(ctx)
	if err != nil {
		return r.giveUp(ctx, err), true
	}
	if r.last == 0 {
		if result, found := r.existing(ctx); found {
			return result, true
		}
	}
	if r.options.DryRun {
		r.result.Status = StatusPlanned
		r.result.Metadata = r.metadata
		return r.result, true
	}
	if over && r.cleaned() && r.complete(segments) {
		// An earlier run archived everything and removed its directory, but
		// its outcome was not saved.
		return r.finish(ctx), true
	}
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return r.fail(fmt.Errorf("create live work directory: %w", err)), true
	}
	if err := r.recover(ctx, segments); err != nil {
		return r.giveUp(ctx, fmt.Errorf("recover live segment: %w", err)), true
	}
	return Result{}, false
}

// complete reports that the archived segments hold the whole stream. Without
// a work directory only their length can prove it: the directory may also have
// been lost in the middle of the stream.
func (r *liveRun) complete(segments []domain.LiveSegment) bool {
	var recorded time.Duration
	for _, segment := range segments {
		if segment.UploadedAt.IsZero() {
			return false
		}
		recorded += segment.EndedAt.Sub(segment.StartedAt)
	}
	length := time.Duration(r.info.Duration * float64(time.Second))
	return length > 0 && recorded >= length-liveDurationSlack
}

// existing decides about a stream that is already archived, before this job
// has recorded anything. found is true when there is nothing to record.
func (r *liveRun) existing(ctx context.Context) (result Result, found bool) {
	item, found, err := r.Archive.Find(ctx, r.info)
	if err != nil {
		return r.fail(fmt.Errorf("check live item: %w", err)), true
	}
	if found && (item.HasMedia || !r.options.FillIncomplete) {
		return r.result.skip(item), true
	}
	return Result{}, false
}

// finish reports the completed job and removes its work directory.
func (r *liveRun) finish(ctx context.Context) Result {
	coverage := r.state.Coverage
	r.result.Status = StatusDone
	r.result.ItemURL = itemURL(r.result.Identifier)
	r.result.Metadata = coverage.describe(r.metadata)
	if r.OnEvent != nil {
		r.OnEvent(Event{
			Kind: EventDone, URL: r.result.URL, Identifier: r.result.Identifier,
			Title: r.result.Title, LiveFromStart: coverage.FromStart,
			LiveCoverageSet: coverage.Known, FirstCapturedAt: coverage.FirstCapturedAt,
		})
	}
	if err := r.clean(context.WithoutCancel(ctx)); err != nil {
		r.warn(err)
	}
	return r.result
}

// giveUp ends a run that cannot record. Footage that may be published does not
// depend on the site any more, so it gets one more try. After a bot check the
// queue has to pause the site at once, and a failed segment was just tried.
func (r *liveRun) giveUp(ctx context.Context, err error) Result {
	if ctx.Err() == nil && r.failure == nil && !r.options.DryRun && !errors.Is(err, domain.ErrBotCheck) {
		r.once = true
		if publishErr := r.publishAllowed(ctx); publishErr != nil {
			r.warn(publishErr)
		}
	}
	return r.fail(err)
}

func (r *liveRun) fail(err error) Result {
	result := r.result.fail(err)
	if errors.Is(err, domain.ErrMembersOnly) {
		result.Status = StatusBlocked
	}
	if r.owned && result.Identifier != "" {
		result.ItemURL = itemURL(result.Identifier)
	}
	return result
}

// liveStop marks an error that another try cannot repair.
type liveStop struct{ err error }

func (e *liveStop) Error() string { return e.err.Error() }
func (e *liveStop) Unwrap() error { return e.err }

// retry repeats op with growing pauses until it succeeds, fails for good, runs
// out of tries or time, or ctx ends.
func (r *liveRun) retry(ctx context.Context, step string, op func() error) error {
	tries := r.MaxTries
	switch {
	case r.once:
		tries = 1
	case tries <= 0:
		tries = defaultLiveTries
	}
	delay := liveBackoffBase
	for try := 1; ; try++ {
		began := r.now()
		err := op()
		var final *liveStop
		if err == nil || errors.As(err, &final) || ctx.Err() != nil || try >= tries ||
			r.late(delay+r.now().Sub(began)) {
			return err
		}
		r.warn(fmt.Errorf("%s, try %d of %d: %w", step, try, tries, err))
		if waitErr := r.pause(ctx, delay); waitErr != nil {
			return waitErr
		}
		delay = min(2*delay, liveBackoffMax)
	}
}

// late reports that something that takes next would hold up the recording.
func (r *liveRun) late(next time.Duration) bool {
	return !r.until.IsZero() && r.now().Add(next).After(r.until)
}

func (a *LiveArchiver) pause(ctx context.Context, delay time.Duration) error {
	if a.Wait != nil {
		return a.Wait(ctx, delay)
	}
	return RandomPause(delay, delay)(ctx)
}

func (a *LiveArchiver) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *LiveArchiver) warn(err error) {
	if a.OnWarning != nil {
		a.OnWarning(err)
	}
}

func (a *LiveArchiver) validate() error {
	switch {
	case !filepath.IsLocal(a.Job.ID) || filepath.Base(a.Job.ID) != a.Job.ID || a.Job.ID == ".":
		return errors.New("live job ID is not a directory name")
	case a.Recorder == nil:
		return errors.New("live recorder is nil")
	case a.Resolver == nil:
		return errors.New("live resolver is nil")
	case a.Archive == nil:
		return errors.New("live archive is nil")
	case a.Segments == nil:
		return errors.New("live segment store is nil")
	case a.Items == nil:
		return errors.New("live item factory is nil")
	case a.WorkDir == "":
		return errors.New("live work directory is empty")
	case a.Chat != "" && a.Chat != domain.ChatOff && a.ChatProcessor == nil:
		return errors.New("live chat processor is nil")
	default:
		return nil
	}
}

func (a *LiveArchiver) segmentDuration() time.Duration {
	if a.SegmentDuration > 0 {
		return a.SegmentDuration
	}
	return defaultLiveSegmentDuration
}

func (a *LiveArchiver) emit(kind EventKind, result Result) {
	if a.OnEvent != nil {
		a.OnEvent(Event{
			Kind: kind, URL: result.URL, Identifier: result.Identifier,
			Title: result.Title,
		})
	}
}

var _ ArchiveJobRunner = (*LiveArchiver)(nil)
