package telegram

import (
	"context"
	"errors"
	"strings"
	"testing"

	tgbot "github.com/go-telegram/bot"
)

const deleteToken = "123456:secret-token"

type deletingAPI struct {
	telegramAPI
	params  *tgbot.DeleteMessageParams
	deleted bool
	err     error
}

func (a *deletingAPI) DeleteMessage(_ context.Context, params *tgbot.DeleteMessageParams) (bool, error) {
	a.params = params
	return a.deleted, a.err
}

func TestDelete(t *testing.T) {
	api := &deletingAPI{deleted: true}
	client := newTelegramClient(api, deleteToken, nil, 0)
	if err := client.Delete(t.Context(), 7, 42); err != nil || api.params.ChatID != int64(7) || api.params.MessageID != 42 {
		t.Errorf("deleted %+v, %v", api.params, err)
	}
	api.deleted = false
	if err := client.Delete(t.Context(), 7, 42); !errors.Is(err, errNotDeleted) {
		t.Errorf("a message that stays: %v", err)
	}
	api.err = errors.New("cannot reach https://api.telegram.org/bot" + deleteToken)
	if err := client.Delete(t.Context(), 7, 42); err == nil || strings.Contains(err.Error(), deleteToken) {
		t.Errorf("failure: %v", err)
	}
	var plain struct{ telegramAPI }
	if err := newTelegramClient(plain, deleteToken, nil, 0).Delete(t.Context(), 7, 42); !errors.Is(err, errNotDeleted) {
		t.Errorf("without the method: %v", err)
	}
}

var _ messageDeleter = (*tgbot.Bot)(nil)
