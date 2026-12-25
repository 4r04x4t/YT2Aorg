package wire

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	telegramadapter "github.com/4r04x4t/YT2Aorg/internal/adapters/telegram"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	corebot "github.com/4r04x4t/YT2Aorg/internal/core/bot"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestDispatchersShareOneOfEach(t *testing.T) {
	cfg := config.Default()
	cfg.Threads.Downloads, cfg.Threads.Live = 3, 2
	cfg.DataCap.Limit = 5_000_000_000
	parts := dispatcherParts{cooldown: &app.SiteCooldown{}, pacer: &app.SitePacer{}, running: &app.RunningJobs{}}
	dispatchers, err := newDispatchers(cfg, parts)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[domain.JobKind]int{}
	owners := map[string]bool{}
	for _, d := range dispatchers {
		if d.Cooldown != parts.cooldown || d.Pacer != parts.pacer || d.Running != parts.running {
			t.Errorf("worker %s has its own cooldown, pacer or running jobs", d.Owner)
		}
		if d.Sweep == nil || d.Sweep != dispatchers[0].Sweep {
			t.Error("the workers do not share what archive.org said about the videos of a paused site")
		}
		if d.Hold == nil || d.Hold != dispatchers[0].Hold {
			t.Errorf("worker %s has its own hold on the queue", d.Owner)
		}
		if d.DataCap != 5_000_000_000 {
			t.Errorf("worker %s has a data cap of %d", d.Owner, d.DataCap)
		}
		if len(d.Kinds) != 1 {
			t.Fatalf("worker %s takes %v, want one kind", d.Owner, d.Kinds)
		}
		kinds[d.Kinds[0]]++
		owners[d.Owner] = true
	}
	if kinds[domain.JobVideo] != 3 || kinds[domain.JobLive] != 2 || len(owners) != 5 {
		t.Fatalf("workers = %v with %d owners, want 3 for videos and 2 for streams", kinds, len(owners))
	}
}

// fakeBotAPI passes messages of the only administrator to a polling bot.
func fakeBotAPI(t *testing.T) (url string, messages chan<- string) {
	t.Helper()
	pending := make(chan string, 1)
	var updates atomic.Int64
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch path.Base(r.URL.Path) {
		case "getUpdates":
			select {
			case text := <-pending:
				id := updates.Add(1)
				_, _ = fmt.Fprintf(w, `{"ok":true,"result":[{"update_id":%d,"message":{"message_id":%d,"date":1,`+
					`"chat":{"id":10,"type":"private"},"from":{"id":10,"is_bot":false,"first_name":"T"},"text":%q}}]}`,
					id, id, text)
			case <-r.Context().Done():
			case <-time.After(20 * time.Millisecond):
				_, _ = io.WriteString(w, `{"ok":true,"result":[]}`)
			}
		case "getMe":
			_, _ = io.WriteString(w, `{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"T","username":"test_bot"}}`)
		case "sendMessage":
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1,"date":1,"chat":{"id":10,"type":"private"}}}`)
		default:
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
		}
	}))
	t.Cleanup(api.Close)
	return api.URL, pending
}

// TestBotCancelStopsTheWorkerAtOnce cancels a job in the chat while its worker
// waits before the download. A worker that is not told finds out about 2
// seconds after its job started, so one quick round out of three is the proof
// and a slow machine cannot fail the test by one late round.
func TestBotCancelStopsTheWorkerAtOnce(t *testing.T) {
	sys, _ := testSystem(t)
	getenv := sys.Getenv
	sys.Getenv = func(key string) string {
		if key == "YT2AORG_TELEGRAM_TOKEN" {
			return "123456789:test-token"
		}
		return getenv(key)
	}
	url, messages := fakeBotAPI(t)
	sys.TelegramOptions = []telegramadapter.Option{telegramadapter.WithServerURL(url)}
	sys.Now = time.Now
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Telegram.Users = []config.TelegramUser{{ID: 10, Role: corebot.RoleAdmin, Language: "en"}}
	cfg.Server.MaxAttempts = 1
	cfg.Server.Poll = config.Duration(5 * time.Millisecond)
	// The pause between two videos of one site keeps a job running.
	cfg.RateLimit.SleepMin, cfg.RateLimit.SleepMax = config.Duration(time.Hour), config.Duration(time.Hour)
	components, closer, err := w.buildDefaultServer(t.Context(), cfg, paths, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closer.Close() })
	store, ok := closer.(*sqlstore.Store)
	if !ok {
		t.Fatalf("closer = %T, want the job store", closer)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runServerComponents(ctx, components) }()
	enqueue := func(url string) string {
		t.Helper()
		job, err := store.Enqueue(ctx, domain.Job{URL: url})
		if err != nil {
			t.Fatal(err)
		}
		return job.ID
	}
	reaches := func(id string, state domain.JobState) {
		t.Helper()
		waitUntil(ctx, t, done, func() bool {
			job, err := store.Get(ctx, id)
			return err == nil && job.State == state
		})
	}
	// Without yt-dlp every job that gets past the pause fails at once.
	reaches(enqueue("https://site.example/first"), domain.JobFailed)
	var quickest time.Duration
	for round := range 3 {
		paused := enqueue(fmt.Sprintf("https://site.example/%d", round))
		reaches(paused, domain.JobLeased)
		messages <- "/cancel " + paused
		reaches(paused, domain.JobCancelled)
		cancelled := time.Now()
		reaches(enqueue(fmt.Sprintf("https://other-%d.example/next", round)), domain.JobFailed)
		if took := time.Since(cancelled); round == 0 || took < quickest {
			quickest = took
		}
		if quickest < time.Second {
			break
		}
	}
	if quickest >= time.Second {
		t.Errorf("the worker was free %s after the cancellation, want at once", quickest)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
