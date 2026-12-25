package bot

import (
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// problemKey maps the problem of a job to the message keys that explain it:
// "bot.reason_<key>" says what happened and "bot.step_<key>" what to do next. A
// video that was archived already, or lacks only something next to it, is explained
// in other words.
func problemKey(job domain.Job) string {
	switch key := app.ProblemOf(job); key {
	case app.ProblemArchived, app.ProblemExtras, app.ProblemNoEnd:
		return app.ProblemGeneric
	default:
		return key
	}
}

// problemArgs are the values the explanations may name.
func (b *Bot) problemArgs(lang string, job domain.Job) map[string]string {
	file, ok := app.UnwantedStream(job.ErrorMessage)
	if !ok {
		file = "…"
	}
	files := app.MissingSideFiles(job.ErrorMessage)
	for i, name := range files {
		files[i] = b.t(lang, "bot.side_file."+name)
	}
	return map[string]string{
		"files": botText(strings.Join(files, ", ")),
		"id":    botText(job.ID), "url": botURL(app.ItemPage(job)), "file": botText(file), "site": botURL(app.SiteOf(job.URL)),
		"collection": botText(job.Options.Collection),
	}
}

func (b *Bot) reasonText(lang string, job domain.Job) string {
	return b.t(lang, "bot.reason_"+problemKey(job), b.problemArgs(lang, job))
}

// stepText tells viewer what to do about the problem of a job. A login helps only the
// jobs of the user who sends it, so for every other job it names the command for the
// server.
func (b *Bot) stepText(lang string, viewer int64, job domain.Job) string {
	key, args := problemKey(job), b.problemArgs(lang, job)
	args["command"] = botURL(b.serverCommand(job))
	args["owner"] = b.t(lang, "bot.owner_server")
	if job.UserID != 0 {
		args["owner"] = b.t(lang, "bot.owner_user", map[string]string{"id": strconv.FormatInt(job.UserID, 10)})
	}
	switch key {
	case app.ProblemSessionAge, app.ProblemSessionLogin, app.ProblemSessionMember:
		if viewer == 0 || viewer != job.UserID || b.logins == nil {
			key = "session_server"
		}
	case "archive_access":
		if args["command"] == "" {
			key = "archive_account"
		}
	}
	return b.t(lang, "bot.step_"+key, args)
}

// serverCommand is the command that solves the problem of a job on the server, or "".
func (b *Bot) serverCommand(job domain.Job) string {
	if b.repair == nil {
		return "" // only in tests
	}
	return b.repair(job, app.ProblemOf(job))
}

// waitingText explains a queued job that does not run yet, and names the time
// or what has to be repaired.
func (b *Bot) waitingText(lang string, viewer int64, job domain.Job) string {
	if app.OnHold(job) {
		return b.t(lang, "bot.on_hold", b.holdArgs(lang, job))
	}
	args := map[string]string{"time": telegramTime(job.NotBefore)}
	if job.ErrorKind == "" {
		return b.t(lang, "bot.waiting", args)
	}
	args["reason"] = b.reasonText(lang, job)
	switch job.ErrorKind {
	// It goes on by itself, but somebody can make that sooner.
	case "data_cap", "session_rests":
		args["step"] = b.t(lang, "bot.wait_"+job.ErrorKind)
		return b.t(lang, "bot.wait_step", args)
	case "needs_space", "tool_missing":
		args["step"] = b.t(lang, "bot.wait_"+job.ErrorKind)
		return b.t(lang, "bot.waiting_step", args)
	// Waiting alone changes nothing, or the next run may end in front of an item
	// that was left behind: both say what comes next.
	case "archive_access", app.ArchiveBusyPartialKind:
		args["step"] = b.stepText(lang, viewer, job)
		return b.t(lang, "bot.waiting_step", args)
	}
	if directStream(job) && (app.SitePaused(job) || job.ErrorKind == "live_interrupted") {
		return b.t(lang, "bot.waiting_stream", args)
	}
	return b.t(lang, "bot.waiting_reason", args)
}

// holdArgs say what is wrong with the server and who has to do what.
func (b *Bot) holdArgs(lang string, job domain.Job) map[string]string {
	return map[string]string{"reason": b.reasonText(lang, job), "step": b.t(lang, "bot.repair_"+job.ErrorKind)}
}

func (b *Bot) waiting(job domain.Job) bool {
	return app.OnHold(job) || job.State == domain.JobQueued && job.NotBefore.After(b.now())
}

func (b *Bot) stateText(lang string, job domain.Job) string {
	return b.t(lang, "bot.state."+string(job.State))
}

// statusNote explains a job that waits or needs attention; it is empty for
// every other job.
func (b *Bot) statusNote(lang string, viewer int64, job domain.Job) string {
	switch {
	case b.waiting(job):
		return b.waitingText(lang, viewer, job)
	case job.State == domain.JobQueued && (job.ErrorKind == "needs_space" || job.ErrorKind == "tool_missing"):
		return b.t(lang, "bot.wait_turn_step", map[string]string{"reason": b.reasonText(lang, job), "step": b.t(lang, "bot.wait_"+job.ErrorKind)})
	case job.State == domain.JobQueued && job.ErrorKind != "":
		return b.t(lang, "bot.wait_turn", map[string]string{"reason": b.reasonText(lang, job)})
	case job.State == domain.JobNeedsSession:
		return b.blockedText(lang, viewer, job)
	case job.State == domain.JobBlocked:
		return b.blockedText(lang, viewer, job) + "\n" + b.t(lang, "bot.never")
	case job.State == domain.JobFailed:
		return b.failedText(lang, viewer, job) + "\n" + b.t(lang, "bot.never")
	case job.State == domain.JobSkipped:
		return b.skippedText(lang, viewer, job)
	case job.State == domain.JobCancelled && job.Kind == domain.JobLive:
		return b.t(lang, "bot.cancelled_live")
	default:
		return b.archiveWait(lang, job)
	}
}

// archiveWait explains a running job whose upload waits for the overloaded archive. It is
// empty for every other job.
func (b *Bot) archiveWait(lang string, job domain.Job) string {
	until, waits := app.ArchiveWait(job, b.now())
	if !waits {
		return ""
	}
	return b.t(lang, "bot.wait_archive", map[string]string{
		"name": botText(firstNonempty(job.Identifier, job.ID)), "time": telegramTime(until),
	})
}

func (b *Bot) blockedText(lang string, viewer int64, job domain.Job) string {
	return b.t(lang, "bot.blocked", map[string]string{
		"reason": b.reasonText(lang, job), "step": b.stepText(lang, viewer, job),
	})
}

func (b *Bot) failedText(lang string, viewer int64, job domain.Job) string {
	if problemKey(job) == app.ProblemGeneric {
		return b.t(lang, "bot.failed", b.problemArgs(lang, job))
	}
	return b.t(lang, "bot.failed_reason", map[string]string{
		"reason": b.reasonText(lang, job), "step": b.stepText(lang, viewer, job),
	})
}

// skippedText never advises a retry: a skipped job is finished, and only a new
// link creates another one.
func (b *Bot) skippedText(lang string, viewer int64, job domain.Job) string {
	switch {
	case job.ItemURL != "":
		return b.t(lang, "bot.skipped_link", map[string]string{"url": botURL(job.ItemURL)})
	case job.ErrorKind == "" || job.ErrorKind == "already_archived":
		return b.t(lang, "bot.skipped")
	case job.ErrorKind == "kept_private":
		return b.reasonText(lang, job) + " " + b.stepText(lang, viewer, job)
	case job.ErrorKind == "members_only" && fromTwitch(job.URL), job.ErrorKind == "not_live", job.ErrorKind == "live_handed_over":
		return b.t(lang, "bot.skipped_reason", map[string]string{
			"reason": b.reasonText(lang, job), "step": b.stepText(lang, viewer, job),
		})
	case job.ErrorKind == "members_only", job.ErrorKind == "private_content":
		return b.t(lang, "bot.skipped_reason", map[string]string{
			"reason": b.reasonText(lang, job), "step": b.t(lang, "bot.step_private_content"),
		})
	default:
		return b.t(lang, "bot.skipped_reason", map[string]string{
			"reason": b.reasonText(lang, job), "step": b.t(lang, "bot.step_skipped"),
		})
	}
}
