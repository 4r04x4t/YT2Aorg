package bot

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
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
	} else if token := b.awaitingToken(user.ID, update.ChatID); token != "" {
		err = b.handleCollectionReply(ctx, user, update, token, lang)
	} else if update.Document != nil {
		err = b.handleDocument(ctx, user, update, lang)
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
	urls := extractTelegramLinks(update.Text)
	for _, raw := range urls {
		target, err := links.Parse(raw)
		if err != nil {
			continue
		}
		if !b.reservePreview(user.ID) {
			if err := b.sendText(ctx, update.ChatID, b.t(lang, "bot.preview_limit")); err != nil {
				return err
			}
			continue
		}
		preview, err := b.preview(ctx, user, update.ChatID, target.Canonical, lang)
		if err != nil {
			b.releasePreviewReservation(user.ID)
			key := "bot.preview_failed"
			switch {
			case errors.Is(err, domain.ErrBotCheck):
				key = "bot.preview_blocked"
			case errors.Is(err, domain.ErrAgeRestricted):
				key = "bot.preview_needs_session"
			case errors.Is(err, errTelegramEntriesLimit):
				key = "bot.entries_limit"
			case errors.Is(err, context.DeadlineExceeded):
				key = "bot.preview_timeout"
			case errors.Is(err, domain.ErrLinkNotAllowed):
				key = "bot.link_not_allowed"
			case errors.Is(err, domain.ErrUnsafeLink):
				key = "bot.link_unsafe"
			}
			if sendErr := b.sendText(ctx, update.ChatID,
				b.t(lang, key, map[string]string{"url": botURL(raw)})); sendErr != nil {
				return sendErr
			}
			continue
		}
		message := telegramBoundedMessage(b.previewMessage(lang, preview))
		messageID, err := b.client.Send(ctx, update.ChatID, message)
		if err != nil {
			b.releasePreviewReservation(user.ID)
			return err
		}
		preview.MessageID = messageID
		b.mu.Lock()
		b.previews[preview.Token] = preview
		b.mu.Unlock()
		b.releasePreviewReservation(user.ID)
	}
	return nil
}

func (b *Bot) preview(
	ctx context.Context,
	user User,
	chatID int64,
	sourceURL string,
	lang string,
) (*telegramPreview, error) {
	resolveCtx, cancel := context.WithTimeout(ctx, b.resolveTimeout)
	defer cancel()
	select {
	case b.resolveSlots <- struct{}{}:
		defer func() { <-b.resolveSlots }()
	case <-resolveCtx.Done():
		return nil, resolveCtx.Err()
	}
	if b.urlPolicy != nil {
		if err := b.urlPolicy.Validate(resolveCtx, sourceURL, user.Role == RoleAdmin); err != nil {
			return nil, err
		}
	}
	fetch := b.defaultOptions.Fetch
	if b.previewFetch != nil {
		var err error
		fetch, err = b.previewFetch(resolveCtx, user.ID, sourceURL, fetch)
		if err != nil {
			return nil, err
		}
	}
	entries, err := b.resolver.Entries(resolveCtx, sourceURL, fetch)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("no videos found")
	}
	if len(entries) > b.maxEntries {
		return nil, errTelegramEntriesLimit
	}
	first, err := b.resolver.Probe(resolveCtx, firstURL(entries, sourceURL), fetch)
	if err != nil {
		return nil, err
	}
	token, err := telegramToken()
	if err != nil {
		return nil, err
	}
	return &telegramPreview{
		Token:      token,
		UserID:     user.ID,
		ChatID:     chatID,
		SourceURL:  sourceURL,
		Entries:    append([]ports.Entry(nil), entries...),
		Options:    cloneJobOptions(b.defaultOptions).Durable(),
		Title:      first.Title,
		Site:       telegramSite(first.WebpageURL, first.Extractor),
		Duration:   time.Duration(first.Duration * float64(time.Second)),
		Size:       first.EstimatedSize(),
		VideoCount: len(entries),
		Language:   lang,
		CreatedAt:  b.now(),
	}, nil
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
	lines := strings.Split(string(data), "\n")
	urls := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		urls = append(urls, line)
		if len(urls) >= maxTelegramLinks {
			break
		}
	}
	return b.handleLinks(ctx, user, ports.TelegramUpdate{
		UserID: user.ID, ChatID: update.ChatID, Text: strings.Join(urls, "\n"), LanguageCode: lang,
	}, lang)
}
