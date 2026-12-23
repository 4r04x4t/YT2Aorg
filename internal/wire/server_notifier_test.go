package wire

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	telegramadapter "github.com/4r04x4t/YT2Aorg/internal/adapters/telegram"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	corebot "github.com/4r04x4t/YT2Aorg/internal/core/bot"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// TestDefaultServerFinishesJobsWithAndWithoutTelegram runs one job to its
// terminal state through the real server assembly. No yt-dlp is installed, so
// the job fails before any network request, on every platform.
func TestDefaultServerFinishesJobsWithAndWithoutTelegram(t *testing.T) {
	admin := []config.TelegramUser{{ID: 1, Role: corebot.RoleAdmin}}
	for _, test := range []struct {
		name         string
		users        []config.TelegramUser
		token        string
		wantMessages int32
	}{
		{name: "telegram not configured"},
		{name: "users without a token", users: admin},
		{name: "bot enabled", users: admin, token: "123456789:test-token", wantMessages: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			apiURL, messages := fakeTelegramAPI(t)
			dispatcher, store := dispatcherForTest(t, apiURL, test.token, test.users)
			job, err := store.Enqueue(t.Context(), domain.Job{
				URL: "https://example.test/video", Kind: domain.JobVideo, UserID: 1, ChatID: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- dispatcher(ctx) }()
			waitUntil(ctx, t, done, func() bool {
				current, err := store.Get(ctx, job.ID)
				return err == nil && current.State == domain.JobFailed && messages.Load() >= test.wantMessages
			})
			cancel()
			if err := <-done; err != nil {
				t.Fatalf("dispatcher: %v", err)
			}
			if got := messages.Load(); got != test.wantMessages {
				t.Errorf("sent %d messages, want %d", got, test.wantMessages)
			}
		})
	}
}

// fakeTelegramAPI counts the messages a bot sends.
func fakeTelegramAPI(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	messages := &atomic.Int32{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			messages.Add(1)
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":7,"date":1,"chat":{"id":1,"type":"private"}}}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"Test","username":"test_bot"}}`)
	}))
	t.Cleanup(api.Close)
	return api.URL, messages
}

// dispatcherForTest builds the default server with one worker and returns that
// worker and the job store.
func dispatcherForTest(
	t *testing.T, apiURL, token string, users []config.TelegramUser,
) (ServerComponent, *sqlstore.Store) {
	t.Helper()
	sys, _ := testSystem(t)
	getenv := sys.Getenv
	sys.Getenv = func(key string) string {
		if key == "YT2AORG_TELEGRAM_TOKEN" {
			return token
		}
		return getenv(key)
	}
	sys.TelegramOptions = []telegramadapter.Option{telegramadapter.WithServerURL(apiURL)}
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Telegram.Users = users
	cfg.Server.MaxAttempts = 1
	cfg.Server.Poll = config.Duration(5 * time.Millisecond)
	cfg.RateLimit.SleepMin, cfg.RateLimit.SleepMax = 0, 0
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	components, closer, err := w.buildDefaultServer(t.Context(), cfg, paths, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closer.Close() })
	store, ok := closer.(*sqlstore.Store)
	if !ok {
		t.Fatalf("closer = %T, want the job store", closer)
	}
	return components[0], store
}

// waitUntil polls condition and fails when the component stops first.
func waitUntil(ctx context.Context, t *testing.T, done <-chan error, condition func() bool) {
	t.Helper()
	for !condition() {
		select {
		case err := <-done:
			t.Fatalf("component stopped early: %v", err)
		case <-ctx.Done():
			t.Fatal("condition was not met in time")
		case <-time.After(5 * time.Millisecond):
		}
	}
}
