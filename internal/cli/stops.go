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
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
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

// stopDetail explains a job below its details: the cause, what helps unless the hint
// says it already, and when it goes on. spam names what holds the whole queue.
func (u *ui) stopDetail(job domain.Job, hint, spam string, now time.Time) string {
	var lines []string
	if standsStill(job, now) {
		text := u.stops().Job(job, now)
		lines = append(lines, u.t("stop.line.cause", "text", text.Cause))
		if hint == "" || job.ErrorKind == "identifier_taken" || job.ErrorKind == "login_exposed" { // these name only the cause
			lines = append(lines, u.t("stop.line.do", "text", text.Action))
		}
		if spam == "" || job.State != domain.JobQueued {
			lines = append(lines, u.t("stop.line.when", "text", text.Next))
		}
	}
	if spam != "" && job.State == domain.JobQueued {
		lines = append(lines, u.stops().SpamHold(spam))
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
	texts.Clock = func(time.Time) string { return u.t("stop.list.time") }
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
		line := fmt.Sprintf("  %s (%s): %s %s %s", kind, u.state(job.State), text.Cause, sentence(text.Action), text.Next)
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

// sentence ends text with a full stop, also one that ends with a command.
func sentence(text string) string {
	if strings.HasSuffix(text, ".") {
		return text
	}
	return text + "."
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

// stopFields fills in the parts of the explanation for other programs.
func (l *outputLine) stopFields(texts stops.Texts, job domain.Job, next string) {
	key := app.ProblemOf(job)
	l.Cause, l.Action, l.Next = sanitize(texts.Cause(key)), sanitize(texts.Action(key, job)), sanitize(next)
}

// resultNext says when a video goes on that a run could not archive.
func (o runOutput) resultNext(r app.Result, job *domain.Job, now time.Time) string {
	switch {
	case job != nil:
		return o.u.stops().Next(*job, now)
	case r.Status == app.StatusSkipped:
		return o.u.t("stop.when.over")
	case errors.Is(r.Err, domain.ErrArchiveSpam):
		return o.u.t("stop.when.step_never")
	}
	return o.u.t("stop.when.command")
}

// blockOf returns the error that kept a run from trying its other videos, or would do so
// in the next run: a problem that no other video escapes.
func blockOf(rep app.Report) error {
	for _, r := range rep.Results {
		if errors.Is(r.Err, app.ErrNotAttempted) {
			return r.Err
		}
	}
	for _, r := range rep.Results {
		if r.Status == app.StatusBlocked && blocksAll(r.Err) {
			return r.Err
		}
	}
	return nil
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
	block := blockOf(rep)
	if block == nil {
		if rep.HasFailures() {
			line.Next = o.u.t("stop.when.command")
			line.Text = o.u.t("stop.end.problems", "count", strconv.Itoa(rep.Count(app.StatusBlocked)+rep.Count(app.StatusFailed)))
		}
		return line
	}
	line.Reason = app.ErrorKind(block)
	line.Status = string(app.QueueHeld)
	switch {
	case errors.Is(block, domain.ErrBotCheck), errors.Is(block, domain.ErrDataCap):
		line.Status = string(app.QueueWaits)
	case errors.Is(block, domain.ErrArchiveAccess) && !errors.Is(block, domain.ErrArchiveKeys): // the keys wrap it
		line.Status = string(app.QueueRefused)
	}
	line.stopFields(o.u.stops(), domain.Job{ErrorKind: line.Reason}, o.u.blockNext(block))
	line.Text = strings.Join([]string{line.Cause, sentence(line.Action), line.Next, o.u.t("stop.end.left", "count", strconv.Itoa(left))}, " ")
	return line
}

// blockNext says when a run can go on that a block has ended.
func (u *ui) blockNext(block error) string {
	switch at, known := app.DataCapResets(block); {
	case known:
		return u.t("stop.when.command_at", "time", u.timeLeft(at))
	case errors.Is(block, domain.ErrArchiveSpam):
		return u.t("stop.when.step_never")
	case errors.Is(block, domain.ErrBotCheck):
		return u.t("stop.when.command_in", "time", "2 h")
	}
	return u.t("stop.when.command")
}

// printLeft ends the report of `yt2aorg archive` when videos are left, because this
// command has no queue that tries them again.
func (u *ui) printLeft(w io.Writer, rep app.Report) {
	if block := blockOf(rep); block != nil {
		_, _ = fmt.Fprintln(w, "\n"+u.blockNext(block))
	} else if rep.HasFailures() {
		_, _ = fmt.Fprintln(w, "\n"+u.t("stop.when.command"))
	}
}

// printCause adds the cause in plain words to a result whose line holds only the
// technical message, and what helps when there is no hint for it.
func (u *ui) printCause(w io.Writer, r app.Result, hinted bool) {
	if r.Err == nil || r.Status == app.StatusDone || r.Status == app.StatusPlanned || errors.Is(r.Err, domain.ErrAlreadyArchived) {
		return
	}
	kind := app.ErrorKind(r.Err)
	job := domain.Job{URL: r.URL, ErrorKind: kind}
	if kind == "unknown" && r.Status == app.StatusSkipped {
		return // the line says why
	}
	const indent = "           "
	if u.lang == i18n.Fallback && kind != "unknown" && u.reasonText(r.Err) == r.Err.Error() {
		_, _ = fmt.Fprintln(w, indent+u.t("stop.line.cause", "text", u.stops().Cause(app.ProblemOf(job))))
	}
	if !hinted && r.Status != app.StatusSkipped {
		_, _ = fmt.Fprintln(w, indent+u.t("stop.line.do", "text", sanitize(u.stops().Action(app.ProblemOf(job), job))))
	}
}

// waitCause says why the next job of a queue has to wait, for the kinds whose texts do
// not say it themselves. It ends with a space, or is empty.
func (o runOutput) waitCause(job domain.Job) string {
	switch job.ErrorKind {
	case "", "bot_check", "upload_pending", "live_not_finished", "stream_not_started":
		return ""
	}
	return o.u.stops().Cause(app.ProblemOf(job)) + " "
}

// backupFailed tells that the copy of the queue could not be written.
func (o runOutput) backupFailed(err error) {
	o.print(outputLine{Type: lineNote, Reason: "backup_failed", Text: o.u.t("stop.backup", "error", sanitize(err.Error()))})
}

// failed is the last line for other programs when a technical problem has ended a run.
func (o runOutput) failed(err error) {
	if !o.json || errors.Is(err, errIncomplete) || errors.Is(err, context.Canceled) {
		return
	}
	message := sanitize(err.Error())
	o.print(outputLine{
		Type: lineEnd, Status: "failed", Reason: cmp.Or(app.ErrorKind(err), "unknown"), Detail: message,
		Text: o.u.t("stop.run_failed", "error", message),
	})
}
