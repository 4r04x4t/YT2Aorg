package telegram

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	tgbot "github.com/go-telegram/bot"
)

const (
	connectBackoffBase = time.Second
	connectBackoffMax  = 5 * time.Minute
	// maxStartupRetryAfter bounds a pause that Telegram asks for at startup.
	maxStartupRetryAfter = time.Hour

	setWebhookOperation = "set webhook"
)

// errTokenRejected reports that Telegram does not know the bot token. Unlike
// an outage, only the operator can fix that.
var errTokenRejected = errors.New("telegram rejected the bot token")

// tokenGate remembers that Telegram rejected the token. The client and the
// transport share it: whichever notices first stops the bot.
type tokenGate struct {
	mu       sync.Mutex
	rejected bool
	stop     context.CancelFunc
}

func (g *tokenGate) isRejected() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.rejected
}

func (g *tokenGate) reject() {
	g.mu.Lock()
	g.rejected = true
	stop := g.stop
	g.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// onReject registers what a rejected token stops, also one rejected before.
func (g *tokenGate) onReject(stop context.CancelFunc) {
	g.mu.Lock()
	g.stop = stop
	rejected := g.rejected
	g.mu.Unlock()
	if rejected {
		stop()
	}
}

// connect repeats one startup call until Telegram accepts it. An outage must
// not stop the server, so every failure is logged and tried again after a
// growing pause. Only a rejected token and a stopping server end it.
func (t *Transport) connect(
	ctx context.Context,
	operation string,
	call func(context.Context) (bool, error),
) error {
	if !wellFormedToken(t.token) {
		return errTokenRejected
	}
	delay := t.backoffBase
	for attempt := 1; ; attempt++ {
		accepted, err := call(ctx)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err == nil && accepted:
			if attempt > 1 {
				t.ensureLogger().InfoContext(ctx, "telegram connection established", "attempts", attempt)
			}
			return nil
		case tokenRejected(err):
			return errTokenRejected
		}
		pause := startupPause(err, delay)
		t.logStartupFailure(ctx, operation, err, "attempt", attempt, "retry_in", pause.String())
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		delay = min(delay*2, t.backoffMax)
	}
}

// logStartupFailure tells an outage from a request that Telegram refused. Only
// the operator can correct the latter, so the log quotes Telegram's answer; to a
// startup call it never holds message contents.
func (t *Transport) logStartupFailure(ctx context.Context, operation string, err error, retry ...any) {
	logger := t.ensureLogger().With("operation", operation).With(retry...)
	if !errors.Is(err, tgbot.ErrorBadRequest) {
		logger.WarnContext(ctx, "telegram is not available; the server keeps running and tries again",
			"reason", failureReason(err), "error_type", fmt.Sprintf("%T", err))
		return
	}
	message := "telegram refused a request; the server keeps running and tries again"
	if operation == setWebhookOperation {
		message = "telegram refused the webhook, so the bot receives no messages; " +
			"check telegram.public_url and restart the server after a change"
	}
	answer := redactedError{cause: err, token: t.token}.Error()
	logger.ErrorContext(ctx, message, "answer", strings.ReplaceAll(answer, WebhookSecret(t.token), "****"))
}

// startupPause is the backoff delay, or longer when Telegram asks for it.
func startupPause(err error, delay time.Duration) time.Duration {
	var limited *tgbot.TooManyRequestsError
	if errors.As(err, &limited) {
		return max(delay, min(time.Duration(limited.RetryAfter)*time.Second, maxStartupRetryAfter))
	}
	return delay
}

func tokenRejected(err error) bool {
	return errors.Is(err, tgbot.ErrorUnauthorized) || errors.Is(err, tgbot.ErrorNotFound)
}

// failureReason names a failure for the log without its text, which can hold
// the token or message contents.
func failureReason(err error) string {
	var (
		limited *tgbot.TooManyRequestsError
		network *url.Error
	)
	switch {
	case errors.As(err, &limited):
		return "rate limited"
	case errors.As(err, &network):
		return "network"
	case errors.Is(err, tgbot.ErrorConflict):
		return "another program uses the same bot token"
	case err == nil, errors.Is(err, tgbot.ErrorBadRequest):
		return "request refused"
	default:
		return "unexpected answer"
	}
}

// wellFormedToken reports whether token can be part of a Bot API URL. Telegram
// would reject any other token, and some could not even be sent.
func wellFormedToken(token string) bool {
	return token != "" && !strings.ContainsFunc(token, func(r rune) bool {
		letter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		digit := r >= '0' && r <= '9'
		return !letter && !digit && r != ':' && r != '_' && r != '-'
	})
}
