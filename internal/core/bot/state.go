package bot

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func (b *Bot) user(id int64) (User, bool) {
	user, ok := b.users[id]
	return user, ok
}

func (b *Bot) language(user User, detected string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if saved := b.languages[user.ID]; saved != "" {
		return saved
	}
	lang := user.Language
	if lang == "" {
		lang = strings.ToLower(strings.SplitN(detected, "-", 2)[0])
	}
	for _, supported := range b.bundle.Languages() {
		if lang == supported {
			b.languages[user.ID] = lang
			return lang
		}
	}
	if detected != "" {
		// A job notification carries no language; keeping the fallback then would
		// fix the language before the user's first message.
		b.languages[user.ID] = i18n.Fallback
	}
	return i18n.Fallback
}

func (b *Bot) jobAccessError(ctx context.Context, chatID int64, lang string, err error) error {
	text, err := b.jobMissingText(lang, err)
	if err != nil {
		return err
	}
	return b.sendText(ctx, chatID, text)
}

func (b *Bot) sendText(ctx context.Context, chatID int64, text string) error {
	return b.sendPages(ctx, chatID, telegramTextPages(text))
}

func (b *Bot) sendPages(ctx context.Context, chatID int64, pages []string) error {
	for _, page := range pages {
		if _, err := b.client.Send(ctx, chatID, ports.TelegramMessage{Text: page}); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bot) editMessage(
	ctx context.Context,
	chatID, messageID int64,
	message ports.TelegramMessage,
) error {
	return b.client.Edit(ctx, chatID, messageID, telegramBoundedMessage(message))
}

// replaceMessage shows the result of a button in place of the message that held
// it, or as a new message when that one cannot be edited. What does not fit one
// message follows in further ones; the buttons stay on the first.
func (b *Bot) replaceMessage(
	ctx context.Context,
	chatID, messageID int64,
	message ports.TelegramMessage,
) error {
	pages := telegramTextPages(message.Text)
	message.Text = pages[0]
	if messageID == 0 || b.client.Edit(ctx, chatID, messageID, message) != nil {
		if _, err := b.client.Send(ctx, chatID, message); err != nil {
			return err
		}
	}
	return b.sendPages(ctx, chatID, pages[1:])
}

func (b *Bot) t(lang, key string, args ...map[string]string) string {
	var values map[string]string
	if len(args) > 0 {
		values = args[0]
	}
	return b.bundle.T(lang, key, values)
}

// setPreviewMessage remembers the message whose buttons belong to a preview.
func (b *Bot) setPreviewMessage(token string, messageID int64) {
	b.mu.Lock()
	b.messages[token] = messageID
	b.mu.Unlock()
}

// prunePreviews forgets the messages and questions of previews that ended.
func (b *Bot) prunePreviews() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for token := range b.messages {
		if !b.intake.Open(token) {
			delete(b.messages, token)
		}
	}
	for key, token := range b.awaiting {
		if !b.intake.Open(token) {
			delete(b.awaiting, key)
		}
	}
}

func (b *Bot) forgetProgress(jobID string) {
	b.mu.Lock()
	delete(b.lastEdit, jobID)
	b.mu.Unlock()
}

// awaitingToken returns the preview whose collection the user is about to type,
// or "" when there is none, so that the message is handled normally.
func (b *Bot) awaitingToken(userID, chatID int64) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := telegramUserChat(userID, chatID)
	token := b.awaiting[key]
	if token != "" && !b.intake.Open(token) {
		delete(b.awaiting, key)
		return ""
	}
	return token
}

// dropsQuestion reports a new link in the place of an answer to the question for a
// collection. The question then ends, and the preview keeps the collection that it has.
func (b *Bot) dropsQuestion(userID int64, update ports.TelegramUpdate) bool {
	if collectionOf(update.Text) != "" || len(app.ParseLinkText(update.Text).Links) == 0 {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.awaiting, telegramUserChat(userID, update.ChatID))
	return true
}

func (b *Bot) now() time.Time {
	return b.Now().UTC()
}

func telegramUserChat(userID, chatID int64) string {
	return strconv.FormatInt(userID, 10) + ":" + strconv.FormatInt(chatID, 10)
}
