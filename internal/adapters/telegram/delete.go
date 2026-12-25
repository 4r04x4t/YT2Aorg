package telegram

import (
	"context"
	"errors"

	tgbot "github.com/go-telegram/bot"
)

// messageDeleter is the part of the Bot API that removes a message.
type messageDeleter interface {
	DeleteMessage(context.Context, *tgbot.DeleteMessageParams) (bool, error)
}

// errNotDeleted reports a message that Telegram kept, for example because it is
// older than two days.
var errNotDeleted = errors.New("telegram did not delete the message")

// Delete removes a message from a private chat, for both sides.
func (c *telegramClient) Delete(ctx context.Context, chatID, messageID int64) error {
	api, ok := c.api.(messageDeleter)
	if !ok || c.gate.isRejected() {
		return errNotDeleted
	}
	return c.call(ctx, "delete Telegram message", func(ctx context.Context) error {
		deleted, err := api.DeleteMessage(ctx, &tgbot.DeleteMessageParams{ChatID: chatID, MessageID: int(messageID)})
		if err == nil && !deleted {
			err = errNotDeleted
		}
		return err
	})
}
