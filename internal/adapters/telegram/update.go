package telegram

import (
	"github.com/go-telegram/bot/models"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func telegramUpdate(update *models.Update) (ports.TelegramUpdate, bool) {
	if update == nil {
		return ports.TelegramUpdate{}, false
	}
	if update.EditedMessage != nil {
		return ports.TelegramUpdate{}, false
	}
	if update.CallbackQuery != nil {
		callback := update.CallbackQuery
		message := callback.Message.Message
		if message == nil || !isPrivateUserChat(message.Chat, callback.From.ID) {
			return ports.TelegramUpdate{}, false
		}
		converted := ports.TelegramUpdate{
			UserID:            callback.From.ID,
			ChatID:            message.Chat.ID,
			LanguageCode:      callback.From.LanguageCode,
			CallbackID:        callback.ID,
			CallbackData:      callback.Data,
			CallbackMessageID: int64(message.ID),
		}
		return converted, true
	}
	message := update.Message
	if message == nil || message.From == nil || !isPrivateUserChat(message.Chat, message.From.ID) {
		return ports.TelegramUpdate{}, false
	}
	converted := ports.TelegramUpdate{
		UserID:       message.From.ID,
		ChatID:       message.Chat.ID,
		LanguageCode: message.From.LanguageCode,
		MessageID:    message.ID,
		Text:         message.Text,
	}
	if converted.Text == "" {
		converted.Text = message.Caption
	}
	if message.Document != nil {
		converted.Document = &ports.TelegramDocument{
			ID:   message.Document.FileID,
			Name: message.Document.FileName,
			Size: message.Document.FileSize,
		}
	}
	return converted, true
}

func isPrivateUserChat(chat models.Chat, userID int64) bool {
	return chat.Type == models.ChatTypePrivate && chat.ID == userID
}
