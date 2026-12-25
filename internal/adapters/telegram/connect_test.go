package telegram

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	apiTrue         = `{"ok":true,"result":true}`
	apiUnauthorized = `{"ok":false,"error_code":401,"description":"Unauthorized"}`
	apiLimited      = `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":0}}`
	apiServerError  = `{"ok":false,"error_code":500,"description":"Internal Server Error"}`
	apiMessage      = `{"ok":true,"result":{"message_id":7,"date":1,"chat":{"id":1,"type":"private"}}}`
	apiUpdate       = `{"ok":true,"result":[{"update_id":1,"message":{"message_id":1,"date":1,` +
		`"from":{"id":1,"is_bot":false,"first_name":"T"},"chat":{"id":1,"type":"private"},"text":"/start"}}]}`
)

// syncBuffer collects logs that several goroutines write.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatal("condition was not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

// fakeAPI is a Bot API server that answers each method from a list; the last
// answer repeats. An answer of "drop" closes the connection without a reply.
type fakeAPI struct {
	mu      sync.Mutex
	answers map[string][]string
	calls   atomic.Int32
}

func (a *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.calls.Add(1)
	_, _ = io.Copy(io.Discard, r.Body) // lets the server notice a closed connection
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	a.mu.Lock()
	answers := a.answers[method]
	answer := apiTrue
	if len(answers) > 0 {
		answer = answers[0]
	}
	if len(answers) > 1 {
		a.answers[method] = answers[1:]
	}
	a.mu.Unlock()
	switch answer {
	case "drop":
		panic(http.ErrAbortHandler)
	case "hang":
		<-r.Context().Done()
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, answer)
}

type countingHandler struct{ calls atomic.Int32 }

func (h *countingHandler) Handle(context.Context, ports.TelegramUpdate) error {
	h.calls.Add(1)
	return nil
}

func transportFor(t *testing.T, token string, answers map[string][]string) (*Transport, *fakeAPI, *syncBuffer) {
	t.Helper()
	api := &fakeAPI{answers: answers}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	logs := &syncBuffer{}
	transport, err := New(token, WithServerURL(server.URL),
		WithLogger(slog.New(slog.NewTextHandler(logs, nil))))
	if err != nil {
		t.Fatalf("creating the transport needs Telegram: %v", err)
	}
	transport.backoffBase, transport.backoffMax = time.Millisecond, 5*time.Millisecond
	return transport, api, logs
}

func runTransport(t *testing.T, transport *Transport, handler UpdateHandler, options RunOptions) (stop func() error, done <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { result <- transport.Run(ctx, handler, options) }()
	return func() error {
		cancel()
		return <-result
	}, result
}

func TestRunSurvivesAnOutageAtStartup(t *testing.T) {
	t.Parallel()

	outage := []string{"drop", apiServerError, "<html>gateway error</html>", apiLimited, apiTrue}
	for _, test := range []struct {
		name    string
		options RunOptions
		answers map[string][]string
		up      func(*countingHandler, string) bool
	}{
		{
			name:    "long polling",
			answers: map[string][]string{"deleteWebhook": outage, "getUpdates": {apiUpdate, "hang"}},
			up:      func(handler *countingHandler, _ string) bool { return handler.calls.Load() == 1 },
		},
		{
			name:    "webhook",
			options: RunOptions{PublicURL: "https://bot.example.test/hook", Listen: "127.0.0.1:0"},
			answers: map[string][]string{"setWebhook": outage},
			up: func(_ *countingHandler, logs string) bool {
				return strings.Contains(logs, "telegram connection established")
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			transport, _, logs := transportFor(t, fakeToken, test.answers)
			handler := &countingHandler{}
			stop, done := runTransport(t, transport, handler, test.options)
			waitFor(t, func() bool {
				select {
				case err := <-done:
					t.Fatalf("outage stopped the bot: %v", err)
				default:
				}
				return test.up(handler, logs.String())
			})
			if err := stop(); err != nil {
				t.Fatal(err)
			}
			text := logs.String()
			if got := strings.Count(text, "telegram is not available"); got != 4 {
				t.Errorf("logged %d failures, want 4: %s", got, text)
			}
			for _, reason := range []string{"network", "rate limited", "unexpected answer"} {
				if !strings.Contains(text, reason) {
					t.Errorf("log lacks reason %q: %s", reason, text)
				}
			}
			if strings.Contains(text, fakeToken) || strings.Contains(text, "gateway") {
				t.Errorf("log holds the token or a response body: %s", text)
			}
		})
	}
}

// Telegram answered, so this is no outage: only the operator can correct the
// setting, and needs to read what is wrong with it.
func TestRefusedStartupCallNamesTheCause(t *testing.T) {
	t.Parallel()

	refusal := func(text string) string {
		return `{"ok":false,"error_code":400,"description":"Bad Request: ` + text + `"}`
	}
	const ports = "bad webhook: Webhook can be set up only on ports 80, 88, 443 or 8443"
	for _, test := range []struct {
		name    string
		options RunOptions
		method  string
		answer  string
		want    []string
	}{
		{
			name: "webhook", method: "setWebhook", answer: refusal(ports),
			options: RunOptions{PublicURL: "https://bot.example.test:8090/hook", Listen: "127.0.0.1:0"},
			want:    []string{"telegram refused the webhook", "telegram.public_url", ports},
		},
		{
			name: "secrets in the answer", method: "setWebhook",
			answer:  refusal("no " + fakeToken + " and " + WebhookSecret(fakeToken)),
			options: RunOptions{PublicURL: "https://bot.example.test/hook", Listen: "127.0.0.1:0"},
			want:    []string{"telegram refused the webhook", "no **** and ****"},
		},
		{
			name: "long polling", method: "deleteWebhook", answer: refusal("some reason"),
			want: []string{"telegram refused a request", "some reason"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			transport, _, logs := transportFor(t, fakeToken, map[string][]string{
				test.method: {test.answer, test.answer, apiTrue}, "getUpdates": {"hang"},
			})
			stop, _ := runTransport(t, transport, fakeUpdateHandler{}, test.options)
			waitFor(t, func() bool { return strings.Contains(logs.String(), "telegram connection established") })
			if err := stop(); err != nil {
				t.Fatal(err)
			}
			text := logs.String()
			for _, part := range test.want {
				if strings.Count(text, part) != 2 {
					t.Errorf("log does not say %q twice: %s", part, text)
				}
			}
			for _, part := range []string{"not available", fakeToken, WebhookSecret(fakeToken)} {
				if strings.Contains(text, part) {
					t.Errorf("log holds %q: %s", part, text)
				}
			}
		})
	}
}

func TestRunStopsWhileWaitingForTelegram(t *testing.T) {
	t.Parallel()

	transport, _, logs := transportFor(t, fakeToken, map[string][]string{"deleteWebhook": {apiServerError}})
	transport.backoffBase = time.Hour
	stop, _ := runTransport(t, transport, fakeUpdateHandler{}, RunOptions{})
	waitFor(t, func() bool { return strings.Contains(logs.String(), "retry_in=1h0m0s") })
	if err := stop(); err != nil {
		t.Fatalf("stopping during the pause: %v", err)
	}
}

func TestRejectedTokenTurnsOnlyTheBotOff(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		token   string
		options RunOptions
		answers map[string][]string
		send    bool
	}{
		{name: "at startup", token: fakeToken, answers: map[string][]string{"deleteWebhook": {apiUnauthorized}}},
		{name: "unknown bot", token: fakeToken, answers: map[string][]string{
			"deleteWebhook": {`{"ok":false,"error_code":404,"description":"Not Found"}`},
		}},
		{name: "malformed", token: "not a/token", answers: nil},
		{name: "while polling", token: fakeToken, answers: map[string][]string{"getUpdates": {apiUnauthorized}}},
		{
			name: "webhook", token: fakeToken, answers: map[string][]string{"setWebhook": {apiUnauthorized}},
			options: RunOptions{PublicURL: "https://bot.example.test/hook", Listen: "127.0.0.1:0"},
		},
		{
			name: "while sending", token: fakeToken, send: true,
			answers: map[string][]string{"getUpdates": {"hang"}, "sendMessage": {apiUnauthorized}},
		},
		{
			name: "while sending in webhook mode", token: fakeToken, send: true,
			answers: map[string][]string{"sendMessage": {apiUnauthorized}},
			options: RunOptions{PublicURL: "https://bot.example.test/hook", Listen: "127.0.0.1:0"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			transport, api, logs := transportFor(t, test.token, test.answers)
			_, done := runTransport(t, transport, fakeUpdateHandler{}, test.options)
			if test.send {
				_, _ = transport.Client().Send(t.Context(), 1, ports.TelegramMessage{Text: "x"})
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("a rejected token must not stop the server: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the bot keeps running with a rejected token")
			}
			calls := api.calls.Load()
			if id, err := transport.Client().Send(t.Context(), 1, ports.TelegramMessage{Text: "x"}); id != 0 || err != nil {
				t.Errorf("send after rejection = %d, %v", id, err)
			}
			if api.calls.Load() != calls {
				t.Error("the bot still calls Telegram")
			}
			if text := logs.String(); strings.Count(text, "level=ERROR") != 1 ||
				!strings.Contains(text, "telegram bot is off") || strings.Contains(text, test.token) {
				t.Errorf("rejection is not reported exactly once: %s", text)
			}
		})
	}
}

func TestStartupPauseHonoursRetryAfter(t *testing.T) {
	t.Parallel()

	limited := func(seconds int) error {
		return fmt.Errorf("wrapped: %w", &tgbot.TooManyRequestsError{RetryAfter: seconds})
	}
	for _, test := range []struct {
		err  error
		want time.Duration
	}{
		{errors.New("outage"), 2 * time.Second},
		{limited(1), 2 * time.Second},
		{limited(30), 30 * time.Second},
		{limited(1 << 30), maxStartupRetryAfter},
	} {
		if got := startupPause(test.err, 2*time.Second); got != test.want {
			t.Errorf("pause after %v = %s, want %s", test.err, got, test.want)
		}
	}
}

func TestWorkerFailuresAreLoggedWithoutText(t *testing.T) {
	t.Parallel()

	transport, _, logs := transportFor(t, fakeToken, nil)
	transport.workerFailed(fmt.Errorf("%w, message text", tgbot.ErrorConflict))
	if text := logs.String(); !strings.Contains(text, "another program uses the same bot token") ||
		strings.Contains(text, "message text") {
		t.Fatalf("worker log = %s", text)
	}
}

// scriptedAPI fails the first calls of the client's requests.
type scriptedAPI struct {
	*fakeBackend
	errs  []error
	calls int
}

func (s *scriptedAPI) next() error {
	s.calls++
	if len(s.errs) == 0 {
		return nil
	}
	err := s.errs[0]
	s.errs = s.errs[1:]
	return err
}

func (s *scriptedAPI) SendMessage(context.Context, *tgbot.SendMessageParams) (*models.Message, error) {
	return &models.Message{ID: 42}, s.next()
}

func (s *scriptedAPI) EditMessageText(context.Context, *tgbot.EditMessageTextParams) (*models.Message, error) {
	return nil, s.next()
}

func (s *scriptedAPI) AnswerCallbackQuery(context.Context, *tgbot.AnswerCallbackQueryParams) (bool, error) {
	return true, s.next()
}

func TestClientUnderstandsBotAPIErrors(t *testing.T) {
	t.Parallel()

	bad := func(text string) error { return fmt.Errorf("%w, Bad Request: %s", tgbot.ErrorBadRequest, text) }
	edit := func(client *telegramClient) error { return client.Edit(t.Context(), 1, 2, ports.TelegramMessage{}) }
	send := func(client *telegramClient) error {
		_, err := client.Send(t.Context(), 1, ports.TelegramMessage{})
		return err
	}
	answer := func(client *telegramClient) error { return client.Answer(t.Context(), "id") }
	for _, test := range []struct {
		name  string
		errs  []error
		call  func(*telegramClient) error
		fails bool
		gone  bool
		calls int
	}{
		{name: "unchanged message", errs: []error{bad("message is not modified")}, call: edit, calls: 1},
		{name: "deleted message", errs: []error{bad("message to edit not found")}, call: edit, fails: true, gone: true, calls: 1},
		{name: "other edit error", errs: []error{errors.New("timeout")}, call: edit, fails: true, calls: 1},
		{name: "late answer", errs: []error{bad("query is too old and response timeout expired")}, call: answer, calls: 1},
		{name: "refused answer", errs: []error{bad("something else")}, call: answer, fails: true, calls: 1},
		{name: "short rate limit", errs: []error{&tgbot.TooManyRequestsError{}}, call: send, calls: 2},
		{name: "long rate limit", errs: []error{&tgbot.TooManyRequestsError{RetryAfter: 600}}, call: send, fails: true, calls: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			api := &scriptedAPI{fakeBackend: newFakeBackend(), errs: test.errs}
			err := test.call(newTelegramClient(api, fakeToken, nil, 0))
			if (err != nil) != test.fails {
				t.Fatalf("error = %v, want failure %t", err, test.fails)
			}
			var gone interface{ MessageGone() bool }
			if got := errors.As(err, &gone) && gone.MessageGone(); got != test.gone {
				t.Errorf("message gone = %t, want %t", got, test.gone)
			}
			if api.calls != test.calls {
				t.Errorf("calls = %d, want %d", api.calls, test.calls)
			}
		})
	}
}

func TestOldButtonsReachTheBot(t *testing.T) {
	t.Parallel()

	query := func(message models.MaybeInaccessibleMessage) *models.Update {
		return &models.Update{CallbackQuery: &models.CallbackQuery{
			ID: "q", From: models.User{ID: 5}, Data: "archive:token", Message: message,
		}}
	}
	private := models.Chat{ID: 5, Type: models.ChatTypePrivate}
	update, ok := telegramUpdate(query(models.MaybeInaccessibleMessage{
		InaccessibleMessage: &models.InaccessibleMessage{Chat: private, MessageID: 9},
	}))
	if !ok || update.ChatID != 5 || update.CallbackMessageID != 9 || update.CallbackData != "archive:token" {
		t.Fatalf("old button = %+v, %t", update, ok)
	}
	for _, message := range []models.MaybeInaccessibleMessage{
		{},
		{InaccessibleMessage: &models.InaccessibleMessage{Chat: models.Chat{ID: 6, Type: models.ChatTypePrivate}}},
	} {
		if _, ok := telegramUpdate(query(message)); ok {
			t.Errorf("accepted a button outside the user's private chat: %+v", message)
		}
	}
}

// A client that announces a body and never sends it must get its refusal at
// once and must not hold the connection.
func TestWebhookRefusesWithoutWaitingForTheBody(t *testing.T) {
	t.Parallel()

	transport := newTransport(newFakeBackend(), fakeToken)
	server, listener, err := transport.prepareWebhook(t.Context(), RunOptions{
		PublicURL: "https://bot.example.test/hook", Listen: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if server.ReadTimeout <= 0 {
		t.Error("a held-back body has no time limit")
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	connection, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if err := connection.SetDeadline(time.Now().Add(server.ReadTimeout / 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(connection,
		"POST / HTTP/1.1\r\nHost: bot\r\nContent-Length: 1000\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(connection), nil)
	if err != nil {
		t.Fatalf("no reply while the body is missing: %v", err)
	}
	if response.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", response.StatusCode)
	}
	_ = response.Body.Close()
	_ = connection.Close()
	if err := server.Close(); err != nil {
		t.Error(err)
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		t.Error(err)
	}
}
