package app

import (
	"context"
	"errors"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// streamStartRecheck applies when the site does not tell when a stream
	// starts, or when the stream is late.
	streamStartRecheck = 5 * time.Minute
	streamStartGrace   = 24 * time.Hour
	// streamEndRecheck is the pause while a stream still runs or the site
	// turns it into a video. A Twitch stream alone may last 48 hours.
	streamEndRecheck = 30 * time.Minute
	streamEndGrace   = 72 * time.Hour

	// Error kinds of a job that waits for its stream.
	streamNotStartedKind = "stream_not_started"
	liveNotFinishedKind  = "live_not_finished"
	// Error kinds of a job for a stream with nothing left to record.
	notLiveKind    = "not_live"
	handedOverKind = "live_handed_over"
)

// streamWait says when a job whose stream is not ready runs again and when it
// gives up.
type streamWait struct {
	retryAt  time.Time
	giveUpAt time.Time
	giveUp   string
}

// planStreamWait returns the wait that cause asks for; ok is false for any other
// outcome. The wait counts from the first run that ended this way: job keeps
// that moment in StartedAt while its error kind stays the same. The site has
// answered, so earlier failures no longer count.
func (d *Dispatcher) planStreamWait(job *domain.Job, previousKind string, cause error) (wait streamWait, ok bool) {
	var notStarted *domain.StreamNotStartedError
	isNotStarted := errors.As(cause, &notStarted)
	if !isNotStarted && !errors.Is(cause, ErrLiveNotFinished) {
		return streamWait{}, false
	}
	job.Attempts = 0
	now := d.now()
	if job.ErrorKind != previousKind || job.StartedAt.IsZero() {
		job.StartedAt = now
	}
	if !isNotStarted {
		return streamWait{
			retryAt:  now.Add(streamEndRecheck),
			giveUpAt: job.StartedAt.Add(streamEndGrace),
			giveUp:   "the site did not publish the finished stream within 72 hours",
		}, true
	}
	wait = streamWait{
		retryAt:  now.Add(streamStartRecheck),
		giveUpAt: job.StartedAt.Add(streamStartGrace),
		giveUp:   "the stream did not start within 24 hours of its scheduled time",
	}
	// Without the later of both times, a retry after the limit would be blocked
	// again by its first run.
	if start := notStarted.StartsAt; start.After(job.StartedAt) {
		wait.giveUpAt = start.Add(streamStartGrace)
	}
	if notStarted.StartsAt.After(now) {
		wait.retryAt = notStarted.StartsAt
	}
	return wait, true
}

// requeuedKind returns the error kind of a job that runs again although its run
// did not reach an outcome. leased is the job as it was during that run. When it
// waits for its stream and the run did not get past the first check, it keeps
// the kind of that wait: a network error, a bot check or a server stop tells
// nothing about the stream and must not start the time limit again. A problem of
// the server (serverProblem) does: until it is repaired nobody looks at the
// stream, and the job's message has to name the repair.
func requeuedKind(leased domain.Job, kind string) string {
	waits := leased.ErrorKind == streamNotStartedKind || leased.ErrorKind == liveNotFinishedKind
	if waits && leased.State == domain.JobLeased {
		return leased.ErrorKind
	}
	return kind
}

func (d *Dispatcher) waitForStream(ctx context.Context, job domain.Job, wait streamWait) error {
	if d.now().Before(wait.giveUpAt) {
		return d.deferJob(ctx, job, wait.retryAt)
	}
	job.State = domain.JobBlocked
	job.ErrorMessage = wait.giveUp
	return d.complete(ctx, &job)
}
