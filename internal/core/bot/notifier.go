package bot

import (
	"context"
	"strconv"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Progress sends or throttles the editable progress message for a job.
func (b *Bot) Progress(ctx context.Context, job *domain.Job) error {
	if job.ChatID == 0 {
		return nil
	}
	now := b.now()
	b.mu.Lock()
	last := b.lastEdit[job.ID]
	throttled := job.MessageID != 0 && now.Sub(last) < b.EditInterval
	b.mu.Unlock()
	if throttled {
		return nil
	}
	lang := b.language(b.users[job.UserID], "")
	text := b.t(lang, "bot.progress."+string(job.State),
		map[string]string{"name": botText(firstNonempty(job.Identifier, job.URL))})
	message := ports.TelegramMessage{Text: text}
	if err := b.sendOrEdit(ctx, job, message); err != nil {
		return err
	}
	b.mu.Lock()
	b.lastEdit[job.ID] = now
	b.mu.Unlock()
	return nil
}

// Complete implements ports.Notifier and ends the editable progress message
// with an archive.org link or a localized, secret-free outcome.
func (b *Bot) Complete(ctx context.Context, job *domain.Job) error {
	defer b.forgetProgress(job.ID)
	if job.ChatID == 0 {
		return nil
	}
	lang := b.language(b.users[job.UserID], "")
	text := b.completionText(lang, *job)
	return b.sendOrEdit(ctx, job, ports.TelegramMessage{Text: text})
}

func (b *Bot) sendOrEdit(ctx context.Context, job *domain.Job, message ports.TelegramMessage) error {
	message = telegramBoundedMessage(message)
	if job.MessageID == 0 {
		id, err := b.client.Send(ctx, job.ChatID, message)
		if err != nil {
			return err
		}
		job.MessageID = id
		return nil
	}
	return b.client.Edit(ctx, job.ChatID, job.MessageID, message)
}

func (b *Bot) completionText(lang string, job domain.Job) string {
	switch job.State {
	case domain.JobDone:
		return b.t(lang, "bot.done", map[string]string{"url": botURL(job.ItemURL)})
	case domain.JobSkipped:
		if job.ItemURL != "" {
			return b.t(lang, "bot.skipped_link", map[string]string{"url": botURL(job.ItemURL)})
		}
		return b.t(lang, "bot.skipped")
	case domain.JobCancelled:
		return b.t(lang, "bot.cancelled")
	case domain.JobBlocked:
		return b.t(lang, "bot.blocked", map[string]string{"reason": b.blockedReason(lang, job.ErrorKind)})
	default:
		return b.t(lang, "bot.failed")
	}
}

func (b *Bot) blockedReason(lang, kind string) string {
	switch kind {
	case "bot_check":
		return b.t(lang, "bot.reason_bot_check")
	case "age_restricted":
		return b.t(lang, "bot.reason_age")
	case "access_unverified":
		return b.t(lang, "bot.reason_access_unverified")
	case "members_only":
		return b.t(lang, "bot.reason_members_only_live")
	case "needs_space":
		return b.t(lang, "bot.reason_space")
	case "data_cap":
		return b.t(lang, "bot.reason_data_cap")
	case "dry_run_plan":
		return b.t(lang, "bot.reason_dry_run_plan")
	case "item_ownership_unverified":
		return b.t(lang, "bot.reason_item_ownership_unverified")
	default:
		return b.t(lang, "bot.reason_generic")
	}
}

func (b *Bot) previewMessage(lang string, preview *telegramPreview) ports.TelegramMessage {
	return ports.TelegramMessage{
		Text: b.t(lang, "bot.preview", map[string]string{
			"title":       botText(preview.Title),
			"site":        botURL(preview.Site),
			"duration":    preview.Duration.Round(time.Second).String(),
			"size":        humanBytes(preview.Size),
			"collection":  botText(preview.Options.Collection),
			"video_count": strconv.Itoa(preview.VideoCount),
			"streams":     string(preview.Options.Fetch.Mode()),
		}),
		Buttons: [][]ports.TelegramButton{
			{{Text: b.t(lang, "bot.button_archive"), CallbackData: "archive:" + preview.Token}},
			{
				{Text: b.t(lang, "bot.button_quality"), CallbackData: "quality:" + preview.Token},
				{Text: b.t(lang, "bot.button_collection"), CallbackData: "collection:" + preview.Token},
			},
			{{Text: b.t(lang, "bot.button_cancel"), CallbackData: "cancel:" + preview.Token}},
		},
	}
}
