package bot

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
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
	err := b.handle(ctx, user, update, lang)
	if err == nil {
		return nil
	}
	if replyErr := b.sendText(ctx, update.ChatID, b.t(lang, "bot.update_error")); replyErr != nil {
		return errors.Join(err, replyErr)
	}
	return err
}

func (b *Bot) handle(ctx context.Context, user User, update ports.TelegramUpdate, lang string) error {
	if update.CallbackData != "" {
		return b.handleCallback(ctx, user, update, lang)
	}
	// A login must not stay in the chat, whatever was written with it.
	if update.Document != nil {
		return b.handleDocument(ctx, user, update, lang)
	}
	if access.LooksLikeCookies([]byte(update.Text)) {
		return b.strayLogin(ctx, update, lang)
	}
	if isCommand(update.Text) {
		return b.runCommand(ctx, user, update, lang)
	}
	if token := b.awaitingToken(user.ID, update.ChatID); token != "" && !b.dropsQuestion(user.ID, update) {
		return b.handleCollectionReply(ctx, user, update, token, lang)
	}
	return b.handleLinks(ctx, user, update, lang)
}

func (b *Bot) runCommand(ctx context.Context, user User, update ports.TelegramUpdate, lang string) error {
	if commandName(update.Text) == "/channels" {
		return b.commandChannels(ctx, user, update, lang, strings.Fields(update.Text))
	}
	return b.handleCommand(ctx, user, update, lang)
}

func isCommand(text string) bool { return strings.HasPrefix(strings.TrimSpace(text), "/") }

// commandName returns the command at the beginning of a message in lowercase,
// without the name of the bot that Telegram adds in some places: "/sessions" for
// "/Sessions@my_bot add". It is empty for other messages.
func commandName(text string) string {
	if !isCommand(text) {
		return ""
	}
	name, _, _ := strings.Cut(strings.ToLower(strings.Fields(text)[0]), "@")
	return name
}

func (b *Bot) handleLinks(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	lang string,
) error {
	list := app.ParseLinkText(update.Text)
	if list.Empty() {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.no_links"))
	}
	if waiting, err := b.notReady(ctx, update.ChatID, lang); waiting {
		return err
	}
	return b.openLinks(ctx, user, update.ChatID, lang, list)
}

// handleDocument takes a list of links, or the login that comes with /sessions.
// Every other file is first looked at for a login, whatever its name and its
// caption are; only then a caption that is a command counts.
func (b *Bot) handleDocument(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	lang string,
) error {
	document := update.Document
	if commandName(update.Text) == "/sessions" {
		return b.runCommand(ctx, user, update, lang)
	}
	if document.Size > maxTelegramDocumentBytes {
		return b.unreadDocument(ctx, update, lang, "bot.document_size")
	}
	data, err := b.client.Download(ctx, document.ID)
	if err != nil {
		return errors.Join(b.unreadDocument(ctx, update, lang, "bot.document_unread"), err)
	}
	if len(data) > maxTelegramDocumentBytes {
		return b.unreadDocument(ctx, update, lang, "bot.document_size")
	}
	if access.LooksLikeCookies(data) {
		return b.strayLogin(ctx, update, lang)
	}
	if isCommand(update.Text) {
		return b.runCommand(ctx, user, update, lang)
	}
	if !strings.EqualFold(filepath.Ext(document.Name), ".txt") {
		return b.unreadDocument(ctx, update, lang, "bot.document_type")
	}
	// Only now: a login must not stay in the chat because the server waits for its setup.
	if waiting, err := b.notReady(ctx, update.ChatID, lang); waiting {
		return err
	}
	list := app.ParseLinkFile(data)
	switch {
	case list.Empty(), len(list.Links) == 0 && namesCookies(document.Name):
		// The answer to a list repeats what it cannot read. That may be a login.
		return b.unreadDocument(ctx, update, lang, "bot.document_empty")
	case len(list.Links) > 1:
		return b.openList(ctx, user, update.ChatID, lang, list)
	default:
		return b.openLinks(ctx, user, update.ChatID, lang, list)
	}
}

func namesCookies(file string) bool { return strings.Contains(strings.ToLower(file), "cookie") }

// unreadDocument answers a file that the bot cannot use. When its name speaks of
// cookies, the message is deleted; otherwise the user is told what to do in case
// it holds a login.
func (b *Bot) unreadDocument(ctx context.Context, update ports.TelegramUpdate, lang, reason string) error {
	note := b.t(lang, "bot.document_maybe_login")
	if namesCookies(update.Document.Name) {
		note = b.t(lang, "bot.sessions_how") + "\n\n" + b.deleteMessage(ctx, update, lang)
	}
	return b.sendText(ctx, update.ChatID, b.t(lang, reason)+"\n\n"+note)
}
