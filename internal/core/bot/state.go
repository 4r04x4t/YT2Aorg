package bot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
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
	b.languages[user.ID] = i18n.Fallback
	return i18n.Fallback
}

func (b *Bot) ownedJob(ctx context.Context, user User, id string) (domain.Job, error) {
	job, err := b.store.Get(ctx, id)
	if err != nil {
		return domain.Job{}, err
	}
	if user.Role != RoleAdmin && job.UserID != user.ID {
		return domain.Job{}, domain.ErrJobNotFound
	}
	return job, nil
}

func (b *Bot) jobAccessError(ctx context.Context, chatID int64, lang string, err error) error {
	if errors.Is(err, domain.ErrJobNotFound) {
		return b.sendText(ctx, chatID, b.t(lang, "bot.job_missing"))
	}
	return err
}

func (b *Bot) sendText(ctx context.Context, chatID int64, text string) error {
	for _, page := range telegramTextPages(text) {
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

func (b *Bot) deletePreview(token string) {
	b.mu.Lock()
	b.prunePreviewsLocked(b.now())
	delete(b.previews, token)
	b.mu.Unlock()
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
		delete(b.previews, token)
		for key, awaiting := range b.awaiting {
			if awaiting == token {
				delete(b.awaiting, key)
			}
		}
	}
}

func (b *Bot) forgetProgress(jobID string) {
	b.mu.Lock()
	delete(b.lastEdit, jobID)
	b.mu.Unlock()
}

func (b *Bot) awaitingToken(userID, chatID int64) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.awaiting[telegramUserChat(userID, chatID)]
}

func (b *Bot) clearAwaiting(userID, chatID int64) {
	b.mu.Lock()
	delete(b.awaiting, telegramUserChat(userID, chatID))
	b.mu.Unlock()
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
