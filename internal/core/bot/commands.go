package bot

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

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
	switch strings.ToLower(parts[0]) {
	case "/start":
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.start"))
	case "/help":
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.help"))
	case "/queue":
		return b.commandQueue(ctx, user, update, lang, false)
	case "/history":
		return b.commandQueue(ctx, user, update, lang, true)
	case "/job":
		return b.commandJob(ctx, user, update, lang, parts)
	case "/retry":
		return b.commandRetry(ctx, user, update, lang, parts)
	case "/cancel":
		return b.commandCancel(ctx, user, update, lang, parts)
	case "/lang":
		return b.commandLanguage(ctx, user, update.ChatID, lang, parts)
	case "/users":
		return b.commandUsers(ctx, user, update.ChatID, lang)
	case "/session":
		return b.commandSession(ctx, user, update, lang, parts)
	case "/stats", "/check", "/proxies":
		return b.handleAdminCommand(ctx, user, update, lang, parts[0])
	default:
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.unknown_command"))
	}
}

func (b *Bot) handleAdminCommand(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	lang, command string,
) error {
	if user.Role != RoleAdmin {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.admin_only"))
	}
	switch strings.ToLower(command) {
	case "/stats":
		return b.commandStats(ctx, update.ChatID, lang)
	case "/check":
		return b.commandCheck(ctx, update.ChatID, lang)
	default:
		return b.commandProxies(ctx, update.ChatID, lang)
	}
}

func (b *Bot) commandProxies(ctx context.Context, chatID int64, lang string) error {
	store, ok := b.store.(interface {
		ListProxies(context.Context, domain.ProxyFilter) ([]domain.Proxy, error)
	})
	if !ok {
		return errors.New("proxy listing is unavailable")
	}
	proxies, err := store.ListProxies(ctx, domain.ProxyFilter{})
	if err != nil {
		return err
	}
	if len(proxies) == 0 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.proxies_empty"))
	}
	lines := []string{b.t(lang, "bot.proxies_header")}
	for _, proxy := range proxies {
		lines = append(lines, fmt.Sprintf("%s\t%s\t%s",
			botText(proxy.Label), botText(proxy.Site), botText(domain.MaskProxyURL(proxy.URL))))
	}
	return b.sendText(ctx, chatID, strings.Join(lines, "\n"))
}

func (b *Bot) commandQueue(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	lang string,
	history bool,
) error {
	filter := domain.JobFilter{}
	if user.Role != RoleAdmin {
		filter.UserID = user.ID
	}
	if history {
		filter.States = []domain.JobState{
			domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobNeedsSession, domain.JobCancelled,
		}
	} else {
		filter.States = []domain.JobState{
			domain.JobQueued, domain.JobLeased, domain.JobDownloading,
			domain.JobUploading, domain.JobVerifying, domain.JobBlocked, domain.JobNeedsSession,
		}
	}
	jobs, err := b.store.List(ctx, filter, domain.JobPage{Limit: 20})
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.jobs_empty"))
	}
	return b.sendText(ctx, update.ChatID, b.formatTelegramJobs(lang, jobs))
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
	job, err := b.store.Get(ctx, parts[1])
	if err != nil {
		if errors.Is(err, domain.ErrJobNotFound) {
			return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_missing"))
		}
		return err
	}
	if user.Role != RoleAdmin && job.UserID != user.ID {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_missing"))
	}
	return b.sendText(ctx, update.ChatID, b.formatTelegramJob(lang, job))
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
	job, err := b.ownedJob(ctx, user, parts[1])
	if err != nil {
		return b.jobAccessError(ctx, update.ChatID, lang, err)
	}
	switch job.State {
	case domain.JobDone, domain.JobSkipped, domain.JobQueued, domain.JobLeased,
		domain.JobDownloading, domain.JobUploading, domain.JobVerifying:
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_not_retryable",
			map[string]string{"id": botText(job.ID)}))
	}
	if err := b.store.Retry(ctx, job.ID, b.now()); err != nil {
		return b.jobAccessError(ctx, update.ChatID, lang, err)
	}
	return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_retried", map[string]string{"id": botText(job.ID)}))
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
	job, err := b.ownedJob(ctx, user, parts[1])
	if err != nil {
		return b.jobAccessError(ctx, update.ChatID, lang, err)
	}
	switch job.State {
	case domain.JobCancelled:
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_already_cancelled",
			map[string]string{"id": botText(job.ID)}))
	case domain.JobDone, domain.JobSkipped:
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_not_cancellable",
			map[string]string{"id": botText(job.ID)}))
	}
	if err := b.store.Cancel(ctx, job.ID); err != nil {
		return b.jobAccessError(ctx, update.ChatID, lang, err)
	}
	return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_cancelled", map[string]string{"id": botText(job.ID)}))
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
		"blocked":   strconv.FormatInt(stats.ByState[domain.JobBlocked]+stats.ByState[domain.JobNeedsSession], 10),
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
	text, err := b.check(ctx)
	if err != nil {
		return err
	}
	return b.sendText(ctx, chatID, text)
}

func (b *Bot) commandUsers(ctx context.Context, user User, chatID int64, lang string) error {
	if user.Role != RoleAdmin {
		return b.sendText(ctx, chatID, b.t(lang, "bot.admin_only"))
	}
	lines := make([]string, 0, len(b.users))
	for _, configured := range b.users {
		lines = append(lines, fmt.Sprintf("%d: %s",
			configured.ID, b.t(lang, "bot.role."+configured.Role)))
	}
	return b.sendText(ctx, chatID, b.t(lang, "bot.users", map[string]string{"users": strings.Join(lines, "\n")}))
}
