package bot

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// retryCallback starts the callback data of a Retry button; the job ID follows.
const retryCallback = "retry:"

func (b *Bot) queueLimitText(lang string) string {
	return b.t(lang, "bot.queue_limit", map[string]string{"limit": strconv.Itoa(b.intake.Bounds().QueuedJobs)})
}

// archiveReply explains the outcome: first what happened to all links, then the
// jobs that existed before, which can fill several messages. Jobs of other users
// are only counted, so that a user learns nothing about them.
func (b *Bot) archiveReply(ctx context.Context, lang string, result app.ArchiveResult) ports.TelegramMessage {
	var lines []string
	if len(result.Queued) > 0 {
		lines = append(lines, b.queuedText(lang, result.Queued))
		if ahead := b.aheadText(ctx, lang, result.Queued); ahead != "" {
			lines[0] += "\n" + ahead
		}
	}
	if result.Awaited > 0 {
		lines = append(lines, b.bundle.N(lang, "bot.queued_kept", result.Awaited, nil))
	}
	own := result.Existing
	if result.Archived > 0 {
		lines = append(lines, b.bundle.N(lang, "bot.archive_skipped", result.Archived, nil))
	}
	if result.NoRoom > 0 {
		lines = append(lines, b.bundle.N(lang, "bot.queue_partial", result.NoRoom,
			map[string]string{"limit": strconv.Itoa(b.intake.Bounds().QueuedJobs)}))
	}
	if others := result.ExistingOther; others > 0 {
		lines = append(lines, b.bundle.N(lang, "bot.existing_other", others, nil))
	}
	if result.NotRecorded > 0 {
		lines = append(lines, b.t(lang, "bot.existing_not_live"))
	}
	var buttons [][]ports.TelegramButton
	if len(own) > 0 {
		lines = append(lines, b.existingText(lang, own))
		if len(own) == 1 {
			buttons = b.retryButtons(lang, own[0])
		}
	}
	return ports.TelegramMessage{Text: strings.Join(lines, "\n\n"), Buttons: buttons}
}

func (b *Bot) queuedText(lang string, jobs []domain.Job) string {
	videos := 0
	var streams []domain.Job
	for _, job := range jobs {
		if job.Kind == domain.JobLive {
			streams = append(streams, job)
		} else {
			videos++
		}
	}
	var lines []string
	if videos > 0 {
		lines = append(lines, b.t(lang, "bot.queued", map[string]string{"count": strconv.Itoa(videos)}))
	}
	switch {
	case len(streams) == 1 && !streams[0].NotBefore.IsZero():
		lines = append(lines, b.t(lang, "bot.queued_scheduled",
			map[string]string{"time": telegramTime(streams[0].NotBefore.Add(app.StreamLeadTime))}))
	case len(streams) > 0:
		lines = append(lines, b.t(lang, "bot.queued_live",
			map[string]string{"count": strconv.Itoa(len(streams))}))
	}
	return strings.Join(lines, "\n")
}

// existingText lists jobs the user may see, with what blocks them.
func (b *Bot) existingText(lang string, jobs []domain.Job) string {
	lines := []string{b.bundle.N(lang, "bot.existing", len(jobs), nil)}
	for i, job := range jobs {
		if i == maxListedLinks {
			lines = append(lines, b.moreText(lang, len(jobs)-i))
			break
		}
		lines = append(lines, b.formatTelegramJob(lang, job.UserID, job))
	}
	return strings.Join(lines, "\n\n")
}

func (b *Bot) moreText(lang string, count int) string {
	return b.t(lang, "bot.and_more", map[string]string{"count": strconv.Itoa(count)})
}

// retryButtons offers Retry for a job that stopped and may run again. A job that
// the spam check refused has none: one tap would send the upload again, so its
// user types /retry once archive.org has allowed it.
func (b *Bot) retryButtons(lang string, job domain.Job) [][]ports.TelegramButton {
	if job.State != domain.JobBlocked && job.State != domain.JobNeedsSession && job.State != domain.JobFailed {
		return nil
	}
	if job.ErrorKind == app.ArchiveSpamKind {
		return nil
	}
	return [][]ports.TelegramButton{{
		{Text: b.t(lang, "bot.button_retry"), CallbackData: retryCallback + job.ID},
	}}
}

// retryJob queues a stopped job of the user again and returns the reply.
func (b *Bot) retryJob(ctx context.Context, user User, id, lang string) (string, error) {
	job, err := b.jobs.Retry(ctx, user.actor(), id)
	args := map[string]string{"id": botText(job.ID), "state": b.stateText(lang, job)}
	switch {
	case err == nil:
		return b.withPauses(ctx, lang, b.t(lang, "bot.job_retried", args), job), nil
	case errors.Is(err, app.ErrJobNotRetryable):
		return b.t(lang, "bot.job_not_retryable", args), nil
	case errors.Is(err, app.ErrQueueLimit):
		return b.queueLimitText(lang), nil
	case errors.Is(err, domain.ErrJobAlreadyQueued):
		return b.t(lang, "bot.job_replaced", args), nil
	default:
		return b.jobMissingText(lang, err)
	}
}

// jobMissingText answers for a job that does not exist or belongs to someone
// else, and passes every other error on.
func (b *Bot) jobMissingText(lang string, err error) (string, error) {
	if errors.Is(err, domain.ErrJobNotFound) {
		return b.t(lang, "bot.job_missing"), nil
	}
	return "", err
}

// telegramTime formats a time for a message. Telegram does not tell a bot the
// user's time zone, so the zone is always written out.
func telegramTime(at time.Time) string {
	return at.UTC().Format("2006-01-02 15:04") + " UTC"
}
