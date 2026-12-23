package bot

import (
	"context"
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
	case strings.HasPrefix(data, retryCallback):
		return b.callbackRetry(ctx, user, update, strings.TrimPrefix(data, retryCallback), lang)
	default:
		return b.previewExpired(ctx, update, lang)
	}
}

// buttonPreview returns the preview a button belongs to. When there is none it
// tells the user why nothing happens and returns ok false.
func (b *Bot) buttonPreview(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	token string,
	lang string,
) (preview *telegramPreview, ok bool, err error) {
	if preview, ok = b.previewFor(user.ID, token); ok {
		return preview, true, nil
	}
	if b.previewFinished(token) {
		// A second tap on Archive or Cancel; the message already shows the result.
		return nil, false, nil
	}
	return nil, false, b.previewExpired(ctx, update, lang)
}

// previewExpired replaces a message whose buttons no longer work. It is the
// same for expired, unknown and other users' previews.
func (b *Bot) previewExpired(ctx context.Context, update ports.TelegramUpdate, lang string) error {
	return b.replaceMessage(ctx, update.ChatID, update.CallbackMessageID,
		ports.TelegramMessage{Text: b.t(lang, "bot.preview_expired")})
}

func (b *Bot) callbackArchive(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	token string,
	lang string,
) error {
	preview, ok, err := b.buttonPreview(ctx, user, update, token, lang)
	if !ok {
		return err
	}
	if len(preview.Entries) > 1 && preview.Options.Collection == "" {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.collection_required"))
	}
	if !b.claimArchiving(token) {
		return nil // the first tap answers
	}
	result, err := b.enqueuePreview(ctx, user.ID, update.ChatID, preview)
	if err != nil {
		b.releaseArchiving(token)
		return err
	}
	if len(result.queued)+len(result.existing) == 0 {
		b.releaseArchiving(token)
		return b.sendText(ctx, update.ChatID, b.queueLimitText(lang))
	}
	b.finishPreview(token)
	return b.replaceMessage(ctx, update.ChatID, update.CallbackMessageID,
		b.archiveReply(lang, user, result))
}

func (b *Bot) callbackRetry(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	id string,
	lang string,
) error {
	text, err := b.retryJob(ctx, user, id, lang)
	if err != nil {
		return err
	}
	return b.replaceMessage(ctx, update.ChatID, update.CallbackMessageID,
		ports.TelegramMessage{Text: text})
}

func (b *Bot) callbackQuality(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	token string,
	lang string,
) error {
	preview, ok, err := b.buttonPreview(ctx, user, update, token, lang)
	if !ok {
		return err
	}
	return b.editMessage(ctx, update.ChatID, update.CallbackMessageID, ports.TelegramMessage{
		Text: b.t(lang, "bot.quality"),
		Buttons: [][]ports.TelegramButton{{
			{Text: b.t(lang, "bot.quality_mux"), CallbackData: "streams:mux:" + preview.Token},
			{Text: b.t(lang, "bot.quality_separate"), CallbackData: "streams:separate:" + preview.Token},
		}},
	})
}

func (b *Bot) callbackStreams(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	token string,
	mode domain.StreamMode,
	lang string,
) error {
	preview, ok, err := b.buttonPreview(ctx, user, update, token, lang)
	if !ok {
		return err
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
	preview, ok, err := b.buttonPreview(ctx, user, update, token, lang)
	if !ok {
		return err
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
	preview, ok, err := b.buttonPreview(ctx, user, update, token, lang)
	if !ok {
		return err
	}
	b.finishPreview(preview.Token)
	return b.replaceMessage(ctx, update.ChatID, update.CallbackMessageID,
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
		return b.previewExpired(ctx, update, lang)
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
	return b.replaceMessage(ctx, update.ChatID, preview.MessageID, b.previewMessage(lang, preview))
}
