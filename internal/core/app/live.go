package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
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

// ErrLiveEndMissed is a warning about a recording that is archived although the
// stream went on after it. Nobody can fetch the rest.
var ErrLiveEndMissed = errors.New("the end of the stream is missing: it ended while this server was not recording")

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
	// Details fetches the info.json, the description and the thumbnail. nil means
	// that the item gets only the recording.
	Details ports.DetailsFetcher
	// Access decides which streams may be recorded, see Archiver.Access.
	Access *access.Guard
	// Private is where a stream goes that is only kept on the server.
	Private ports.PrivateStore
	// Disk keeps the recording within the free-space reserve and the storage
	// cap. nil means no limits.
	Disk *LiveDisk
	// Holds tells whether anything may be sent to archive.org; nil means always. See
	// live_hold.go.
	Holds ports.UploadHolds
	// HandOver creates a job for a video that the site keeps of the stream after
	// all, or finds the one that exists. accepted is false when that job is
	// blocked, because then nobody would archive the stream. nil means that every
	// recording is kept.
	HandOver func(ctx context.Context, address string, began time.Time) (accepted bool, err error)
	// Extras fetches the chat replay of a Twitch broadcast after its recording.
	// nil archives it without one.
	Extras ports.ExtrasFetcher
	// ExtrasTimeout is how long that may take, or a quarter of the recording when
	// that is more; 0 means DefaultExtrasTimeout.
	ExtrasTimeout time.Duration
	// MaxTries is how often a step that fails for a temporary reason (upload,
	// verification, access check) runs before it is given up. 0 means the
	// default, 1 means no repetition.
	MaxTries int
	// Wait pauses between two tries; nil waits for real. Tests replace it.
	Wait func(context.Context, time.Duration) error
	// Now returns the current time; nil means time.Now. Tests replace it.
	Now func() time.Time

	finished *liveRun // see OutcomeStored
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
	// recording is the item in the private folder; nil when the recording is
	// published.
	recording ports.PrivateRecording
	// backlog reports that segments of earlier runs wait in the ledger.
	backlog bool
	// failure is the first segment that could not be taken over.
	failure error
	// until limits the repetitions while something is recorded, see limitTime.
	// It is zero at all other times.
	until time.Time
	// once switches repetitions off.
	once bool
	// refused is the refusal of an upload, after which this run sends no file any
	// more. The recording goes on, and the files wait on the disk.
	refused error
	// held tells that uploads were held at the last look.
	held bool
	// page is the last info.json of the public stream that is not saved yet, and
	// over tells that the stream had ended at the last look. See live_details.go.
	page []byte
	over bool
	// recorded reports that everything is stored where it belongs, see OutcomeStored.
	recorded bool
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
	options.Meta = normalizeMeta(options.Meta)
	if options.Fetch.Route == nil {
		options.Fetch.Route = domain.NewRouteTicket()
	}
	if options.Visit == nil {
		options.Visit = a.Access.Visit(access.Visitor{})
	}
	run := &liveRun{
		LiveArchiver: a, options: options, url: urls[0],
		dir: filepath.Join(a.WorkDir, a.Job.ID), result: Result{URL: urls[0]},
	}
	result := run.archive(ctx)
	if run.recorded {
		a.finished = run
	}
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
	if err := r.useDestination(); err != nil {
		return r.fail(err)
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
		return r.fail(fmt.Errorf("publish live segment: %w", r.keepForLater(ctx, err)))
	}
	if err := r.publishSideFiles(ctx); err != nil {
		return r.fail(fmt.Errorf("publish live chat: %w", r.keepForLater(ctx, err)))
	}
	if err := r.publishDetails(ctx); err != nil {
		return r.fail(fmt.Errorf("publish the description of the stream: %w", r.keepForLater(ctx, err)))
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
	if err := r.noRoomDuringHold(ctx); err != nil {
		return r.fail(err), true
	}
	stateless := r.state.VideoID == "" && (r.last > 0 || len(leftoverSegments(r.dir)) > 0)
	over, err := r.identify(ctx)
	if errors.Is(err, domain.ErrNotLive) && !r.options.DryRun && r.handOverNow(ctx) {
		return r.fail(ErrLiveHandedOver), true
	}
	if err != nil {
		return r.giveUp(ctx, err), true
	}
	if stateless {
		if err := r.findKept(ctx); err != nil {
			return r.fail(err), true
		}
	}
	if err := r.useDestination(); err != nil {
		return r.fail(err), true
	}
	if result, decided := r.nothingToRecord(ctx, over, segments); decided {
		return result, true
	}
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return r.fail(fmt.Errorf("create live work directory: %w", err)), true
	}
	if err := r.recover(ctx, segments); err != nil {
		return r.giveUp(ctx, fmt.Errorf("recover live segment: %w", err)), true
	}
	return Result{}, false
}

// nothingToRecord ends the job of a stream that is archived already, only planned, or
// archived by another job from now on.
func (r *liveRun) nothingToRecord(ctx context.Context, over bool, segments []domain.LiveSegment) (result Result, decided bool) {
	open := r.sendable(ctx) == nil
	if r.last == 0 && open {
		if result, found := r.existing(ctx); found {
			return result, true
		}
	}
	switch {
	case r.options.DryRun:
		r.result.Status = StatusPlanned
		r.result.Metadata = r.metadata
		return r.result, true
	case over && r.cleaned() && r.complete(segments):
		// An earlier run archived everything and removed its directory, but
		// its outcome was not saved.
		return r.finish(ctx), true
	case (open || over && r.last == 0) && r.handOverNow(ctx):
		return r.fail(ErrLiveHandedOver), true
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
	item, found, err := r.find(ctx)
	switch {
	case err != nil:
		return r.fail(fmt.Errorf("check live item: %w", err)), true
	case found && r.recording != nil:
		return r.fail(domain.ErrKeptPrivate), true
	case found && unproven(originOf(r.Items, r.info, r.options), item, r.options):
		return r.fail(uncertain(item)), true
	case found && (item.HasMedia || !r.options.FillIncomplete):
		return r.result.skip(item), true
	}
	return Result{}, false
}

// find asks the archive for the stream by the address that its item carries.
func (r *liveRun) find(ctx context.Context) (domain.ExistingItem, bool, error) {
	return r.Archive.Find(ctx, published(r.Items, r.info, r.options))
}

// finish reports the completed job. Its work directory stays until the outcome is
// stored: it knows that the stream is recorded, which nobody could tell after a
// crash at this moment.
func (r *liveRun) finish(ctx context.Context) Result {
	coverage := r.state.Coverage
	r.result.Status = StatusDone
	r.result.ItemURL = itemURL(r.result.Identifier)
	r.result.Metadata = r.describeItem()
	if r.state.EndMissed {
		r.result.Warnings = append(r.result.Warnings, ErrLiveEndMissed)
	}
	if r.OnEvent != nil {
		r.OnEvent(Event{
			Kind: EventDone, URL: r.result.URL, Identifier: r.result.Identifier,
			Title: r.result.Title, LiveFromStart: coverage.FromStart,
			LiveCoverageSet: coverage.Known, FirstCapturedAt: coverage.FirstCapturedAt,
		})
	}
	if r.recording != nil {
		return r.finishKept(ctx)
	}
	r.recorded = true
	return r.result
}

// OutcomeStored removes the work directory of a finished job. The job store has the
// outcome now, so the job never runs again.
func (a *LiveArchiver) OutcomeStored(ctx context.Context) {
	if a.finished == nil {
		return
	}
	if err := a.finished.clean(ctx); err != nil {
		a.warn(err)
	}
}

// giveUp ends a run that cannot record. Footage that may be published does not
// depend on the site any more, so it gets one more try. After a bot check the
// queue has to pause the site at once, and a failed segment was just tried.
func (r *liveRun) giveUp(ctx context.Context, err error) Result {
	if ctx.Err() == nil && r.failure == nil && !r.options.DryRun && !errors.Is(err, domain.ErrBotCheck) {
		r.once = true
		if errors.Is(err, domain.ErrNeedsSpace) && r.direct() {
			// One uploaded segment makes room to go on. What is not recorded meanwhile
			// is lost, so the others are uploaded while the next run records.
			r.until = r.now().Add(-time.Second)
			defer func() { r.until = time.Time{} }()
		}
		if publishErr := r.publishAllowed(ctx); errors.Is(publishErr, ErrLiveHandedOver) {
			return r.fail(publishErr)
		} else if publishErr != nil {
			r.warn(publishErr)
			if errors.Is(err, domain.ErrNeedsSpace) && holdsBack(r.sendable(ctx)) {
				// Not the stream is at fault, and no upload makes room.
				err = fmt.Errorf("%w: %w", errHeldNoRoom, err)
			}
		}
	}
	return r.fail(err)
}

func (r *liveRun) fail(err error) Result {
	if errors.Is(err, ErrLiveHandedOver) {
		return r.leave()
	}
	result := r.result.fail(err)
	if errors.Is(err, domain.ErrMembersOnly) {
		result.Status = StatusBlocked
	}
	if r.owned && result.Identifier != "" && r.recording == nil {
		result.ItemURL = itemURL(result.Identifier)
	}
	return result
}

// liveStop marks an error that another try cannot repair.
type liveStop struct{ err error }

func (e *liveStop) Error() string { return e.err.Error() }
func (e *liveStop) Unwrap() error { return e.err }

// retry repeats op with growing pauses until it succeeds, fails for good, runs
// out of tries or time, or ctx ends. Refused access keys or a refused collection
// last until the user changes something. A refused upload must not be sent again,
// and an archive that is too busy was already waited for. None of these is a
// reason to end a recording, as a liveStop would be.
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
		if err == nil || errors.As(err, &final) || lasting(err) || ctx.Err() != nil || try >= tries ||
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

// lasting reports an answer of the archive that another try soon would not change,
// or must not be asked for.
func lasting(err error) bool {
	return errors.Is(err, domain.ErrArchiveAccess) || holdsBack(err) ||
		errors.Is(err, domain.ErrArchiveBusy) && !errors.Is(err, domain.ErrLookupBusy)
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
