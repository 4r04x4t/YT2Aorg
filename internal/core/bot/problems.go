package bot

import (
	"net/url"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// archiveItemBase is the page of an Internet Archive item, before its identifier.
const archiveItemBase = "https://archive.org/details/"

// problemKey maps a job's error kind to the message keys that explain it:
// "bot.reason_<key>" says what happened and "bot.step_<key>" what to do next.
func problemKey(kind string) string {
	switch kind {
	case "bot_check", "access_unverified", "dry_run_plan", "item_ownership_unverified",
		"incomplete_item", "data_cap", "unavailable", "unsupported_url", "members_only",
		"live_not_finished", "stream_not_started", "archive_keys", "archive_access",
		"identifier_taken", "remote_file_differs", "archive_busy", "archive_busy_partial",
		"archive_spam", "archive_refused":
		return kind
	case "age_restricted":
		return "age"
	case "needs_space":
		return "space"
	default:
		return "generic"
	}
}

// problemArgs are the values the explanations may name.
func problemArgs(job domain.Job) map[string]string {
	return map[string]string{"id": botText(job.ID), "url": botURL(itemPage(job))}
}

func (b *Bot) reasonText(lang string, job domain.Job) string {
	return b.t(lang, "bot.reason_"+problemKey(job.ErrorKind), problemArgs(job))
}

func (b *Bot) stepText(lang string, job domain.Job) string {
	return b.t(lang, "bot.step_"+problemKey(job.ErrorKind), problemArgs(job))
}

// itemPage is the archive.org page of a job's item, also when only the
// identifier is known.
func itemPage(job domain.Job) string {
	if job.ItemURL != "" || job.Identifier == "" {
		return job.ItemURL
	}
	return archiveItemBase + url.PathEscape(job.Identifier)
}

// waitingText explains a queued job that runs later, and names the time. Such
// a job goes on by itself, except one that may have left a part of its item
// behind: its next run can end in front of that item, so it says what happens
// then.
func (b *Bot) waitingText(lang string, job domain.Job) string {
	args := map[string]string{"time": telegramTime(job.NotBefore)}
	if job.ErrorKind == "" {
		return b.t(lang, "bot.waiting", args)
	}
	args["reason"] = b.reasonText(lang, job)
	if job.ErrorKind == app.ArchiveBusyPartialKind {
		args["step"] = b.stepText(lang, job)
		return b.t(lang, "bot.waiting_step", args)
	}
	return b.t(lang, "bot.waiting_reason", args)
}

func (b *Bot) waiting(job domain.Job) bool {
	return job.State == domain.JobQueued && job.NotBefore.After(b.now())
}

func (b *Bot) stateText(lang string, job domain.Job) string {
	return b.t(lang, "bot.state."+string(job.State))
}

// statusNote explains a job that waits or needs attention; it is empty for
// every other job.
func (b *Bot) statusNote(lang string, job domain.Job) string {
	switch {
	case b.waiting(job):
		return b.waitingText(lang, job)
	case job.State == domain.JobBlocked:
		return b.blockedText(lang, job)
	case job.State == domain.JobFailed:
		return b.failedText(lang, job)
	case job.State == domain.JobSkipped:
		return b.skippedText(lang, job)
	default:
		return ""
	}
}

func (b *Bot) blockedText(lang string, job domain.Job) string {
	return b.t(lang, "bot.blocked", map[string]string{
		"reason": b.reasonText(lang, job), "step": b.stepText(lang, job),
	})
}

func (b *Bot) failedText(lang string, job domain.Job) string {
	if problemKey(job.ErrorKind) == "generic" {
		return b.t(lang, "bot.failed", problemArgs(job))
	}
	return b.t(lang, "bot.failed_reason", map[string]string{
		"reason": b.reasonText(lang, job), "step": b.stepText(lang, job),
	})
}

// skippedText never advises a retry: a skipped job is finished, and only a new
// link creates another one.
func (b *Bot) skippedText(lang string, job domain.Job) string {
	switch {
	case job.ItemURL != "":
		return b.t(lang, "bot.skipped_link", map[string]string{"url": botURL(job.ItemURL)})
	case job.ErrorKind == "" || job.ErrorKind == "already_archived":
		return b.t(lang, "bot.skipped")
	default:
		return b.t(lang, "bot.skipped_reason", map[string]string{
			"reason": b.reasonText(lang, job), "step": b.t(lang, "bot.step_skipped"),
		})
	}
}
