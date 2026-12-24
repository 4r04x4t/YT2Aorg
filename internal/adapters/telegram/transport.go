package telegram

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// UpdateHandler processes a converted Telegram update.
type UpdateHandler interface {
	Handle(context.Context, ports.TelegramUpdate) error
}

// RunOptions select long polling or webhook mode.
type RunOptions struct {
	// PublicURL enables webhook mode when non-empty.
	PublicURL string
	// Listen is the local webhook server address.
	Listen string
}

type newOptions struct {
	serverURL string
	logger    *slog.Logger
}

const maxWebhookBody = 1 << 20

// Option configures the Telegram Bot API transport.
type Option func(*newOptions)

// WithServerURL points the adapter at a compatible Bot API server, primarily
// for isolated tests or a self-hosted Bot API endpoint.
func WithServerURL(serverURL string) Option {
	return func(options *newOptions) { options.serverURL = serverURL }
}

// WithLogger configures structured logging for transport and update failures.
func WithLogger(logger *slog.Logger) Option {
	return func(options *newOptions) { options.logger = logger }
}

// Transport owns the Telegram client, long-poll/webhook runtime and webhook
// secret verification.
type Transport struct {
	backend telegramBackend
	client  ports.TelegramClient
	token   string
	logger  *slog.Logger
	gate    *tokenGate
	// backoffBase and backoffMax pace startup retries.
	backoffBase time.Duration
	backoffMax  time.Duration

	mu      sync.Mutex
	handler UpdateHandler
}

// New creates a Telegram transport. It makes no request, so Telegram may be
// down; Run connects. The bot token is held only in process memory and the
// Telegram webhook secret is derived from it.
func New(token string, options ...Option) (*Transport, error) {
	if token == "" {
		return nil, errors.New("telegram bot token is empty")
	}
	settings := newOptions{}
	for _, option := range options {
		option(&settings)
	}
	transport := &Transport{
		token:       token,
		logger:      settings.logger,
		backoffBase: connectBackoffBase,
		backoffMax:  connectBackoffMax,
	}
	transport.ensureLogger()
	botOptions := []tgbot.Option{
		tgbot.WithSkipGetMe(),
		tgbot.WithWebhookSecretToken(WebhookSecret(token)),
		tgbot.WithDefaultHandler(transport.handleUpdate),
		tgbot.WithErrorsHandler(transport.workerFailed),
	}
	if settings.serverURL != "" {
		botOptions = append(botOptions, tgbot.WithServerURL(settings.serverURL))
	}
	backend, err := tgbot.New(token, botOptions...)
	if err != nil {
		return nil, fmt.Errorf("create Telegram client: %w", redactedError{cause: err, token: token})
	}
	transport.setBackend(backend, &http.Client{Timeout: 30 * time.Second})
	return transport, nil
}

func (t *Transport) setBackend(backend telegramBackend, httpClient *http.Client) {
	client := newTelegramClient(backend, t.token, httpClient, defaultMaxDocument)
	t.backend, t.client, t.gate = backend, client, client.gate
}

// workerFailed receives the errors of the running bot, which retries by itself.
// Only a token that Telegram no longer accepts ends the run.
func (t *Transport) workerFailed(err error) {
	if tokenRejected(err) {
		t.gate.reject()
		return
	}
	t.ensureLogger().Error(
		"telegram worker failed",
		"reason", failureReason(err),
		"error_type", fmt.Sprintf("%T", err),
	)
}

// Client returns the transport's small bot API used by the core use case.
func (t *Transport) Client() ports.TelegramClient { return t.client }

// Run receives Telegram updates until ctx is cancelled. Long polling is used
// when PublicURL is empty; webhook mode registers and verifies the secret
// header through go-telegram/bot. An outage at startup is retried. When Telegram
// rejects the token, Run logs that once, turns the bot off and returns nil, so
// that the rest of the server keeps running.
func (t *Transport) Run(ctx context.Context, handler UpdateHandler, options RunOptions) error {
	if handler == nil {
		return errors.New("telegram update handler is nil")
	}
	t.mu.Lock()
	t.handler = handler
	t.mu.Unlock()
	run := t.runPolling
	if options.PublicURL != "" {
		run = func(ctx context.Context) error { return t.runWebhook(ctx, options) }
	}
	err := run(ctx)
	switch {
	case errors.Is(err, errTokenRejected):
		t.gate.reject()
		t.ensureLogger().Error("telegram bot is off: Telegram rejected the bot token; " +
			"get a valid token from BotFather, store it and restart the server")
		return nil
	case ctx.Err() != nil && errors.Is(err, ctx.Err()):
		return nil
	default:
		return err
	}
}

func (t *Transport) runPolling(ctx context.Context) error {
	err := t.connect(ctx, "delete webhook", func(ctx context.Context) (bool, error) {
		return t.backend.DeleteWebhook(ctx, &tgbot.DeleteWebhookParams{})
	})
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	t.gate.onReject(cancel)
	t.backend.Start(runCtx)
	switch {
	case t.gate.isRejected():
		return errTokenRejected
	case ctx.Err() == nil:
		return errors.New("telegram long polling stopped")
	default:
		return nil
	}
}

func (t *Transport) runWebhook(ctx context.Context, options RunOptions) error {
	parsed, err := url.Parse(options.PublicURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return errors.New("telegram webhook URL must be https without credentials")
	}
	server, listener, err := t.prepareWebhook(ctx, options)
	if err != nil {
		return err
	}
	return t.waitWebhook(ctx, server, listener)
}

func (t *Transport) prepareWebhook(
	ctx context.Context,
	options RunOptions,
) (*http.Server, net.Listener, error) {
	listen := options.Listen
	if listen == "" {
		listen = "127.0.0.1:8090"
	}
	err := t.connect(ctx, setWebhookOperation, func(ctx context.Context) (bool, error) {
		return t.backend.SetWebhook(ctx, &tgbot.SetWebhookParams{
			URL:         options.PublicURL,
			SecretToken: WebhookSecret(t.token),
		})
	})
	if err != nil {
		return nil, nil, err
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, nil, fmt.Errorf("listen for Telegram webhook: %w", err)
	}
	server := &http.Server{
		Handler:           t.webhookHandler(t.backend.WebhookHandler()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	return server, listener, nil
}

func (t *Transport) webhookHandler(next http.Handler) http.Handler {
	secret := []byte(WebhookSecret(t.token))
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			refuseRequest(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		provided := []byte(request.Header.Get("X-Telegram-Bot-Api-Secret-Token"))
		if subtle.ConstantTimeCompare(provided, secret) != 1 {
			refuseRequest(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if request.ContentLength > maxWebhookBody {
			refuseRequest(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		body := http.MaxBytesReader(w, request.Body, maxWebhookBody)
		data, err := io.ReadAll(body)
		_ = body.Close()
		var maxBytes *http.MaxBytesError
		switch {
		case errors.As(err, &maxBytes):
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		case err != nil:
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		var update models.Update
		if err := json.Unmarshal(data, &update); err != nil || update.ID <= 0 {
			http.Error(w, "invalid update", http.StatusBadRequest)
			return
		}
		request.Body = io.NopCloser(bytes.NewReader(data))
		request.ContentLength = int64(len(data))
		next.ServeHTTP(w, request)
	})
}

// refuseRequest answers without waiting for the rest of the body, which an
// unauthorized client could hold back to keep the connection open.
func refuseRequest(w http.ResponseWriter, message string, status int) {
	w.Header().Set("Connection", "close")
	http.Error(w, message, status)
}

func (t *Transport) waitWebhook(ctx context.Context, server *http.Server, listener net.Listener) error {
	runCtx, cancel := context.WithCancel(ctx)
	botDone := make(chan struct{})
	serverDone := make(chan error, 1)
	t.gate.onReject(cancel)
	go func() {
		defer close(botDone)
		t.backend.StartWebhook(runCtx)
	}()
	go func() {
		serverDone <- server.Serve(listener)
	}()

	var runErr error
	select {
	case <-ctx.Done():
	case <-botDone:
		switch {
		case t.gate.isRejected():
			runErr = errTokenRejected
		case ctx.Err() == nil:
			runErr = errors.New("telegram webhook worker stopped")
		}
	case serveErr := <-serverDone:
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			runErr = fmt.Errorf("serve Telegram webhook: %w", serveErr)
		}
	}
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		runErr = errors.Join(runErr, fmt.Errorf("stop Telegram webhook server: %w", err), server.Close())
	}
	<-botDone
	return runErr
}

func (t *Transport) handleUpdate(ctx context.Context, _ *tgbot.Bot, update *models.Update) {
	converted, ok := telegramUpdate(update)
	if !ok {
		return
	}
	t.mu.Lock()
	handler := t.handler
	t.mu.Unlock()
	if handler == nil {
		return
	}
	if err := handler.Handle(ctx, converted); err != nil {
		t.ensureLogger().ErrorContext(
			ctx,
			"telegram update failed",
			"error_type", fmt.Sprintf("%T", err),
		)
	}
}

func newTransport(backend telegramBackend, token string) *Transport {
	transport := &Transport{token: token, backoffBase: time.Millisecond, backoffMax: 5 * time.Millisecond}
	transport.setBackend(backend, &http.Client{Timeout: 5 * time.Second})
	return transport
}

func (t *Transport) ensureLogger() *slog.Logger {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.logger == nil {
		t.logger = slog.Default()
	}
	return t.logger
}
