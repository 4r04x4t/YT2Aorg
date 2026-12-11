package bot

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func (b *Bot) handleCallback(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	lang string,
) error {
	if update.CallbackID != "" {
		if err := b.client.Answer(ctx, update.CallbackID); err != nil {
			return err
		}
	}
	data := update.CallbackData
	switch {
	case strings.HasPrefix(data, "archive:"):
		return b.callbackArchive(ctx, user, update, strings.TrimPrefix(data, "archive:"), lang)
	case strings.HasPrefix(data, "quality:"):
		return b.callbackQuality(ctx, user, update, strings.TrimPrefix(data, "quality:"), lang)
	case strings.HasPrefix(data, "streams:mux:"):
		return b.callbackStreams(ctx, user, update, strings.TrimPrefix(data, "streams:mux:"), domain.StreamsMux, lang)
	case strings.HasPrefix(data, "streams:separate:"):
		return b.callbackStreams(ctx, user, update, strings.TrimPrefix(data, "streams:separate:"), domain.StreamsSeparate, lang)
	case strings.HasPrefix(data, "collection:"):
		return b.callbackCollection(ctx, user, update, strings.TrimPrefix(data, "collection:"), lang)
	case strings.HasPrefix(data, "cancel:"):
		return b.callbackCancel(ctx, user, update, strings.TrimPrefix(data, "cancel:"), lang)
	default:
		return nil
	}
}

func (b *Bot) callbackArchive(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	token string,
	lang string,
) error {
	preview, ok := b.previewFor(user.ID, token)
	if !ok {
		return nil
	}
	if len(preview.Entries) > 1 && preview.Options.Collection == "" {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.collection_required"))
	}
	queued, err := b.enqueuePreview(ctx, user.ID, update.ChatID, preview)
	if errors.Is(err, errTelegramQueueLimit) {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.queue_limit"))
	}
	if err != nil {
		return err
	}
	b.deletePreview(token)
	text := b.t(lang, "bot.queued", map[string]string{"count": strconv.Itoa(queued)})
	return b.editMessage(ctx, update.ChatID, update.CallbackMessageID,
		ports.TelegramMessage{Text: text})
}

func (b *Bot) callbackQuality(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	token string,
	lang string,
) error {
	preview, ok := b.previewFor(user.ID, token)
	if !ok {
		return nil
	}
	return b.editMessage(ctx, update.ChatID, update.CallbackMessageID, ports.TelegramMessage{
		Text: b.t(lang, "bot.quality"),
		Buttons: [][]ports.TelegramButton{{
			{Text: b.t(lang, "bot.quality_mux"), CallbackData: "streams:mux:" + preview.Token},
			{Text: b.t(lang, "bot.quality_separate"), CallbackData: "streams:separate:" + preview.Token},
		}},
	})
}

func (b *Bot) enqueuePreview(
	ctx context.Context,
	userID, chatID int64,
	preview *telegramPreview,
) (int, error) {
	b.queueMu.Lock()
	defer b.queueMu.Unlock()
	pending, err := b.store.List(ctx, domain.JobFilter{
		UserID: userID,
		States: []domain.JobState{
			domain.JobQueued, domain.JobLeased, domain.JobDownloading,
			domain.JobUploading, domain.JobVerifying, domain.JobBlocked, domain.JobNeedsSession,
		},
	}, domain.JobPage{Limit: b.maxQueued})
	if err != nil {
		return 0, err
	}
	urls := make(map[string]bool, len(pending)+len(preview.Entries))
	for _, job := range pending {
		urls[job.URL] = true
	}
	additions := 0
	for _, entry := range preview.Entries {
		if urls[entry.URL] {
			continue
		}
		urls[entry.URL] = true
		additions++
	}
	if len(pending)+additions > b.maxQueued {
		return 0, errTelegramQueueLimit
	}
	queued := 0
	for _, entry := range preview.Entries {
		_, err := b.store.Enqueue(ctx, domain.Job{
			URL:     entry.URL,
			Options: cloneJobOptions(preview.Options),
			UserID:  userID,
			ChatID:  chatID,
		})
		if err != nil {
			return queued, err
		}
		queued++
	}
	return queued, nil
}

func (b *Bot) callbackStreams(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	token string,
	mode domain.StreamMode,
	lang string,
) error {
	preview, ok := b.previewFor(user.ID, token)
	if !ok {
		return nil
	}
	b.mu.Lock()
	stored := b.previews[token]
	if stored != nil {
		stored.Options.Fetch.Streams = mode
	}
	b.mu.Unlock()
	preview.Options.Fetch.Streams = mode
	return b.editMessage(ctx, update.ChatID, update.CallbackMessageID, b.previewMessage(lang, preview))
}

func (b *Bot) callbackCollection(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	token string,
	lang string,
) error {
	preview, ok := b.previewFor(user.ID, token)
	if !ok {
		return nil
	}
	b.mu.Lock()
	b.awaiting[telegramUserChat(user.ID, update.ChatID)] = preview.Token
	b.mu.Unlock()
	return b.sendText(ctx, update.ChatID, b.t(lang, "bot.collection_prompt"))
}

func (b *Bot) callbackCancel(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	token string,
	lang string,
) error {
	preview, ok := b.previewFor(user.ID, token)
	if !ok {
		return nil
	}
	b.deletePreview(preview.Token)
	return b.editMessage(ctx, update.ChatID, update.CallbackMessageID,
		ports.TelegramMessage{Text: b.t(lang, "bot.cancelled")})
}

func (b *Bot) handleCollectionReply(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	token string,
	lang string,
) error {
	collection := strings.TrimSpace(update.Text)
	preview, ok := b.previewFor(user.ID, token)
	if !ok {
		b.clearAwaiting(user.ID, update.ChatID)
		return nil
	}
	if !validTelegramCollection(collection) {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.collection_invalid"))
	}
	b.mu.Lock()
	stored := b.previews[token]
	if stored != nil {
		stored.Options.Collection = collection
	}
	delete(b.awaiting, telegramUserChat(user.ID, update.ChatID))
	b.mu.Unlock()
	preview.Options.Collection = collection
	return b.editMessage(ctx, update.ChatID, preview.MessageID, b.previewMessage(lang, preview))
}

// Progress implements ports.Notifier and sends or throttles one editable
// progress message for a bot-created job.
