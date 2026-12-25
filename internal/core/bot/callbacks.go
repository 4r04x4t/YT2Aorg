package bot

import (
	"context"
	"errors"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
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
	case strings.HasPrefix(data, routeCallback):
		return b.callbackRoute(ctx, user, update, strings.TrimPrefix(data, routeCallback), lang)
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
) (preview *app.Preview, ok bool, err error) {
	preview, err = b.intake.Preview(user.actor(), token)
	if err == nil {
		return preview, true, nil
	}
	if errors.Is(err, app.ErrPreviewFinished) {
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
	result, err := b.intake.Archive(ctx, user.actor(), token, app.ArchiveChoice{
		Collection: preview.Options.Collection, Streams: preview.Options.Fetch.Streams,
	}, update.ChatID)
	switch {
	case errors.Is(err, app.ErrCollectionRequired):
		return b.sendText(ctx, update.ChatID, b.collectionAdvice(lang, "bot.collection_required"))
	case errors.Is(err, app.ErrPreviewBusy), errors.Is(err, app.ErrPreviewFinished):
		return nil // the first tap answers
	case errors.Is(err, app.ErrQueueLimit):
		return b.sendText(ctx, update.ChatID, b.queueLimitText(lang))
	case err != nil:
		return err
	}
	b.prunePreviews()
	reply := b.archiveReply(ctx, lang, result)
	reply.Text = b.withPauses(ctx, lang, reply.Text, result.Queued...)
	return b.replaceMessage(ctx, update.ChatID, update.CallbackMessageID, reply)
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
	if changed, err := b.intake.ChangePreview(user.actor(), token, func(options *domain.JobOptions) {
		options.Fetch.Streams = mode
	}); err == nil {
		preview = changed
	}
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
	return b.sendText(ctx, update.ChatID, b.collectionAdvice(lang, "bot.collection_prompt"))
}

// collectionAdvice is the message key together with the collections that the user
// can choose from.
func (b *Bot) collectionAdvice(lang, key string) string {
	return b.t(lang, key, map[string]string{"choices": b.t(lang, "bot.collection_choices")})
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
	_ = b.intake.Discard(user.actor(), preview.Token) // it may have ended in between
	b.prunePreviews()
	return b.replaceMessage(ctx, update.ChatID, update.CallbackMessageID,
		ports.TelegramMessage{Text: b.t(lang, "bot.cancelled")})
}

// collectionOf reads the name of a collection, or its address on archive.org; it is "" for
// any other text.
func collectionOf(text string) string {
	name := strings.TrimSpace(text)
	if address, found := strings.CutPrefix(name, "https://archive.org/details/"); found {
		name, _, _ = strings.Cut(address, "?")
		name = strings.TrimRight(name, "/")
	}
	if !app.ValidCollection(name) {
		return ""
	}
	return name
}

func (b *Bot) handleCollectionReply(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	token string,
	lang string,
) error {
	collection := collectionOf(update.Text)
	if _, err := b.intake.Preview(user.actor(), token); err != nil {
		return b.previewExpired(ctx, update, lang)
	}
	if collection == "" {
		return b.sendText(ctx, update.ChatID, b.collectionAdvice(lang, "bot.collection_invalid"))
	}
	preview, err := b.intake.ChangePreview(user.actor(), token, func(options *domain.JobOptions) {
		options.Collection = collection
	})
	b.mu.Lock()
	messageID := b.messages[token]
	delete(b.awaiting, telegramUserChat(user.ID, update.ChatID))
	b.mu.Unlock()
	if err != nil {
		return b.previewExpired(ctx, update, lang)
	}
	return b.replaceMessage(ctx, update.ChatID, messageID, b.previewMessage(lang, preview))
}
