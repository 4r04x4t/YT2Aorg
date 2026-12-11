package bot

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func (b *Bot) commandSession(ctx context.Context, user User, update ports.TelegramUpdate, lang string, parts []string) error {
	if len(parts) == 2 && strings.EqualFold(parts[1], "list") {
		return b.listSessions(ctx, user, update.ChatID, lang)
	}
	if len(parts) == 3 && strings.EqualFold(parts[1], "remove") {
		return b.removeSession(ctx, user, update.ChatID, lang, parts[2])
	}
	session, ok := parseSessionCommand(parts, user.ID)
	if !ok || update.Document == nil || !strings.EqualFold(filepath.Ext(update.Document.Name), ".txt") {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.session_usage"))
	}
	if update.Document.Size < 0 || update.Document.Size > maxTelegramDocumentBytes {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.document_size"))
	}
	store, ok := b.store.(interface {
		UpsertSession(context.Context, domain.CookieSession) error
	})
	if !ok {
		return errors.New("cookie session storage is unavailable")
	}
	data, err := b.client.Download(ctx, update.Document.ID)
	if err != nil {
		return err
	}
	if len(data) > maxTelegramDocumentBytes {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.document_size"))
	}
	if _, err := (access.SessionImporter{Store: store, Now: b.Now}).Import(ctx, session, data); err != nil {
		return err
	}
	return b.sendText(ctx, update.ChatID, b.t(lang, "bot.session_imported"))
}

func (b *Bot) listSessions(ctx context.Context, user User, chatID int64, lang string) error {
	store, ok := b.store.(interface {
		ListSessions(context.Context, domain.SessionFilter) ([]domain.CookieSession, error)
	})
	if !ok {
		return errors.New("cookie session storage is unavailable")
	}
	sessions, err := store.ListSessions(ctx, domain.SessionFilter{UserID: user.ID})
	if err != nil {
		return err
	}
	if len(sessions) == 0 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.session_empty"))
	}
	now := b.now()
	for start := 0; start < len(sessions); start += 10 {
		end := min(start+10, len(sessions))
		lines := make([]string, 0, end-start)
		for _, session := range sessions[start:end] {
			line := fmt.Sprintf("%s  %s  %s", botText(session.ID), botText(session.Name), botText(session.Site))
			if session.ChannelID != "" {
				line += "  " + botText(session.ChannelID)
			}
			if !session.ExpiresAt.IsZero() {
				key := "bot.session_expires"
				if !session.ExpiresAt.After(now) {
					key = "bot.session_expired"
				}
				line += "  " + b.t(lang, key, map[string]string{"time": session.ExpiresAt.UTC().Format(time.RFC3339)})
			}
			if session.CooldownUntil.After(now) {
				line += "  " + b.t(lang, "bot.session_cooldown", map[string]string{"time": session.CooldownUntil.UTC().Format(time.RFC3339)})
			}
			lines = append(lines, line)
		}
		if err := b.sendText(ctx, chatID, strings.Join(lines, "\n")); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bot) removeSession(ctx context.Context, user User, chatID int64, lang, id string) error {
	store, ok := b.store.(interface {
		DeleteSession(context.Context, string, int64) error
	})
	if !ok {
		return errors.New("cookie session storage is unavailable")
	}
	err := store.DeleteSession(ctx, id, user.ID)
	if errors.Is(err, domain.ErrAccessNotFound) {
		return b.sendText(ctx, chatID, b.t(lang, "bot.session_missing"))
	}
	if err != nil {
		return err
	}
	return b.sendText(ctx, chatID, b.t(lang, "bot.session_removed"))
}

func parseSessionCommand(parts []string, userID int64) (domain.CookieSession, bool) {
	if len(parts) < 4 || len(parts) > 8 || !strings.EqualFold(parts[1], "add") {
		return domain.CookieSession{}, false
	}
	name := parts[2]
	site, err := domain.NormalizeAccessSite(parts[3])
	if len(name) > 100 || err != nil {
		return domain.CookieSession{}, false
	}
	session := domain.CookieSession{Name: name, Site: site, UserID: userID}
	ok := parseSessionFlags(&session, parts[4:])
	return session, ok
}

func parseSessionFlags(session *domain.CookieSession, flags []string) bool {
	for _, flag := range flags {
		switch {
		case flag == "--age-verified":
			session.AgeVerified = true
		case flag == "--member":
			session.Member = true
		case strings.HasPrefix(flag, "--channel=") && len(flag) > len("--channel="):
			session.ChannelID = strings.TrimPrefix(flag, "--channel=")
		case strings.HasPrefix(flag, "--proxy-id=") && len(flag) > len("--proxy-id="):
			session.ProxyID = strings.TrimPrefix(flag, "--proxy-id=")
		default:
			return false
		}
	}
	return true
}
