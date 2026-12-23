package bot

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Handle processes one transport-neutral update.
func (b *Bot) Handle(ctx context.Context, update ports.TelegramUpdate) error {
	b.prunePreviews()
	user, allowed := b.user(update.UserID)
	if !allowed {
		return nil
	}
	lang := b.language(user, update.LanguageCode)
	var err error
	if update.CallbackData != "" {
		err = b.handleCallback(ctx, user, update, lang)
	} else if strings.HasPrefix(strings.TrimSpace(update.Text), "/") {
		parts := strings.Fields(update.Text)
		if len(parts) > 0 && strings.EqualFold(parts[0], "/channels") {
			err = b.commandChannels(ctx, user, update, lang, parts)
		} else {
			err = b.handleCommand(ctx, user, update, lang)
		}
	} else if update.Document != nil {
		err = b.handleDocument(ctx, user, update, lang)
	} else if token := b.awaitingToken(user.ID, update.ChatID); token != "" {
		err = b.handleCollectionReply(ctx, user, update, token, lang)
	} else {
		err = b.handleLinks(ctx, user, update, lang)
	}
	if err == nil {
		return nil
	}
	if replyErr := b.sendText(ctx, update.ChatID, b.t(lang, "bot.update_error")); replyErr != nil {
		return errors.Join(err, replyErr)
	}
	return err
}

func (b *Bot) handleLinks(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	lang string,
) error {
	list := messageLinks(update.Text)
	if list.empty() {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.no_links"))
	}
	return b.openLinks(ctx, user, update.ChatID, lang, list)
}

func (b *Bot) handleDocument(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	lang string,
) error {
	document := update.Document
	if !strings.EqualFold(filepath.Ext(document.Name), ".txt") {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.document_type"))
	}
	if document.Size > maxTelegramDocumentBytes {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.document_size"))
	}
	data, err := b.client.Download(ctx, document.ID)
	if err != nil {
		return err
	}
	if len(data) > maxTelegramDocumentBytes {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.document_size"))
	}
	list := documentLinks(data)
	switch {
	case list.empty():
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.document_empty"))
	case len(list.links) > 1:
		return b.openList(ctx, user, update.ChatID, lang, list)
	default:
		return b.openLinks(ctx, user, update.ChatID, lang, list)
	}
}
