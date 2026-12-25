package stops

import (
	"cmp"
	"errors"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// InRun explains job to whoever reads the output of `yt2aorg jobs run`. That command ends,
// so it promises nothing for the time after that, unlike Job.
func (t Texts) InRun(job domain.Job, now time.Time) app.StopText {
	key := app.ProblemOf(job)
	text := app.StopText{Cause: t.Cause(key), Action: t.Action(key, job), Next: t.nextInRun(job, now)}
	if job.State == domain.JobQueued {
		// Without a text of its own, the default says the same as that of a waiting job.
		text.Action = t.first(job, "stop.run."+key)
		if text.Action == "" {
			text.Action = t.waitAction(key, job)
		}
		if text.Action == t.text("stop.wait.default", nil) {
			text.Action = t.text("stop.run.default", nil)
		}
	}
	return text
}

func (t Texts) nextInRun(job domain.Job, now time.Time) string {
	switch job.State {
	case domain.JobQueued:
		switch {
		case app.OnHold(job), job.ErrorKind == "archive_access":
			return t.when("command", nil)
		case !job.NotBefore.After(now):
			return t.when("run_turn", nil)
		}
		return t.when("run_at", map[string]string{"time": t.clock(job.NotBefore)})
	case domain.JobNeedsSession:
		return t.when("run_login", nil)
	case domain.JobBlocked, domain.JobFailed:
		return Sentence(t.Next(job, now)) + " " + t.when("run_after", nil)
	}
	return t.Next(job, now)
}

// WithoutJob explains a result of `yt2aorg archive`, or of a link that got no job. There is
// no job to retry, to cancel or to move.
func (t Texts) WithoutJob(r app.Result) app.StopText {
	job := domain.Job{URL: r.URL, ErrorKind: app.ErrorKind(r.Err)}
	key := app.ProblemOf(job)
	return app.StopText{Cause: t.Cause(key), Action: t.first(job, "stop.archive."+key, "stop."+key+".do"), Next: t.nextWithoutJob(r)}
}

func (t Texts) nextWithoutJob(r app.Result) string {
	id := r.Identifier
	if errors.Is(r.Err, app.ErrNotAttempted) {
		id = "" // that of another video was refused
	}
	refused := map[string]string{"id": cmp.Or(id, t.text("stop.item", nil))}
	at, known := app.EarliestTry(r.Err)
	switch {
	case errors.Is(r.Err, domain.ErrArchiveSpam):
		return t.when("archive_spam", refused)
	case r.Status == app.StatusSkipped:
		return t.when("over", nil)
	case errors.Is(r.Err, domain.ErrArchiveRefused):
		return t.when("archive_refused", refused)
	case known && errors.As(r.Err, new(*domain.StreamNotStartedError)):
		return t.when("command_stream", map[string]string{"time": t.clock(at)})
	case known:
		return t.when("command_at", map[string]string{"time": t.clock(at)})
	case errors.Is(r.Err, domain.ErrBotCheck):
		return t.when("command_in", map[string]string{"time": "2 h"})
	}
	return t.when("command", nil)
}

// Sentence ends text with a full stop, also one that ends with a command.
func Sentence(text string) string {
	if strings.HasSuffix(text, ".") {
		return text
	}
	return text + "."
}

// Plain reports that WithoutJob knows no more about the time than that the same command has
// to be run again.
func (t Texts) Plain(r app.Result) bool { return t.nextWithoutJob(r) == t.when("command", nil) }

// QueueHold explains to a job that waits behind the problem of the server which held met.
func (t Texts) QueueHold(held domain.Job, now time.Time) app.StopText {
	text := t.Job(held, now)
	text.Cause = t.text("stop.hold.queue", map[string]string{"id": held.ID, "cause": text.Cause})
	return text
}
