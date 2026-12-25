package bot

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func (b *Bot) handleCommand(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	lang string,
) error {
	parts := strings.Fields(update.Text)
	if len(parts) == 0 {
		return nil
	}
	switch command := commandName(update.Text); command {
	case "/start":
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.start"))
	case "/help":
		return b.sendText(ctx, update.ChatID, b.helpText(lang, user))
	case "/queue":
		return b.showQueue(ctx, user, update.ChatID, lang)
	case "/history":
		return b.showHistory(ctx, user, update.ChatID, lang)
	case "/job":
		return b.commandJob(ctx, user, update, lang, parts)
	case "/retry":
		return b.commandRetry(ctx, user, update, lang, parts)
	case "/cancel":
		return b.commandCancel(ctx, user, update, lang, parts)
	case "/lang":
		return b.commandLanguage(ctx, user, update.ChatID, lang, parts)
	case "/web":
		return b.commandWeb(ctx, user, update, lang)
	case "/sessions":
		return b.commandSessions(ctx, user, update, lang, parts)
	default:
		return b.handleAdminCommand(ctx, user, update, lang, command)
	}
}

// handleAdminCommand runs the commands that only administrators may use.
func (b *Bot) handleAdminCommand(ctx context.Context, user User, update ports.TelegramUpdate, lang, command string) error {
	switch command {
	case "/stats":
		return b.forAdmin(ctx, user, update.ChatID, lang, b.commandStats)
	case "/check":
		return b.forAdmin(ctx, user, update.ChatID, lang, b.commandCheck)
	case "/routes":
		return b.commandRoutes(ctx, user, update, lang)
	case "/users":
		return b.forAdmin(ctx, user, update.ChatID, lang, b.commandUsers)
	default:
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.unknown_command"))
	}
}

// forAdmin runs a command that only administrators may use.
func (b *Bot) forAdmin(
	ctx context.Context, user User, chatID int64, lang string,
	command func(ctx context.Context, chatID int64, lang string) error,
) error {
	if user.Role != RoleAdmin {
		return b.sendText(ctx, chatID, b.t(lang, "bot.admin_only"))
	}
	return command(ctx, chatID, lang)
}

// helpText lists the commands the user may run.
func (b *Bot) helpText(lang string, user User) string {
	text := b.t(lang, "bot.help")
	if b.webLink != nil {
		text += "\n" + b.t(lang, "bot.help_web")
	}
	if b.logins != nil {
		text += "\n" + b.t(lang, "bot.help_sessions")
	}
	if user.Role == RoleAdmin {
		text += "\n\n" + b.t(lang, "bot.help_admin")
	}
	return text
}

// showHistory answers /history with the jobs that ended last.
func (b *Bot) showHistory(ctx context.Context, user User, chatID int64, lang string) error {
	filter := ownerFilter(user)
	filter.States = []domain.JobState{
		domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobNeedsSession, domain.JobCancelled,
	}
	jobs, err := b.store.List(ctx, filter, domain.JobPage{Limit: queueShown})
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.jobs_empty"))
	}
	return b.sendText(ctx, chatID, b.formatTelegramJobs(lang, user.ID, jobs))
}

func (b *Bot) commandJob(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	lang string,
	parts []string,
) error {
	if len(parts) != 2 {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_usage"))
	}
	job, err := b.jobs.Get(ctx, user.actor(), parts[1])
	if err != nil {
		return b.jobAccessError(ctx, update.ChatID, lang, err)
	}
	_, err = b.client.Send(ctx, update.ChatID, telegramBoundedMessage(ports.TelegramMessage{
		Text: b.formatTelegramJob(lang, user.ID, job), Buttons: b.retryButtons(lang, job),
	}))
	return err
}

func (b *Bot) commandRetry(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	lang string,
	parts []string,
) error {
	if len(parts) != 2 {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.retry_usage"))
	}
	text, err := b.retryJob(ctx, user, parts[1], lang)
	if err != nil {
		return err
	}
	return b.sendText(ctx, update.ChatID, text)
}

func (b *Bot) commandCancel(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	lang string,
	parts []string,
) error {
	if len(parts) != 2 {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.cancel_usage"))
	}
	job, err := b.jobs.Cancel(ctx, user.actor(), parts[1])
	switch {
	case errors.Is(err, app.ErrJobNotCancellable) && job.State == domain.JobCancelled:
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_already_cancelled",
			map[string]string{"id": botText(job.ID)}))
	case errors.Is(err, app.ErrJobNotCancellable):
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_not_cancellable",
			map[string]string{"id": botText(job.ID), "state": b.stateText(lang, job)}))
	case err != nil:
		return b.jobAccessError(ctx, update.ChatID, lang, err)
	}
	b.JobCancelled(ctx, job)
	return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_cancelled", map[string]string{"id": botText(job.ID)}))
}

// JobCancelled changes the progress message of a job that was cancelled, here or
// in another interface. It is best effort: the job is cancelled either way.
func (b *Bot) JobCancelled(ctx context.Context, job domain.Job) {
	b.forgetProgress(job.ID)
	if job.MessageID == 0 || job.ChatID == 0 {
		return
	}
	_ = b.editMessage(ctx, job.ChatID, job.MessageID, ports.TelegramMessage{
		Text: b.t(b.language(b.users[job.UserID], ""), "bot.cancelled"),
	})
}

func (b *Bot) commandStats(ctx context.Context, chatID int64, lang string) error {
	stats, err := b.store.Stats(ctx)
	if err != nil {
		return err
	}
	text := b.t(lang, "bot.stats", map[string]string{
		"total":     strconv.FormatInt(stats.Total, 10),
		"queued":    strconv.FormatInt(stats.ByState[domain.JobQueued], 10),
		"active":    countTelegramJobs(stats, domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying),
		"done":      strconv.FormatInt(stats.ByState[domain.JobDone], 10),
		"blocked":   countTelegramJobs(stats, domain.JobBlocked, domain.JobNeedsSession),
		"failed":    strconv.FormatInt(stats.ByState[domain.JobFailed], 10),
		"skipped":   strconv.FormatInt(stats.ByState[domain.JobSkipped], 10),
		"cancelled": strconv.FormatInt(stats.ByState[domain.JobCancelled], 10),
	})
	return b.sendText(ctx, chatID, text)
}

func (b *Bot) commandLanguage(
	ctx context.Context,
	user User,
	chatID int64,
	lang string,
	parts []string,
) error {
	if len(parts) == 1 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.language_usage"))
	}
	next := strings.ToLower(parts[1])
	supported := false
	for _, available := range b.bundle.Languages() {
		supported = supported || next == available
	}
	if len(parts) != 2 || !supported {
		return b.sendText(ctx, chatID, b.t(lang, "bot.language_usage"))
	}
	b.mu.Lock()
	b.languages[user.ID] = next
	b.mu.Unlock()
	return b.sendText(ctx, chatID, b.t(next, "bot.language_set"))
}

func (b *Bot) commandCheck(ctx context.Context, chatID int64, lang string) error {
	if b.check == nil {
		return b.sendText(ctx, chatID, b.t(lang, "bot.check_unavailable"))
	}
	text, err := b.check(ctx, lang)
	if err != nil {
		return err
	}
	return b.sendText(ctx, chatID, text)
}

func (b *Bot) commandUsers(ctx context.Context, chatID int64, lang string) error {
	lines := make([]string, 0, len(b.users))
	for _, configured := range b.users {
		lines = append(lines, fmt.Sprintf("%d: %s",
			configured.ID, b.t(lang, "bot.role."+configured.Role)))
	}
	return b.sendText(ctx, chatID, b.t(lang, "bot.users", map[string]string{"users": strings.Join(lines, "\n")}))
}
