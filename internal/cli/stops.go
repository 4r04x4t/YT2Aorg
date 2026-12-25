package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/stops"
)

// stops explains why something stands still, in the language of the user.
func (u *ui) stops() stops.Texts {
	return stops.Texts{Bundle: u.bundle, Lang: u.lang, Clock: u.timeLeft}
}

// standsStill reports a job that has a reason to be explained.
func standsStill(job domain.Job, now time.Time) bool {
	if _, waits := app.ArchiveWait(job, now); waits {
		return true
	}
	return job.ErrorKind != "" && !slices.Contains(app.ActiveStates(), job.State) && job.State != domain.JobCancelled
}

// queueStop is what keeps every video from starting: the refusal of a job or an item by
// the spam check, or the job that met a problem of the server.
type queueStop struct {
	spam string
	by   domain.Job
}

// holdOf returns what holds the queue in which job waits. It is only a remark, so an error
// leaves it out.
func (u *ui) holdOf(ctx context.Context, service JobService, job domain.Job) (hold queueStop) {
	if job.State != domain.JobQueued {
		return hold
	}
	if hold.spam = u.spamHold(ctx, service); hold.spam != "" || job.Kind == domain.JobLive || app.OnHold(job) {
		return hold
	}
	// The job that met the problem keeps its place, so it is among the first ones that wait.
	filter := domain.JobFilter{States: []domain.JobState{domain.JobQueued}}
	jobs, err := service.List(ctx, filter, domain.JobPage{Limit: 200, NextFirst: true})
	if err != nil {
		return hold
	}
	if at := slices.IndexFunc(jobs, app.OnHold); at >= 0 {
		hold.by = jobs[at]
	}
	return hold
}

// stopDetail explains a job below its details: the cause, what helps unless the hint
// says it already, and when it goes on. hold is what keeps the whole queue back.
func (u *ui) stopDetail(job domain.Job, hint string, hold queueStop, now time.Time) string {
	var lines []string
	held := hold.spam != "" || hold.by.ID != ""
	explain := func(text app.StopText, do, when bool) {
		lines = append(lines, u.t("stop.line.cause", "text", text.Cause))
		if do {
			lines = append(lines, u.t("stop.line.do", "text", text.Action))
		}
		if when {
			lines = append(lines, u.t("stop.line.when", "text", text.Next))
		}
	}
	if standsStill(job, now) {
		causeOnly := job.ErrorKind == "identifier_taken" || job.ErrorKind == "login_exposed" // what these hints name
		explain(u.stops().Job(job, now), hint == "" || causeOnly, !held)
	}
	switch {
	case hold.spam != "":
		lines = append(lines, u.stops().SpamHold(hold.spam))
	case held:
		explain(u.stops().QueueHold(hold.by, now), true, true)
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n" + sanitizeLines(lines)
}

func sanitizeLines(lines []string) string {
	for i := range lines {
		lines[i] = sanitize(lines[i])
	}
	return strings.Join(lines, "\n")
}

// printListedReasons explains below the list what the codes in its last column mean.
func (u *ui) printListedReasons(w io.Writer, jobs []domain.Job, now time.Time) error {
	texts := u.stops()
	texts.Listed = true
	var lines, told []string
	for _, job := range jobs {
		if !standsStill(job, now) {
			continue
		}
		job.ID = u.t("stop.list.id")
		text := texts.Job(job, now)
		kind := job.ErrorKind
		if slices.Contains(app.ActiveStates(), job.State) {
			kind = app.ArchiveBusyKind
		}
		// A login is for one site, so the same reason can need several of them.
		line := fmt.Sprintf("  %s (%s): %s %s %s", kind, u.state(job.State), text.Cause, stops.Sentence(text.Action), text.Next)
		if !slices.Contains(told, line) {
			told = append(told, line)
			lines = append(lines, sanitize(line))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	_, err := fmt.Fprintln(w, "\n"+u.t("stop.list.head")+"\n"+strings.Join(lines, "\n"))
	return err
}

// spamHold names what holds the whole queue, or is empty. It is only a remark, so an
// error leaves it out.
func (u *ui) spamHold(ctx context.Context, service JobService) string {
	held, err := app.SpamHoldOf(ctx, service)
	if err != nil {
		return ""
	}
	return held
}

// explain fills in the parts of the explanation for other programs.
func (l *outputLine) explain(text app.StopText) {
	l.Cause, l.Action, l.Next = sanitize(text.Cause), sanitize(text.Action), sanitize(text.Next)
}

// resultText explains a video that a run could not archive. job is nil when it has none.
func (o runOutput) resultText(r app.Result, job *domain.Job, now time.Time) app.StopText {
	if job == nil {
		return o.u.stops().WithoutJob(r)
	}
	met := *job
	met.URL, met.ErrorKind = cmp.Or(met.URL, r.URL), app.ErrorKind(r.Err)
	return o.u.stops().InRun(met, now)
}

// siteAsksForPause reports an error whose hint also helps while a job waits.
func siteAsksForPause(err error) bool { return errors.Is(err, domain.ErrBotCheck) }

// endText explains the end of a run of the queue that leaves videos.
func (o runOutput) endText(rep app.QueueReport, reason string, now time.Time) app.StopText {
	texts, next := o.u.stops(), rep.Left.Next
	next.State, next.ErrorKind = domain.JobQueued, reason
	again := o.u.t("stop.when.command")
	switch rep.End {
	case app.QueueWaits:
		text := app.StopText{Cause: o.u.t("stop.end.waits.cause"), Action: o.u.t("stop.run.default")}
		if reason != "" {
			text = texts.InRun(next, now)
		}
		text.Next = again
		pause := rep.Left.NextAt.Sub(now)
		if pause > 0 && reason != "live_not_finished" && reason != "stream_not_started" { // nobody knows when these are over
			text.Next = o.u.t("stop.when.command_in", "time", o.lengthText(pause))
		}
		return text
	case app.QueueHeld:
		if reason == app.ArchiveSpamKind {
			next.ID, next.State = rep.Held, domain.JobBlocked
		}
		return texts.InRun(next, now)
	case app.QueueRefused:
		return texts.InRun(next, now)
	case app.QueueStopped:
		return app.StopText{Cause: o.u.t("stop.end.stopped.cause"), Action: o.u.t("stop.run.cancelled"), Next: again}
	case app.QueueTakenOver:
		return app.StopText{Cause: o.u.t("stop.end.taken_over.cause"), Action: o.u.t("stop.end.taken_over.do"), Next: o.u.t("stop.when.step_never")}
	case app.QueueFinished:
	}
	switch {
	case rep.HasFailures():
		return app.StopText{Next: o.u.t("stop.when.run_stopped")}
	case rep.Left.NeedSession > 0:
		return app.StopText{Next: o.u.t("stop.when.run_login")}
	}
	return app.StopText{}
}

// blockOf returns the result whose error kept a run from trying its other videos, or would
// do so in the next run: a problem that no other video escapes. blocked is false when there
// is none.
func blockOf(rep app.Report) (block app.Result, blocked bool) {
	at := slices.IndexFunc(rep.Results, func(r app.Result) bool { return errors.Is(r.Err, app.ErrNotAttempted) })
	met := slices.IndexFunc(rep.Results, func(r app.Result) bool {
		return r.Status == app.StatusBlocked && !errors.Is(r.Err, app.ErrNotAttempted) && blocksAll(r.Err) &&
			(at < 0 || app.ErrorKind(r.Err) == app.ErrorKind(rep.Results[at].Err))
	})
	switch {
	case met >= 0: // it knows the site and the item
		return rep.Results[met], true
	case at >= 0:
		return rep.Results[at], true
	}
	return app.Result{}, false
}

func blocksAll(err error) bool {
	return slices.ContainsFunc([]error{
		domain.ErrBotCheck, domain.ErrDiskFull, domain.ErrArchiveSpam, domain.ErrArchiveKeys, domain.ErrArchiveAccess,
		domain.ErrCookiesFile, domain.ErrDataCap,
	}, func(cause error) bool { return errors.Is(err, cause) })
}

// archiveEnd is the last line of `yt2aorg archive` for other programs. A run without a
// queue has nothing that waits, so it says what the videos that are left need.
func (o runOutput) archiveEnd(rep app.Report) outputLine {
	line := outputLine{Type: lineEnd, Status: string(app.QueueFinished), Counts: countResults(rep), Text: o.u.t("cli.run.end.finished")}
	left := 0
	for _, r := range rep.Results {
		if errors.Is(r.Err, app.ErrNotAttempted) {
			left++
		}
	}
	line.Left = left
	met, blocked := blockOf(rep)
	if !blocked {
		if rep.HasFailures() {
			line.Next = o.u.t("stop.when.command")
			line.Text = o.u.t("stop.end.problems", "count", strconv.Itoa(rep.Count(app.StatusBlocked)+rep.Count(app.StatusFailed)))
		}
		return line
	}
	block := met.Err
	line.Reason = app.ErrorKind(block)
	line.Status = string(app.QueueHeld)
	switch {
	case errors.Is(block, domain.ErrBotCheck), errors.Is(block, domain.ErrDataCap):
		line.Status = string(app.QueueWaits)
	case errors.Is(block, domain.ErrArchiveAccess) && !errors.Is(block, domain.ErrArchiveKeys): // the keys wrap it
		line.Status = string(app.QueueRefused)
	}
	line.explain(o.u.stops().WithoutJob(met))
	line.Text = strings.Join([]string{line.Cause, stops.Sentence(line.Action), line.Next, o.u.t("stop.end.left", "count", strconv.Itoa(left))}, " ")
	return line
}

// printLeft ends the report of `yt2aorg archive` when videos are left, because this
// command has no queue that tries them again.
func (u *ui) printLeft(w io.Writer, rep app.Report) {
	if block, blocked := blockOf(rep); blocked {
		_, _ = fmt.Fprintln(w, "\n"+sanitize(u.stops().WithoutJob(block).Next))
		return
	}
	for _, r := range rep.Results {
		if (r.Status == app.StatusBlocked || r.Status == app.StatusFailed) && u.stops().Plain(r) {
			_, _ = fmt.Fprintln(w, "\n"+u.t("stop.when.command"))
			return
		}
	}
}

// printWhen says when a video can be tried again if more is known about that than the last
// line of the report says.
func (u *ui) printWhen(w io.Writer, r app.Result) {
	if (r.Status == app.StatusBlocked || r.Status == app.StatusFailed) && !blocksAll(r.Err) && !u.stops().Plain(r) {
		_, _ = fmt.Fprintln(w, "           "+u.t("stop.line.when", "text", sanitize(u.stops().WithoutJob(r).Next)))
	}
}

// printCause adds the cause in plain words to a result whose line holds only the
// technical message, and what helps when there is no hint for it.
func (u *ui) printCause(w io.Writer, r app.Result, hinted bool) {
	if r.Err == nil || r.Status == app.StatusDone || r.Status == app.StatusPlanned || errors.Is(r.Err, domain.ErrAlreadyArchived) {
		return
	}
	kind := app.ErrorKind(r.Err)
	text := u.stops().WithoutJob(r)
	if kind == "unknown" && r.Status == app.StatusSkipped {
		return // the line says why
	}
	const indent = "           "
	if kind != "unknown" && u.reasonText(r.Err) == r.Err.Error() {
		_, _ = fmt.Fprintln(w, indent+u.t("stop.line.cause", "text", text.Cause))
	}
	if !hinted && r.Status != app.StatusSkipped {
		_, _ = fmt.Fprintln(w, indent+u.t("stop.line.do", "text", sanitize(text.Action)))
	}
}

// waitCause says why the next job of a queue has to wait, for the kinds whose texts do
// not say it themselves. It ends with a space, or is empty.
func (o runOutput) waitCause(job domain.Job) string {
	switch job.ErrorKind {
	case "", "bot_check", "live_not_finished", "stream_not_started":
		return ""
	}
	return o.u.stops().Cause(app.ProblemOf(job)) + " "
}

// backupFailed tells that the copy of the queue could not be written.
func (o runOutput) backupFailed(err error) {
	o.print(outputLine{Type: lineNote, Reason: "backup_failed", Text: o.u.t("stop.backup", "error", sanitize(err.Error()))})
}

// runFailure is a technical problem that has ended a run, in the language of the user.
type runFailure struct {
	error
	text string
}

func (e *runFailure) Unwrap() error { return e.error }

// failed explains a technical problem that has ended a run, also as the last line for
// other programs.
func (o runOutput) failed(err error) error {
	if errors.Is(err, errIncomplete) || errors.Is(err, context.Canceled) {
		return err
	}
	message := sanitize(err.Error())
	text := o.u.t("stop.run_failed", "error", message)
	if o.json {
		line := outputLine{Type: lineEnd, Status: "failed", Reason: cmp.Or(app.ErrorKind(err), "unknown"), Detail: message, Text: text}
		line.explain(o.u.stops().WithoutJob(app.Result{Status: app.StatusFailed, Err: err}))
		o.print(line)
	}
	return &runFailure{error: err, text: text}
}
