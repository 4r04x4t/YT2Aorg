package telegram

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// ErrDocumentTooLarge reports that Telegram returned more document bytes than
// the configured bound.
var ErrDocumentTooLarge = errors.New("telegram document is too large")

const (
	defaultMaxDocument = 1 << 20
	// apiCallTimeout bounds one message or answer, so that an outage does not
	// hold up the job that reports its progress.
	apiCallTimeout = 30 * time.Second
	// maxRetryAfter is the longest rate-limit pause waited for before one more
	// try; a longer one fails the call.
	maxRetryAfter = 10 * time.Second
)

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
	gate    *tokenGate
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
	return &telegramClient{api: api, token: token, http: httpClient, maxFile: maxFile, gate: &tokenGate{}}
}

// call runs one Bot API request, and once more after a short rate limit. Once
// Telegram rejected the token the bot is off and calls do nothing, as on a
// server without a bot; the transport has reported it.
func (c *telegramClient) call(ctx context.Context, operation string, request func(context.Context) error) error {
	if c.gate.isRejected() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, apiCallTimeout)
	defer cancel()
	err := request(ctx)
	var limited *tgbot.TooManyRequestsError
	if errors.As(err, &limited) {
		if pause := time.Duration(limited.RetryAfter) * time.Second; pause <= maxRetryAfter {
			timer := time.NewTimer(pause)
			defer timer.Stop()
			select {
			case <-ctx.Done():
			case <-timer.C:
				err = request(ctx)
			}
		}
	}
	if tokenRejected(err) {
		c.gate.reject()
	}
	return c.safeError(operation, err)
}

// Send sends one plain-text message with an optional inline keyboard.
func (c *telegramClient) Send(
	ctx context.Context,
	chatID int64,
	message ports.TelegramMessage,
) (int64, error) {
	var id int64
	err := c.call(ctx, "send Telegram message", func(ctx context.Context) error {
		sent, err := c.api.SendMessage(ctx, &tgbot.SendMessageParams{
			ChatID:      chatID,
			Text:        message.Text,
			ReplyMarkup: telegramKeyboard(message.Buttons),
		})
		if err != nil {
			return err
		}
		if sent == nil {
			return errors.New("empty response")
		}
		id = int64(sent.ID)
		return nil
	})
	return id, err
}

// Edit replaces an existing message in place. An edit that changes nothing
// succeeds. When the message no longer exists, the error has a MessageGone
// method that returns true.
func (c *telegramClient) Edit(
	ctx context.Context,
	chatID, messageID int64,
	message ports.TelegramMessage,
) error {
	err := c.call(ctx, "edit Telegram message", func(ctx context.Context) error {
		_, err := c.api.EditMessageText(ctx, &tgbot.EditMessageTextParams{
			ChatID:      chatID,
			MessageID:   int(messageID),
			Text:        message.Text,
			ReplyMarkup: telegramKeyboard(message.Buttons),
		})
		return err
	})
	switch {
	case badRequest(err, "message is not modified"):
		return nil
	case badRequest(err, "message to edit not found"), badRequest(err, "message can't be edited"):
		return messageGoneError{err}
	default:
		return err
	}
}

// badRequest reports a request that Telegram refused with text in its
// description; the Bot API has no finer error codes.
func badRequest(err error, text string) bool {
	return errors.Is(err, tgbot.ErrorBadRequest) && strings.Contains(strings.ToLower(err.Error()), text)
}

// messageGoneError marks an edit of a message that no longer exists.
type messageGoneError struct{ error }

// MessageGone reports that a new message must be sent instead.
func (messageGoneError) MessageGone() bool { return true }

// Unwrap returns the Bot API error.
func (e messageGoneError) Unwrap() error { return e.error }

// Answer acknowledges an inline callback query. A query that waited too long,
// for example while the server was down, can no longer be acknowledged; the
// button still works, so that is not an error.
func (c *telegramClient) Answer(ctx context.Context, callbackID string) error {
	err := c.call(ctx, "answer Telegram callback", func(ctx context.Context) error {
		_, err := c.api.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: callbackID,
		})
		return err
	})
	if badRequest(err, "query is too old") {
		return nil
	}
	return err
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
