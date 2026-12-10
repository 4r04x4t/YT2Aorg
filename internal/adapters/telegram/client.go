package telegram

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// ErrDocumentTooLarge reports that Telegram returned more document bytes than
// the configured bound.
var ErrDocumentTooLarge = errors.New("telegram document is too large")

const defaultMaxDocument = 1 << 20

type telegramAPI interface {
	SendMessage(context.Context, *tgbot.SendMessageParams) (*models.Message, error)
	EditMessageText(context.Context, *tgbot.EditMessageTextParams) (*models.Message, error)
	AnswerCallbackQuery(context.Context, *tgbot.AnswerCallbackQueryParams) (bool, error)
	GetFile(context.Context, *tgbot.GetFileParams) (*models.File, error)
	FileDownloadLink(*models.File) string
}

type telegramBackend interface {
	telegramAPI
	Start(context.Context)
	StartWebhook(context.Context)
	WebhookHandler() http.HandlerFunc
	SetWebhook(context.Context, *tgbot.SetWebhookParams) (bool, error)
	DeleteWebhook(context.Context, *tgbot.DeleteWebhookParams) (bool, error)
}

type telegramClient struct {
	api     telegramAPI
	token   string
	http    *http.Client
	maxFile int64
}

func newTelegramClient(
	api telegramAPI,
	token string,
	httpClient *http.Client,
	maxFile int64,
) *telegramClient {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	if maxFile <= 0 {
		maxFile = defaultMaxDocument
	}
	return &telegramClient{api: api, token: token, http: httpClient, maxFile: maxFile}
}

// Send sends one plain-text message with an optional inline keyboard.
func (c *telegramClient) Send(
	ctx context.Context,
	chatID int64,
	message ports.TelegramMessage,
) (int64, error) {
	sent, err := c.api.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:      chatID,
		Text:        message.Text,
		ReplyMarkup: telegramKeyboard(message.Buttons),
	})
	if err != nil {
		return 0, c.safeError("send Telegram message", err)
	}
	if sent == nil {
		return 0, errors.New("send Telegram message: empty response")
	}
	return int64(sent.ID), nil
}

// Edit replaces an existing message in place.
func (c *telegramClient) Edit(
	ctx context.Context,
	chatID, messageID int64,
	message ports.TelegramMessage,
) error {
	_, err := c.api.EditMessageText(ctx, &tgbot.EditMessageTextParams{
		ChatID:      chatID,
		MessageID:   int(messageID),
		Text:        message.Text,
		ReplyMarkup: telegramKeyboard(message.Buttons),
	})
	return c.safeError("edit Telegram message", err)
}

// Answer acknowledges an inline callback query.
func (c *telegramClient) Answer(ctx context.Context, callbackID string) error {
	_, err := c.api.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: callbackID,
	})
	return c.safeError("answer Telegram callback", err)
}

// Download reads one Telegram document with a strict byte limit.
func (c *telegramClient) Download(ctx context.Context, fileID string) ([]byte, error) {
	file, err := c.api.GetFile(ctx, &tgbot.GetFileParams{FileID: fileID})
	if err != nil {
		return nil, c.safeError("find Telegram file", err)
	}
	if file == nil {
		return nil, errors.New("download Telegram file: empty file response")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.api.FileDownloadLink(file), nil)
	if err != nil {
		return nil, c.safeError("download Telegram file", err)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, c.safeError("download Telegram file", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("download Telegram file: HTTP status %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, c.maxFile+1))
	if err != nil {
		return nil, fmt.Errorf("download Telegram file: %w", err)
	}
	if int64(len(data)) > c.maxFile {
		return nil, ErrDocumentTooLarge
	}
	return data, nil
}

func telegramKeyboard(rows [][]ports.TelegramButton) models.ReplyMarkup {
	if len(rows) == 0 {
		return nil
	}
	keyboard := make([][]models.InlineKeyboardButton, len(rows))
	for i, row := range rows {
		keyboard[i] = make([]models.InlineKeyboardButton, len(row))
		for j, button := range row {
			keyboard[i][j] = models.InlineKeyboardButton{
				Text:         button.Text,
				CallbackData: button.CallbackData,
			}
		}
	}
	return &models.InlineKeyboardMarkup{InlineKeyboard: keyboard}
}

func (c *telegramClient) safeError(operation string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, redactedError{cause: err, token: c.token})
}

type redactedError struct {
	cause error
	token string
}

func (e redactedError) Error() string {
	message := e.cause.Error()
	if e.token != "" {
		message = strings.ReplaceAll(message, e.token, "****")
	}
	return message
}

func (e redactedError) Unwrap() error { return e.cause }

var _ ports.TelegramClient = (*telegramClient)(nil)
