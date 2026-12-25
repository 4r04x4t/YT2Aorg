package bot

import (
	"context"
	"errors"
	"strconv"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// commandWeb sends a login link for the web interface. The transport passes on
// private chats only, so nobody else sees it.
func (b *Bot) commandWeb(ctx context.Context, user User, update ports.TelegramUpdate, lang string) error {
	if b.webLink == nil {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.web_off"))
	}
	link, err := b.webLink(ctx, user.ID)
	if errors.Is(err, ErrWebOff) {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.web_off"))
	}
	if err != nil {
		return err
	}
	if err := b.sendText(ctx, update.ChatID, b.t(lang, "bot.web_link", map[string]string{
		"minutes": strconv.Itoa(link.Minutes), "url": link.URL,
	})); err != nil || link.Tunnel == "" {
		return err
	}
	return b.sendText(ctx, update.ChatID, b.t(lang, "bot.web_tunnel", map[string]string{"command": link.Tunnel}))
}
