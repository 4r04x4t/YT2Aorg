package telegram

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const fakeToken = "123456789:fake-token-for-tests" //nolint:gosec // invented test token

func TestLoadTokenSources(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	secureTokenDirectory(t, dir)
	path := filepath.Join(dir, "telegram.token")
	if err := os.WriteFile(path, []byte("file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	token, err := LoadToken(func(key string) string {
		if key == "YT2AORG_TELEGRAM_TOKEN" {
			return fakeToken
		}
		return ""
	}, path)
	if err != nil {
		t.Fatal(err)
	}
	if token != fakeToken {
		t.Fatalf("token = %q, want environment token", token)
	}
	token, err = LoadToken(func(string) string { return "" }, path)
	if err != nil {
		t.Fatal(err)
	}
	if token != "file-token" {
		t.Fatalf("token = %q", token)
	}
}

func TestLoadTokenRejectsMissingAndUnsafePaths(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	secureTokenDirectory(t, dir)
	path := filepath.Join(dir, "telegram.token")
	if err := os.WriteFile(path, []byte("file-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadToken(func(string) string { return "" }, filepath.Join(dir, "absent")); !errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("missing token = %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // test insecure mode
			t.Fatal(err)
		}
		if _, err := LoadToken(func(string) string { return "" }, path); err == nil {
			t.Fatal("readable token file accepted")
		}
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dirAsFile := filepath.Join(dir, "token-dir")
	if err := os.Mkdir(dirAsFile, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadToken(func(string) string { return "" }, dirAsFile); err == nil {
		t.Fatal("directory accepted as token file")
	}
}

func secureTokenDirectory(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- directories need owner traversal
			t.Fatal(err)
		}
	}
}

type fakeBackend struct {
	send          []*tgbot.SendMessageParams
	edits         []*tgbot.EditMessageTextParams
	answers       []*tgbot.AnswerCallbackQueryParams
	file          *models.File
	fileErr       error
	fileLink      string
	apiErr        error
	reject        bool
	immediate     bool
	sendNil       bool
	webhookURL    string
	webhookSecret string
	pollStarted   chan struct{}
	webhookStart  chan struct{}
	deleteCalled  chan struct{}
	startupCalls  atomic.Int32
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		pollStarted:  make(chan struct{}),
		webhookStart: make(chan struct{}),
		deleteCalled: make(chan struct{}),
	}
}

func (f *fakeBackend) SendMessage(_ context.Context, params *tgbot.SendMessageParams) (*models.Message, error) {
	f.send = append(f.send, params)
	if f.sendNil {
		return nil, f.apiErr
	}
	return &models.Message{ID: 42}, f.apiErr
}

func (f *fakeBackend) EditMessageText(_ context.Context, params *tgbot.EditMessageTextParams) (*models.Message, error) {
	f.edits = append(f.edits, params)
	return &models.Message{ID: params.MessageID}, f.apiErr
}

func (f *fakeBackend) AnswerCallbackQuery(_ context.Context, params *tgbot.AnswerCallbackQueryParams) (bool, error) {
	f.answers = append(f.answers, params)
	return true, f.apiErr
}

func (f *fakeBackend) GetFile(context.Context, *tgbot.GetFileParams) (*models.File, error) {
	return f.file, f.fileErr
}

func (f *fakeBackend) FileDownloadLink(*models.File) string {
	return f.fileLink
}

func (f *fakeBackend) Start(ctx context.Context) {
	select {
	case <-f.pollStarted:
	default:
		close(f.pollStarted)
	}
	if f.immediate {
		return
	}
	<-ctx.Done()
}

func (f *fakeBackend) StartWebhook(ctx context.Context) {
	select {
	case <-f.webhookStart:
	default:
		close(f.webhookStart)
	}
	if f.immediate {
		return
	}
	<-ctx.Done()
}

func (f *fakeBackend) WebhookHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
}

func (f *fakeBackend) SetWebhook(_ context.Context, params *tgbot.SetWebhookParams) (bool, error) {
	f.startupCalls.Add(1)
	f.webhookURL = params.URL
	f.webhookSecret = params.SecretToken
	return !f.reject, f.apiErr
}

func (f *fakeBackend) DeleteWebhook(context.Context, *tgbot.DeleteWebhookParams) (bool, error) {
	f.startupCalls.Add(1)
	select {
	case <-f.deleteCalled:
	default:
		close(f.deleteCalled)
	}
	return !f.reject, f.apiErr
}

func TestTelegramClientMapsMessagesAndDocuments(t *testing.T) {
	t.Parallel()

	backend := newFakeBackend()
	backend.file = &models.File{FileID: "doc"}
	fileServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "one\ntwo\n")
	}))
	t.Cleanup(fileServer.Close)
	backend.fileLink = fileServer.URL
	client := newTelegramClient(backend, fakeToken, fileServer.Client(), 32)

	buttons := [][]ports.TelegramButton{{{Text: "Go", CallbackData: "go"}}}
	id, err := client.Send(t.Context(), 123, ports.TelegramMessage{Text: "hello", Buttons: buttons})
	if err != nil {
		t.Fatal(err)
	}
	if id != 42 || len(backend.send) != 1 || backend.send[0].ChatID != int64(123) {
		t.Fatalf("send = id %d calls %+v", id, backend.send)
	}
	markup, ok := backend.send[0].ReplyMarkup.(*models.InlineKeyboardMarkup)
	if !ok || len(markup.InlineKeyboard) != 1 || markup.InlineKeyboard[0][0].CallbackData != "go" {
		t.Fatalf("markup = %#v", backend.send[0].ReplyMarkup)
	}
	if err := client.Edit(t.Context(), 123, 42, ports.TelegramMessage{Text: "edited"}); err != nil {
		t.Fatal(err)
	}
	if err := client.Answer(t.Context(), "callback"); err != nil {
		t.Fatal(err)
	}
	data, err := client.Download(t.Context(), "doc")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "one\ntwo\n" {
		t.Fatalf("download = %q", data)
	}

	backend.apiErr = errors.New("request leaked " + fakeToken)
	if _, err := client.Send(t.Context(), 123, ports.TelegramMessage{Text: "x"}); err == nil ||
		strings.Contains(err.Error(), fakeToken) {
		t.Fatalf("unsafe Telegram error: %v", err)
	}
}

func TestTelegramClientBoundsDownloads(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "123456")
	}))
	t.Cleanup(server.Close)
	backend := newFakeBackend()
	backend.file = &models.File{FileID: "doc"}
	backend.fileLink = server.URL
	client := newTelegramClient(backend, fakeToken, server.Client(), 4)
	if _, err := client.Download(t.Context(), "doc"); !errors.Is(err, ErrDocumentTooLarge) {
		t.Fatalf("large document = %v", err)
	}
	backend.fileErr = errors.New("get file " + fakeToken)
	if _, err := client.Download(t.Context(), "doc"); err == nil ||
		strings.Contains(err.Error(), fakeToken) {
		t.Fatalf("unsafe file error: %v", err)
	}
}

func TestTelegramClientHandlesEmptyAndFailedAPIResponses(t *testing.T) {
	t.Parallel()

	backend := newFakeBackend()
	backend.sendNil = true
	client := newTelegramClient(backend, fakeToken, nil, 0)
	if _, err := client.Send(t.Context(), 1, ports.TelegramMessage{Text: "x"}); err == nil {
		t.Fatal("nil send response accepted")
	}
	backend.sendNil = false
	backend.apiErr = errors.New("API failed with " + fakeToken)
	if err := client.Edit(t.Context(), 1, 2, ports.TelegramMessage{Text: "x"}); err == nil ||
		strings.Contains(err.Error(), fakeToken) {
		t.Fatalf("edit error = %v", err)
	}
	if err := client.Answer(t.Context(), "callback"); err == nil ||
		strings.Contains(err.Error(), fakeToken) {
		t.Fatalf("answer error = %v", err)
	}
	if err := errors.Unwrap(client.safeError("operation", backend.apiErr)); !errors.Is(err, backend.apiErr) {
		t.Fatalf("redacted error does not unwrap: %v", err)
	}

	backend.apiErr = nil
	backend.file = nil
	if _, err := client.Download(t.Context(), "missing"); err == nil {
		t.Fatal("nil file response accepted")
	}
	backend.file = &models.File{FileID: "bad"}
	backend.fileLink = "://bad"
	if _, err := client.Download(t.Context(), "bad"); err == nil {
		t.Fatal("invalid download URL accepted")
	}

	backend.fileLink = "http://example.test"
	client.http = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Body:       io.NopCloser(strings.NewReader("bad")),
		}, nil
	})}
	if _, err := client.Download(t.Context(), "status"); err == nil {
		t.Fatal("HTTP failure accepted")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestTelegramModelConversion(t *testing.T) {
	t.Parallel()

	message := &models.Message{
		ID: 9, Text: "https://example.test", From: &models.User{ID: 7, LanguageCode: "en"},
		Chat:     models.Chat{ID: 7, Type: models.ChatTypePrivate},
		Document: &models.Document{FileID: "file", FileName: "links.txt", FileSize: 12},
	}
	update, ok := telegramUpdate(&models.Update{Message: message})
	if !ok || update.UserID != 7 || update.ChatID != 7 || update.MessageID != 9 ||
		update.Document == nil || update.Document.ID != "file" {
		t.Fatalf("message update = %+v %t", update, ok)
	}
	callback := &models.CallbackQuery{
		ID: "callback", Data: "archive:token", From: models.User{ID: 7, LanguageCode: "hu"},
		Message: models.MaybeInaccessibleMessage{Message: message},
	}
	update, ok = telegramUpdate(&models.Update{CallbackQuery: callback})
	if !ok || update.CallbackID != "callback" || update.CallbackData != "archive:token" ||
		update.CallbackMessageID != 9 || update.LanguageCode != "hu" {
		t.Fatalf("callback update = %+v %t", update, ok)
	}
	if _, ok := telegramUpdate(&models.Update{}); ok {
		t.Fatal("empty update converted")
	}
	if _, ok := telegramUpdate(nil); ok {
		t.Fatal("nil update converted")
	}
}

func TestTelegramRejectsNonPrivateConversions(t *testing.T) {
	t.Parallel()

	message := &models.Message{
		ID: 9, From: &models.User{ID: 7}, Chat: models.Chat{ID: 7, Type: models.ChatTypePrivate},
	}
	group := *message
	group.Chat = models.Chat{ID: -100, Type: models.ChatTypeGroup}
	if _, ok := telegramUpdate(&models.Update{Message: &group}); ok {
		t.Fatal("group update converted")
	}
	foreignPrivate := *message
	foreignPrivate.Chat = models.Chat{ID: 8, Type: models.ChatTypePrivate}
	if _, ok := telegramUpdate(&models.Update{Message: &foreignPrivate}); ok {
		t.Fatal("private chat belonging to another user converted")
	}
	callback := &models.CallbackQuery{
		ID: "callback", From: models.User{ID: 7},
		Message: models.MaybeInaccessibleMessage{Message: message},
	}
	callback.Message.Message = &group
	if _, ok := telegramUpdate(&models.Update{CallbackQuery: callback}); ok {
		t.Fatal("group callback converted")
	}
}

func TestTelegramEditedMessagesAreIgnored(t *testing.T) {
	t.Parallel()

	message := &models.Message{
		ID: 9, Caption: "caption", From: &models.User{ID: 7, LanguageCode: "en"},
		Chat: models.Chat{ID: 7, Type: models.ChatTypePrivate},
	}
	edited := message
	if update, ok := telegramUpdate(&models.Update{EditedMessage: edited}); ok {
		t.Fatalf("edited update = %+v", update)
	}
}

func TestTransportLongPollingAndWebhook(t *testing.T) {
	t.Parallel()

	t.Run("long polling", func(t *testing.T) {
		backend := newFakeBackend()
		transport := newTransport(backend, fakeToken)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- transport.Run(ctx, fakeUpdateHandler{}, RunOptions{})
		}()
		select {
		case <-backend.pollStarted:
		case <-time.After(time.Second):
			t.Fatal("polling did not start")
		}
		select {
		case <-backend.deleteCalled:
		default:
			t.Fatal("old webhook was not deleted")
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})

	t.Run("webhook", func(t *testing.T) {
		backend := newFakeBackend()
		transport := newTransport(backend, fakeToken)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- transport.Run(ctx, fakeUpdateHandler{}, RunOptions{
				PublicURL: "https://bot.example.test/telegram",
				Listen:    "127.0.0.1:0",
			})
		}()
		select {
		case <-backend.webhookStart:
		case <-time.After(time.Second):
			t.Fatal("webhook did not start")
		}
		secret := WebhookSecret(fakeToken)
		if backend.webhookURL != "https://bot.example.test/telegram" ||
			backend.webhookSecret != secret || strings.Contains(secret, fakeToken) {
			t.Fatalf("webhook URL=%q secret=%q", backend.webhookURL, backend.webhookSecret)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestTransportWebhookHandlerGuardsRequests(t *testing.T) {
	t.Parallel()

	transport := newTransport(newFakeBackend(), fakeToken)
	secret := WebhookSecret(fakeToken)
	innerCalls := 0
	handler := transport.webhookHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		innerCalls++
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	tests := []struct {
		name   string
		method string
		secret string
		body   string
		want   int
		inner  int
	}{
		{"method", http.MethodGet, secret, `{"update_id":1}`, http.StatusMethodNotAllowed, 0},
		{"missing secret", http.MethodPost, "", `{"update_id":1}`, http.StatusUnauthorized, 0},
		{"wrong secret", http.MethodPost, "wrong", `{"update_id":1}`, http.StatusUnauthorized, 0},
		{"malformed", http.MethodPost, secret, `{"update_id":`, http.StatusBadRequest, 0},
		{"oversized", http.MethodPost, secret, strings.Repeat("x", maxWebhookBody+1), http.StatusRequestEntityTooLarge, 0},
		{"valid", http.MethodPost, secret, `{"update_id":1}`, http.StatusOK, 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			before := innerCalls
			request := httptest.NewRequest(test.method, "https://example.test/telegram", strings.NewReader(test.body))
			if test.secret != "" {
				request.Header.Set("X-Telegram-Bot-Api-Secret-Token", test.secret)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != test.want {
				t.Fatalf("status = %d, want %d", recorder.Code, test.want)
			}
			if innerCalls-before != test.inner {
				t.Fatalf("inner calls = %d, want %d", innerCalls-before, test.inner)
			}
		})
	}
}

func TestRefusedStartupCallsAreRetried(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		options RunOptions
		change  func(*fakeBackend)
	}{
		{name: "poll rejected", change: func(backend *fakeBackend) { backend.reject = true }},
		{name: "poll API error", change: func(backend *fakeBackend) {
			backend.apiErr = errors.New("network " + fakeToken)
		}},
		{
			name: "webhook rejected", options: RunOptions{PublicURL: "https://example.test/hook"},
			change: func(backend *fakeBackend) { backend.reject = true },
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := newFakeBackend()
			test.change(backend)
			transport := newTransport(backend, fakeToken)
			var logs syncBuffer
			transport.logger = slog.New(slog.NewTextHandler(&logs, nil))
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- transport.Run(ctx, fakeUpdateHandler{}, test.options) }()
			waitFor(t, func() bool { return backend.startupCalls.Load() >= 3 })
			select {
			case err := <-done:
				t.Fatalf("failed startup call stopped the server: %v", err)
			default:
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if text := logs.String(); !strings.Contains(text, "telegram is not available") ||
				strings.Contains(text, fakeToken) {
				t.Fatalf("missing or unsafe startup log: %s", text)
			}
		})
	}
}

func TestTransportHandlesStartupFailuresAndUpdates(t *testing.T) {
	t.Parallel()

	t.Run("nil handler", func(t *testing.T) {
		transport := newTransport(newFakeBackend(), fakeToken)
		if err := transport.Run(t.Context(), nil, RunOptions{}); err == nil {
			t.Fatal("nil handler accepted")
		}
	})

	t.Run("poll stops early", func(t *testing.T) {
		backend := newFakeBackend()
		backend.immediate = true
		transport := newTransport(backend, fakeToken)
		if err := transport.Run(t.Context(), fakeUpdateHandler{}, RunOptions{}); err == nil {
			t.Fatal("unexpected polling stop accepted")
		}
	})

	t.Run("handler failure", func(t *testing.T) {
		backend := newFakeBackend()
		transport := newTransport(backend, fakeToken)
		var logs bytes.Buffer
		transport.logger = slog.New(slog.NewTextHandler(&logs, nil))
		handler := &failOnceUpdateHandler{}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- transport.Run(ctx, handler, RunOptions{})
		}()
		<-backend.pollStarted
		update := &models.Update{Message: &models.Message{
			From: &models.User{ID: 1}, Chat: models.Chat{ID: 1, Type: models.ChatTypePrivate}, Text: "x",
		}}
		transport.handleUpdate(ctx, nil, update)
		select {
		case err := <-done:
			t.Fatalf("handler failure stopped transport: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		transport.handleUpdate(ctx, nil, update)
		if calls := handler.calls.Load(); calls != 2 {
			t.Fatalf("handler calls = %d, want 2", calls)
		}
		if !strings.Contains(logs.String(), "telegram update failed") ||
			strings.Contains(logs.String(), fakeToken) {
			t.Fatalf("unsafe or missing handler log: %s", logs.String())
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})

	t.Run("invalid webhook", func(t *testing.T) {
		transport := newTransport(newFakeBackend(), fakeToken)
		err := transport.Run(t.Context(), fakeUpdateHandler{}, RunOptions{
			PublicURL: "http://example.test",
		})
		if err == nil {
			t.Fatal("insecure webhook URL accepted")
		}
	})

	t.Run("webhook listen error", func(t *testing.T) {
		transport := newTransport(newFakeBackend(), fakeToken)
		err := transport.Run(t.Context(), fakeUpdateHandler{}, RunOptions{
			PublicURL: "https://example.test/hook",
			Listen:    "invalid",
		})
		if err == nil {
			t.Fatal("invalid listen address accepted")
		}
	})
}

func TestNewTransportAndTokenEdgeCases(t *testing.T) {
	t.Parallel()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"Test","username":"test_bot"}}`)
	}))
	t.Cleanup(api.Close)
	transport, err := New(fakeToken, WithServerURL(api.URL))
	if err != nil {
		t.Fatal(err)
	}
	if transport.Client() == nil {
		t.Fatal("transport has no client")
	}
	if _, err := New(""); err == nil {
		t.Fatal("empty token accepted")
	}
	other := newTransport(newFakeBackend(), "other-token")
	if other.Client() == nil {
		t.Fatal("alternate test transport has no client")
	}
	if secret := WebhookSecret(fakeToken); strings.Contains(secret, fakeToken) || secret == WebhookSecret("other") {
		t.Fatalf("unsafe webhook secret %q", secret)
	}

	dir := t.TempDir()
	secureTokenDirectory(t, dir)
	large := filepath.Join(dir, "large")
	if err := os.WriteFile(large, []byte(strings.Repeat("x", maxTokenFileBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadToken(func(string) string { return "" }, large); err == nil {
		t.Fatal("large token file accepted")
	}
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadToken(func(string) string { return "" }, empty); !errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("empty token error = %v", err)
	}
	if _, err := LoadToken(func(string) string { return "" }, ""); !errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("empty path error = %v", err)
	}
}

type fakeUpdateHandler struct{}

func (fakeUpdateHandler) Handle(context.Context, ports.TelegramUpdate) error { return nil }

type failOnceUpdateHandler struct {
	calls atomic.Int32
}

func (h *failOnceUpdateHandler) Handle(context.Context, ports.TelegramUpdate) error {
	if h.calls.Add(1) == 1 {
		return errors.New("handler failed with " + fakeToken)
	}
	return nil
}

var _ ports.TelegramClient = (*telegramClient)(nil)
