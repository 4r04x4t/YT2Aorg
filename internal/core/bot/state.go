package bot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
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

func (b *Bot) ownedJob(ctx context.Context, user User, id string) (domain.Job, error) {
	job, err := b.store.Get(ctx, id)
	if err != nil {
		return domain.Job{}, err
	}
	if !mayManage(user, job) {
		return domain.Job{}, domain.ErrJobNotFound
	}
	return job, nil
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

func (b *Bot) previewFor(userID int64, token string) (*telegramPreview, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prunePreviewsLocked(b.now())
	preview, ok := b.previews[token]
	if !ok || preview.UserID != userID {
		return nil, false
	}
	copy := *preview
	copy.Entries = append([]ports.Entry(nil), preview.Entries...)
	copy.Options = cloneJobOptions(preview.Options)
	return &copy, true
}

// addPreview makes a preview's buttons work. It is called before the message is
// sent, so that even an immediate tap finds the preview.
func (b *Bot) addPreview(preview *telegramPreview) {
	b.mu.Lock()
	b.previews[preview.Token] = preview
	b.mu.Unlock()
}

func (b *Bot) setPreviewMessage(token string, messageID int64) {
	b.mu.Lock()
	if preview := b.previews[token]; preview != nil {
		preview.MessageID = messageID
	}
	b.mu.Unlock()
}

// claimArchiving reports whether the caller may archive the preview. Only the
// first of several quick taps may; a failed attempt gives the claim back.
func (b *Bot) claimArchiving(token string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	preview := b.previews[token]
	if preview == nil || preview.Archiving {
		return false
	}
	preview.Archiving = true
	return true
}

func (b *Bot) releaseArchiving(token string) {
	b.mu.Lock()
	if preview := b.previews[token]; preview != nil {
		preview.Archiving = false
	}
	b.mu.Unlock()
}

// previewFinished reports whether the preview was already archived or cancelled.
func (b *Bot) previewFinished(token string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, finished := b.finished[token]
	return finished
}

// finishPreview forgets a preview that was archived or cancelled.
func (b *Bot) finishPreview(token string) {
	b.mu.Lock()
	b.finished[token] = b.now()
	b.dropPreviewLocked(token)
	b.mu.Unlock()
}

// dropPreview forgets a preview that was never shown.
func (b *Bot) dropPreview(token string) {
	b.mu.Lock()
	b.dropPreviewLocked(token)
	b.mu.Unlock()
}

func (b *Bot) dropPreviewLocked(token string) {
	delete(b.previews, token)
	for key, awaiting := range b.awaiting {
		if awaiting == token {
			delete(b.awaiting, key)
		}
	}
}

func (b *Bot) reservePreview(userID int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prunePreviewsLocked(b.now())
	pending := b.reservations[userID]
	for _, preview := range b.previews {
		if preview.UserID == userID {
			pending++
		}
	}
	if pending >= b.maxPreviews {
		return false
	}
	b.reservations[userID]++
	return true
}

func (b *Bot) prunePreviews() {
	b.mu.Lock()
	b.prunePreviewsLocked(b.now())
	b.mu.Unlock()
}

func (b *Bot) releasePreviewReservation(userID int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reservations[userID] <= 1 {
		delete(b.reservations, userID)
		return
	}
	b.reservations[userID]--
}

func (b *Bot) prunePreviewsLocked(now time.Time) {
	for token, preview := range b.previews {
		if preview.CreatedAt.IsZero() || now.Before(preview.CreatedAt.Add(b.previewTTL)) {
			continue
		}
		b.dropPreviewLocked(token)
	}
	for token, at := range b.finished {
		if !now.Before(at.Add(b.previewTTL)) {
			delete(b.finished, token)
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
	if token != "" && b.previews[token] == nil {
		delete(b.awaiting, key)
		return ""
	}
	return token
}

func (b *Bot) now() time.Time {
	return b.Now().UTC()
}

func telegramUserChat(userID, chatID int64) string {
	return strconv.FormatInt(userID, 10) + ":" + strconv.FormatInt(chatID, 10)
}

func telegramToken() (string, error) {
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("generate Telegram callback token: %w", err)
	}
	return hex.EncodeToString(random[:]), nil
}
