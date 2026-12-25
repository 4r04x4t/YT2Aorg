package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// Which footage may be published (PLAN.md D22, ADR-0007)
//
// Footage that was public while it was captured is published, also when the
// creator restricts or deletes the video afterwards. The site is asked before
// the recording starts and again whenever a segment is delivered. What counts
// is when footage was captured, not when it was delivered: segments wait in
// the recorder while an earlier one is uploaded. The site can say:
//
//  1. The stream is public, which means open by the rule of ADR-0017.
//     Everything captured before the question may be published, now or
//     whenever the archive works again.
//  2. The stream runs, but not for everybody. The recording stops, and nothing
//     more is published until the site says "public" again.
//  3. The stream is refused, and nobody can tell whether it still runs
//     (deleted, private, members only), or it is over.
//     - Captured before the last "public": as rule 1.
//     - Captured after the first refusal: the stream went on without the
//     public, as rule 2.
//     - Captured between them: the segment is held back until the recording
//     ends, as it is when the site gives no answer. It is published, with the
//     chat, when nothing was captured after the refusal and the stream is
//     over: the recorder says so, or the site refuses the recorder as well and
//     still does so some minutes later.
//
// The times are saved, so the same rules hold after a restart. A run that finds
// the stream refused records nothing new; it only takes over the files that
// the earlier run left.
//
// The site can be asked only between segments. What was held back may
// therefore end with footage that was captured after the stream was closed to
// the public: at most what was captured since the last "public", which is one
// segment unless an upload took longer than that.

// liveCloseLag is how long a recorder may need to notice the end of a stream
// and to close its last segment.
const liveCloseLag = 10 * time.Minute

// errLiveUndecided holds a segment back until the stream's end is known.
var errLiveUndecided = errors.New("nobody can tell yet whether the stream was still public; the segment waits for the end of the recording")

// errTwitchBusy means that Twitch wanted no question just now. A stream that it does
// not keep is lost while nobody records it, so it is asked again soon, and the site
// does not rest as it does after a bot check.
var errTwitchBusy = errors.New("the site wanted no more questions for a moment")

// liveAnswer is what the site says about a stream.
type liveAnswer struct {
	info domain.Info
	// at is when the site was asked.
	at time.Time
	// refusal is why the stream is not open to the public, nil when it is.
	refusal error
	// over means that the stream has ended or its video is gone.
	over bool
	// unclear means that the refusal does not tell whether the stream runs.
	unclear bool
}

// running reports that the stream goes on, but not for everybody.
func (a liveAnswer) running() bool { return a.refusal != nil && !a.over && !a.unclear }

// ask probes the stream. An error means that the site gave no answer.
func (r *liveRun) ask(ctx context.Context) (liveAnswer, error) {
	at := r.now().UTC()
	found, err := r.options.Visit.Look(ctx, r.address(), r.options.Fetch, r.Resolver.Probe)
	info := found.Info
	switch {
	case info.ID != "":
		r.options.Fetch = found.Fetch
	case errors.Is(err, domain.ErrBotCheck) && r.direct():
		return liveAnswer{}, fmt.Errorf("check live access: %w: %v", errTwitchBusy, err)
	case errors.Is(err, domain.ErrBotCheck):
		// Every further question makes it worse; the queue pauses the site.
		return liveAnswer{}, &liveStop{fmt.Errorf("check live access: %w", err)}
	case errors.Is(err, domain.ErrUnavailable), errors.Is(err, domain.ErrNotLive):
		return liveAnswer{at: at, refusal: err, over: true}, nil
	case refusesStream(err):
		return liveAnswer{at: at, refusal: err, unclear: true}, nil
	default:
		return liveAnswer{}, fmt.Errorf("check live access: %w", err)
	}
	if r.info.ID != "" && (info.ID != r.info.ID || info.Extractor != r.info.Extractor) {
		return liveAnswer{}, &liveStop{fmt.Errorf("%w: live metadata identity changed", domain.ErrAccessUnverified)}
	}
	refusal := r.refusal(info, found.Decision, err)
	if refusal == nil && len(info.Raw) <= maxLivePage {
		r.page = info.Raw
	}
	r.over = streamOver(info.LiveStatus)
	return liveAnswer{info: info, at: at, refusal: refusal, over: r.over}, nil
}

// identify asks for the stream at the start of a run. A stream that is no
// longer served is accepted only when an earlier run recorded it while it was
// public. over reports that the stream has ended.
func (r *liveRun) identify(ctx context.Context) (over bool, err error) {
	answer, err := r.ask(ctx)
	if errors.Is(err, errTwitchBusy) {
		if waitErr := r.pause(ctx, liveBackoffBase); waitErr != nil {
			return false, waitErr
		}
		err = r.retry(ctx, "check access to the live stream", func() (err error) {
			answer, err = r.ask(ctx)
			return err
		})
	}
	switch {
	case err != nil:
		return false, err
	case answer.refusal == nil:
		if err := checkName(r.Items, answer.info); err != nil {
			return false, err
		}
		r.describe(answer.info)
		r.state.opened(answer.at, r.state.PublicThrough)
	case answer.running(), r.state.PublicAt.IsZero(), r.state.Closed, r.needsSession(answer.refusal):
		return false, answer.refusal
	default:
		r.gone = answer.refusal
		r.state.refused(answer.at)
	}
	return answer.over, nil
}

// direct reports a Twitch stream of which Twitch keeps nothing.
func (r *liveRun) direct() bool { return twitch.IsStream(r.stream()) }

// needsSession reports an age check although the job has a session. Then the
// session has expired, and the recording can go on with a new one.
func (r *liveRun) needsSession(refusal error) bool {
	return errors.Is(refusal, domain.ErrAgeRestricted) &&
		(r.options.Fetch.CookiesFile != "" || !r.options.Fetch.Session.IsZero())
}

// judge asks the site about a segment and applies the rules above. written is
// when its file was last written. nil means that the segment and all before it
// may be published, errLiveUndecided that they have to wait.
func (r *liveRun) judge(ctx context.Context, segment domain.LiveSegment, written time.Time) error {
	if segment.Sequence <= r.state.PublicThrough {
		return nil
	}
	if r.gone != nil {
		left, isLeftover := r.leftovers[segment.Name]
		if !isLeftover {
			return closedToPublic(r.gone)
		}
		return r.weigh(ctx, liveAnswer{refusal: r.gone, over: true, at: r.state.RefusedAt}, segment, left)
	}
	var answer liveAnswer
	err := r.retry(ctx, fmt.Sprintf("check access to live segment %d", segment.Sequence), func() (err error) {
		answer, err = r.ask(ctx)
		return err
	})
	var final *liveStop
	switch {
	case err == nil:
		return r.weigh(ctx, answer, segment, written)
	case errors.As(err, &final), ctx.Err() != nil, r.state.capturedAfterRefusal(segment, written):
		return err
	}
	r.state.JudgedThrough = max(r.state.JudgedThrough, segment.Sequence)
	return errors.Join(fmt.Errorf("%w: %w", errLiveUndecided, err), r.saveState())
}

// weigh applies one answer of the site to a segment.
func (r *liveRun) weigh(ctx context.Context, answer liveAnswer, segment domain.LiveSegment, written time.Time) error {
	r.state.JudgedThrough = max(r.state.JudgedThrough, segment.Sequence)
	if answer.refusal == nil {
		r.state.opened(answer.at, segment.Sequence)
		return r.retry(ctx, "save live state", r.saveState)
	}
	proved := !answer.running() && !written.After(r.state.PublicAt)
	if proved {
		r.state.PublicThrough = segment.Sequence
	}
	r.state.refused(answer.at)
	r.state.Closed = !proved && (answer.running() || r.state.capturedAfterRefusal(segment, written))
	saveErr := r.retry(ctx, "save live state", r.saveState)
	switch {
	case proved:
		return saveErr
	case r.state.Closed:
		return errors.Join(closedToPublic(answer.refusal), saveErr)
	default:
		return errors.Join(fmt.Errorf("%w: %w", errLiveUndecided, answer.refusal), saveErr)
	}
}

// opened notes that the site served the stream to the public at that time.
// Everything up to the given segment was captured before.
func (s *liveState) opened(at time.Time, through int) {
	s.PublicAt, s.RefusedAt, s.Closed = at, time.Time{}, false
	s.PublicThrough = max(s.PublicThrough, through)
}

// refused notes when the site began to refuse the stream.
func (s *liveState) refused(at time.Time) {
	if s.RefusedAt.IsZero() {
		s.RefusedAt = at
	}
}

// capturedAfterRefusal reports that the end of a segment was captured after the
// site had refused the stream. A file is closed some time after its last
// footage was captured, so the time of the broadcast counts when it is only a
// little earlier. A recording that lags behind the broadcast, for example one
// that began late, is captured when it is written.
func (s *liveState) capturedAfterRefusal(segment domain.LiveSegment, written time.Time) bool {
	captured := written
	if lag := written.Sub(segment.EndedAt); lag > 0 && lag <= liveCloseLag {
		captured = segment.EndedAt
	}
	return !s.RefusedAt.IsZero() && captured.After(s.RefusedAt)
}

func closedToPublic(refusal error) error {
	return &liveStop{fmt.Errorf("live access changed: %w", refusal)}
}

// writtenAt returns when the file was last written, or now when that cannot be
// told or lies in the future.
func (r *liveRun) writtenAt(path string) time.Time {
	now := r.now()
	info, err := os.Stat(path)
	if err != nil || info.ModTime().After(now) {
		return now
	}
	return info.ModTime()
}

// streamOver reports that the site lists a stream as ended.
func streamOver(liveStatus string) bool {
	switch liveStatus {
	case "was_live", "post_live", "not_live":
		return true
	default:
		return false
	}
}
