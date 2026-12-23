package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// liveGoneCheck is the pause before the site is asked again whether a
	// stream is really gone.
	liveGoneCheck = 5 * time.Minute
	// liveHandOverPoll is how often a run that records nothing new looks
	// whether the recorder still has something to hand over.
	liveHandOverPoll = 250 * time.Millisecond
)

// errLiveHandedOver stops a recorder that was only called for the files of an
// earlier run.
var errLiveHandedOver = errors.New("everything an earlier run recorded is handed over")

// recover judges the segments of earlier runs that were not judged then and
// moves all waiting ones out of the recorder's directory: the recorder must
// not deliver them again. They are uploaded while it already records.
func (r *liveRun) recover(ctx context.Context, segments []domain.LiveSegment) error {
	if err := r.saveState(); err != nil {
		return err
	}
	for _, segment := range segments {
		if segment.UploadedAt.IsZero() && segment.Sequence > r.state.PublicThrough && r.gone == nil {
			if err := r.judgeAgain(ctx, segments[len(segments)-1]); err != nil {
				return err
			}
			break
		}
	}
	for _, segment := range segments {
		if segment.UploadedAt.IsZero() {
			if err := r.takeOver(ctx, segment); err != nil {
				return err
			}
		}
	}
	return nil
}

// takeOver prepares one waiting segment of an earlier run for its upload.
func (r *liveRun) takeOver(ctx context.Context, segment domain.LiveSegment) error {
	path, info, err := r.locate(segment)
	if err != nil {
		return nil // publishAllowed reports a missing file
	}
	segment.Path, r.backlog = path, true
	if r.gone != nil && segment.Sequence > max(r.state.PublicThrough, r.state.JudgedThrough) {
		err := r.weigh(ctx, liveAnswer{refusal: r.gone, over: true, at: r.state.RefusedAt}, segment, info.ModTime())
		if err != nil && !errors.Is(err, errLiveUndecided) {
			return err
		}
	}
	if filepath.Dir(path) != r.absoluteDir() {
		return nil
	}
	return r.hold(ctx, segment)
}

// judgeAgain asks about the segments of earlier runs right before they are
// published; last is the latest of them.
func (r *liveRun) judgeAgain(ctx context.Context, last domain.LiveSegment) error {
	written := r.now()
	if _, info, err := r.locate(last); err == nil {
		written = info.ModTime()
	}
	return r.judge(ctx, last, written)
}

// record runs the recorder until the stream is over and remembers that it is,
// so that a later failure never records the stream a second time.
func (r *liveRun) record(ctx context.Context) error {
	request := ports.LiveRecordRequest{
		JobID: r.Job.ID, ID: r.info.ID, URL: r.address(), Info: r.info, Dir: r.dir,
		Fetch: r.options.Fetch, SegmentDuration: r.segmentDuration(),
		// Waiting segments keep their numbers; new ones follow them.
		ResumeSequence: r.last + 1, Chat: r.Chat,
	}
	var claim *liveClaim
	if r.gone != nil {
		// Without a session the site gives the recorder nothing that is not
		// open to everybody.
		request.Fetch.CookiesFile = ""
		r.leftovers = leftoverSegments(r.dir)
	} else {
		var err error
		if claim, err = r.Disk.claim(ctx, r.dir, r.info, r.segmentDuration()); err != nil {
			return err
		}
	}
	defer claim.release()
	fresh := r.last == 0
	r.emit(EventDownloading, r.result)
	recordCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	watched, handedOver := claim.watch(recordCtx, stop), r.handOver(recordCtx, stop)
	backlogDone := r.publishBacklog(ctx, stop)
	recorded, err := r.Recorder.Record(recordCtx, request, func(ctx context.Context, segment domain.LiveSegment) error {
		err := r.onSegment(ctx, segment)
		if err == nil && r.gone != nil && !r.leftoversRemain() {
			stop(errLiveHandedOver)
		}
		return err
	})
	cause := context.Cause(recordCtx)
	stop(nil)
	<-watched
	<-handedOver
	backlogDone(err == nil && recorded.Ended)

	r.mu.Lock()
	defer r.mu.Unlock()
	refusal, err := r.outcome(recorded, err, cause)
	if err != nil {
		return err
	}
	if refusal != nil {
		if err := r.conclude(ctx, refusal); err != nil {
			return err
		}
		recorded.Files = r.sideFiles(recorded.Files)
	}
	return r.recordedAll(recorded, fresh)
}

// publishBacklog uploads what earlier runs left while the recorder already
// works: footage that is not recorded now may be lost. onSegment waits for it,
// which keeps the segments in order. The returned function returns when no
// upload runs any more; it stops a running one unless finish is true.
func (r *liveRun) publishBacklog(ctx context.Context, stop context.CancelCauseFunc) func(finish bool) {
	if !r.backlog {
		return func(bool) {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	r.mu.Lock()
	go func() {
		defer close(done)
		defer r.mu.Unlock()
		defer r.limitTime()()
		err := r.publishAllowed(ctx)
		var final *liveStop
		switch {
		case err == nil || ctx.Err() != nil:
		case errors.As(err, &final):
			r.failure = err
			stop(err)
		default:
			r.warn(fmt.Errorf("segments of an earlier run wait on disk: %w", err))
		}
	}()
	return func(finish bool) {
		if !finish {
			cancel()
		}
		<-done
		cancel()
	}
}

// limitTime bounds the repetitions until the returned function is called. The
// next segment is closed after one segment length. Whatever takes longer must
// wait, or the recording falls behind the stream.
func (r *liveRun) limitTime() func() {
	r.until = r.now().Add(r.segmentDuration())
	return func() { r.until = time.Time{} }
}

// outcome tells how a recording ended: with an error, because the site refuses
// the stream, or, when both are nil, with the end of the stream. The recorder's
// own error comes late: when a segment could not be published or the disk is
// full, it only describes processes that were stopped for that reason.
func (r *liveRun) outcome(recorded ports.LiveRecordResult, err, cause error) (refusal, failure error) {
	switch {
	case r.failure != nil:
		return nil, r.failure
	case err == nil && recorded.Ended:
		return nil, nil
	case errors.Is(cause, domain.ErrNeedsSpace):
		return nil, cause
	case errors.Is(cause, errLiveHandedOver):
		return r.gone, nil
	case refusesStream(err) && !r.needsSession(err):
		return err, nil
	case err != nil:
		return nil, err
	default:
		return nil, ErrLiveInterrupted
	}
}

// refusesStream reports that the site does not serve the stream to us, which
// does not tell whether it still runs.
func refusesStream(err error) bool {
	return errors.Is(err, domain.ErrUnavailable) || errors.Is(err, domain.ErrMembersOnly) ||
		errors.Is(err, domain.ErrAgeRestricted)
}

// conclude decides whether a recording is over that the site has ended by
// refusing the stream. It is when everything was handed over, nothing was
// captured after the refusal, and the site still refuses after a while.
func (r *liveRun) conclude(ctx context.Context, refusal error) error {
	if r.last == 0 || r.state.PublicAt.IsZero() || r.state.Closed || len(leftoverSegments(r.dir)) > 0 {
		return refusal
	}
	r.warn(fmt.Errorf("the site no longer serves the live stream; it is asked again in %s: %w", liveGoneCheck, refusal))
	if err := r.pause(ctx, liveGoneCheck); err != nil {
		return err
	}
	var answer liveAnswer
	err := r.retry(ctx, "check access to the live stream", func() (err error) {
		answer, err = r.ask(ctx)
		return err
	})
	switch {
	case err != nil:
		return err
	case answer.refusal == nil:
		r.state.opened(answer.at, r.last)
		return errors.Join(fmt.Errorf("%w: %v", ErrLiveInterrupted, refusal), r.saveState())
	case r.needsSession(answer.refusal):
		return answer.refusal
	case answer.running():
		r.state.Closed = true
		return errors.Join(closedToPublic(answer.refusal), r.saveState())
	}
	r.warn(fmt.Errorf("live recording ends here, because the site no longer serves the stream: %w", answer.refusal))
	return nil
}

// recordedAll remembers that the whole stream is recorded.
func (r *liveRun) recordedAll(recorded ports.LiveRecordResult, fresh bool) error {
	if r.last == 0 {
		return errLiveEmpty
	}
	r.state.Coverage.add(fresh, recorded.CoverageKnown, recorded.LiveFromStart, recorded.FirstCapturedAt)
	if err := r.keepFiles(recorded.Files); err != nil {
		return err
	}
	r.state.Ended = true
	if err := r.saveState(); err != nil {
		r.warn(err)
	}
	return nil
}

// sideFiles returns the files of a recording that the site has ended. The
// recorder returns none with an error, but the chat it captured is in its
// directory.
func (r *liveRun) sideFiles(files []domain.File) []domain.File {
	if len(files) > 0 || r.Chat == "" || r.Chat == domain.ChatOff {
		return files
	}
	name := r.info.ID + ".live_chat.json"
	path := filepath.Join(r.dir, name)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil
	}
	return []domain.File{{Name: name, Path: path, Size: info.Size()}}
}

// handOver stops the recorder as soon as it has delivered or dropped every
// file an earlier run left, so that it records nothing new. The recorder
// delivers them before it records an ended stream any further. The returned
// channel closes when nobody looks any more; at once in an ordinary run.
func (r *liveRun) handOver(ctx context.Context, stop context.CancelCauseFunc) <-chan struct{} {
	done := make(chan struct{})
	if r.gone == nil {
		close(done)
		return done
	}
	go func() {
		defer close(done)
		ticker := time.NewTicker(liveHandOverPoll)
		defer ticker.Stop()
		for r.leftoversRemain() {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
		stop(errLiveHandedOver)
	}()
	return done
}

func (r *liveRun) leftoversRemain() bool {
	for name := range r.leftovers {
		if fileExists(filepath.Join(r.dir, name)) {
			return true
		}
	}
	return false
}

// leftoverSegments returns the segment files in dir that the recorder has not
// delivered yet, with the time they were last written.
func leftoverSegments(dir string) map[string]time.Time {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	found := map[string]time.Time{}
	for _, entry := range entries {
		info, err := entry.Info()
		if err == nil && info.Mode().IsRegular() && info.Size() > 0 && filepath.Ext(entry.Name()) == ".mkv" {
			found[entry.Name()] = info.ModTime()
		}
	}
	return found
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return path != "" && !errors.Is(err, fs.ErrNotExist)
}
