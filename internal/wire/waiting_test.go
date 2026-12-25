package wire

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	telegramadapter "github.com/4r04x4t/YT2Aorg/internal/adapters/telegram"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	corebot "github.com/4r04x4t/YT2Aorg/internal/core/bot"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// emptyArchive accepts the keys and has no items.
func emptyArchive(t *testing.T) []iarchive.Option {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Query().Has("check_auth"):
			_, _ = io.WriteString(w, `{"authorized":true}`)
		case strings.HasPrefix(r.URL.Path, "/advancedsearch.php"):
			_, _ = io.WriteString(w, `{"response":{"numFound":0,"start":0,"docs":[]}}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(server.Close)
	return []iarchive.Option{iarchive.WithArchiveURL(server.URL), iarchive.WithS3URL(server.URL), iarchive.WithHTTPClient(server.Client())}
}

// blockedServer is a whole server with a chat, whose yt-dlp always meets a bot
// check.
type blockedServer struct {
	t     *testing.T
	w     *wiring
	cfg   config.Config
	paths config.Paths
	chat  *chatLog

	components []ServerComponent
	store      *sqlstore.Store
	logs       *bytes.Buffer
}

func newBlockedServer(t *testing.T) *blockedServer {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	sys, _ := testSystem(t)
	getenv := sys.Getenv
	sys.Getenv = func(key string) string {
		if key == "YT2AORG_TELEGRAM_TOKEN" {
			return "123456789:test-token"
		}
		return getenv(key)
	}
	s := &blockedServer{t: t, chat: &chatLog{texts: map[int]string{}}, cfg: config.Default()}
	api := httptest.NewServer(s.chat)
	t.Cleanup(api.Close)
	sys.TelegramOptions = []telegramadapter.Option{telegramadapter.WithServerURL(api.URL)}
	sys.ArchiveOptions, sys.Now = emptyArchive(t), time.Now
	s.w = &wiring{sys: sys}
	var err error
	if s.paths, err = s.w.paths(); err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, s.w, s.paths)
	script := "#!/bin/sh\necho \"ERROR: [youtube] x: Sign in to confirm you're not a bot.\" >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(s.w.tools(s.paths).BinDir(), "yt-dlp"), []byte(script), 0o700); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	if _, err := s.w.SaveCredentials(t.Context(), "ACCESSKEY1", "SECRETKEY1"); err != nil {
		t.Fatal(err)
	}
	s.cfg.Telegram.Users = []config.TelegramUser{{ID: 10, Role: corebot.RoleAdmin, Language: "en"}}
	s.cfg.Server.Poll = config.Duration(5 * time.Millisecond)
	s.cfg.RateLimit.SleepMin, s.cfg.RateLimit.SleepMax = 0, 0
	s.build()
	return s
}

// build makes the server as its start does, with a new log.
func (s *blockedServer) build() {
	s.t.Helper()
	s.logs = &bytes.Buffer{}
	components, closer, err := s.w.buildDefaultServer(s.t.Context(), s.cfg, s.paths, slog.New(slog.NewTextHandler(s.logs, nil)))
	if err != nil {
		s.t.Fatal(err)
	}
	store, ok := closer.(*sqlstore.Store)
	if !ok {
		s.t.Fatalf("closer = %T, want the job store", closer)
	}
	s.t.Cleanup(func() { _ = store.Close() })
	s.components, s.store = components, store
}

func (s *blockedServer) add(urls ...string) {
	s.t.Helper()
	for _, url := range urls {
		if _, err := s.store.Enqueue(s.t.Context(), domain.Job{URL: url, UserID: 10, ChatID: 10}); err != nil {
			s.t.Fatal(err)
		}
	}
}

// run runs one component until condition holds.
func (s *blockedServer) run(component ServerComponent, condition func(context.Context) bool) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- component(ctx) }()
	waitUntil(ctx, s.t, done, func() bool { return condition(ctx) })
	cancel()
	if err := <-done; err != nil {
		s.t.Fatal(err)
	}
}

// observer returns the component that checks the channels. It comes after those of the
// workers and the one that deletes the downloads of ended jobs.
func (s *blockedServer) observer() ServerComponent {
	return s.components[max(s.cfg.Threads.Downloads, 1)+max(s.cfg.Threads.Live, 1)+1]
}

// told returns the messages about a paused site.
func (s *blockedServer) told() []string {
	return slices.DeleteFunc(s.chat.snapshot(), func(text string) bool {
		return !strings.Contains(text, "asked for a bot check or for fewer requests, so this server")
	})
}

// waiting counts the jobs that were put back because of the bot check.
func (s *blockedServer) waiting(ctx context.Context) int {
	jobs, err := s.store.List(ctx, domain.JobFilter{}, domain.JobPage{Limit: 10})
	if err != nil {
		return 0
	}
	return len(slices.DeleteFunc(jobs, func(job domain.Job) bool { return job.ErrorKind != "bot_check" }))
}

// TestBotCheckIsToldToTheChat runs the whole server against a site that asks for
// a bot check: one message for all jobs of the chat, and one line in the log,
// which the next start repeats.
func TestBotCheckIsToldToTheChat(t *testing.T) {
	s := newBlockedServer(t)
	for i := range 5 {
		s.add(fmt.Sprintf("https://www.youtube.com/watch?v=video%06d", i))
	}
	s.run(s.components[0], func(ctx context.Context) bool { return s.waiting(ctx) == 5 })
	if told := s.told(); len(told) != 1 || !strings.Contains(told[0], "youtube.com") || !strings.Contains(told[0], "5 of your videos wait") {
		t.Errorf("the chat was told %q", told)
	}
	if all := s.chat.snapshot(); len(all) > 2 {
		t.Errorf("%d messages, want one about the first job and one about the pause:\n%s", len(all), strings.Join(all, "\n---\n"))
	}
	if n := strings.Count(s.logs.String(), "queue paused"); n != 1 || !strings.Contains(s.logs.String(), "site=youtube.com") {
		t.Errorf("the log mentions the pause %d times:\n%s", n, s.logs)
	}

	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	s.build()
	if !strings.Contains(s.logs.String(), "queue still paused") || !strings.Contains(s.logs.String(), "site=youtube.com") {
		t.Errorf("the log of the next start does not mention the pause:\n%s", s.logs)
	}
}

// A watched channel can meet the bot check first. That stops the downloads too.
func TestBotCheckOfAWatchedChannelIsToldToTheChat(t *testing.T) {
	s := newBlockedServer(t)
	s.add("https://vimeo.com/1", "https://vimeo.com/2")
	channel := domain.Channel{ID: "https://vimeo.com/channels/test", URL: "https://vimeo.com/channels/test",
		Collection: "test_collection", Auto: true, Options: domain.ChannelOptions{Interval: time.Hour}}
	if err := s.store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	observer := s.observer()
	s.run(observer, func(context.Context) bool { return len(s.told()) > 0 })
	if told := s.told(); len(told) != 1 || !strings.Contains(told[0], "vimeo.com") || !strings.Contains(told[0], "2 of your videos wait") {
		t.Errorf("the chat was told %q", told)
	}
}

// The downloads and the looks of watched channels keep the pause between two videos
// from each other: the site sees one visitor.
func TestDownloadsAndLooksShareThePause(t *testing.T) {
	s := newBlockedServer(t)
	calls := silentYtDlp(t, s.w, s.paths)
	s.cfg.RateLimit.SleepMin, s.cfg.RateLimit.SleepMax = config.Duration(time.Hour), config.Duration(time.Hour)
	s.cfg.Proxy, _ = fakeProxy(t) // the feed must not be fetched from the real site
	s.build()
	channel := domain.Channel{ID: "UC1234567890123456789012", Collection: "c", Auto: true}
	channel.URL = "https://www.youtube.com/channel/" + channel.ID
	if err := s.store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	channel, err := s.store.GetChannel(t.Context(), channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.AddPendingChannelItems(t.Context(), channel,
		[]ports.ChannelFeedItem{{ID: "bbbbbbbbbbb", URL: "https://www.youtube.com/watch?v=bbbbbbbbbbb"}}); err != nil {
		t.Fatal(err)
	}
	observer := s.observer()
	runUntil(t, observer, func() bool { return calls() > 0 })()

	s.add("https://www.youtube.com/watch?v=ccccccccccc")
	stop := runUntil(t, s.components[0], func() bool {
		leased, err := s.store.List(t.Context(), domain.JobFilter{States: []domain.JobState{domain.JobLeased}}, domain.JobPage{Limit: 1})
		return err == nil && len(leased) == 1
	})
	time.Sleep(time.Second)
	stop()
	if visits := calls(); visits != 1 {
		t.Errorf("%d visits within a second, although an hour has to lie between two videos", visits)
	}
}

// TestRaisedDataCapWakesJobsAtStart restarts the server with the same cap, with a
// larger one, and without one.
func TestRaisedDataCapWakesJobsAtStart(t *testing.T) {
	for name, tt := range map[string]struct {
		limit config.ByteSize
		runs  bool
	}{
		"same cap": {5_000_000_000, false}, "raised cap": {20_000_000_000, true}, "no cap": {0, true},
	} {
		t.Run(name, func(t *testing.T) {
			sys, _ := testSystem(t)
			w := &wiring{sys: sys}
			paths, err := w.paths()
			if err != nil {
				t.Fatal(err)
			}
			cfg := config.Default()
			cfg.DataCap.Limit, cfg.DataCap.Period = 5_000_000_000, "month"
			if err := dataBudget(cfg, paths).Record(t.Context(), 4_000_000_000); err != nil {
				t.Fatal(err)
			}
			store, err := w.openJobs(t.Context(), cfg, paths)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.Enqueue(t.Context(), domain.Job{URL: "https://example.test/large"}); err != nil {
				t.Fatal(err)
			}
			job, ok, err := store.Lease(t.Context(), "worker", time.Minute)
			if err != nil || !ok {
				t.Fatalf("lease: %t %v", ok, err)
			}
			job.ErrorKind, job.ErrorMessage = "data_cap", "data cap reached: need 3000000000 bytes, 1000000000 left"
			if err := store.Defer(t.Context(), job, sys.Now().AddDate(0, 1, 0)); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}

			cfg.DataCap.Limit = tt.limit
			var logs bytes.Buffer
			_, closer, err := w.buildDefaultServer(t.Context(), cfg, paths, slog.New(slog.NewTextHandler(&logs, nil)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = closer.Close() })
			store, ok = closer.(*sqlstore.Store)
			if !ok {
				t.Fatalf("closer = %T, want the job store", closer)
			}
			_, runs, err := store.Lease(t.Context(), "worker", time.Minute)
			if err != nil || runs != tt.runs || strings.Contains(logs.String(), "waiting jobs run now") != tt.runs {
				t.Errorf("the job runs = %t, %v; want %t. Log:\n%s", runs, err, tt.runs, &logs)
			}
		})
	}
}

// The usage file or the queue may be unreadable. The server says so and starts.
func TestReviewOfWaitingJobsNeverStopsTheServer(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.DataCap.Limit, cfg.DataCap.Period = 5_000_000_000, "month"
	store, err := w.openJobs(t.Context(), cfg, paths)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.Data, "usage.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	w.reviewWaitingJobs(t.Context(), cfg, paths, store, slog.New(slog.NewTextHandler(&logs, nil)))
	if n := strings.Count(logs.String(), "level=WARN"); n != 2 {
		t.Errorf("%d warnings, want 2:\n%s", n, &logs)
	}
}

// While uploads are held, the administrator learns from the bot that streams are not
// recorded any more, because the disk is full.
func TestAFullDiskDuringAHoldIsToldToTheChat(t *testing.T) {
	s := newBlockedServer(t)
	s.cfg.Reserve = 1 << 60
	s.build()
	if err := s.store.RememberRefusal(t.Context(), domain.Refusal{Identifier: "youtube-refused", Spam: true}); err != nil {
		t.Fatal(err)
	}
	upkeep := s.components[max(s.cfg.Threads.Downloads, 1)+max(s.cfg.Threads.Live, 1)]
	s.run(upkeep, func(context.Context) bool { return len(s.chat.snapshot()) > 0 })
	if told := s.chat.snapshot(); len(told) != 1 || !strings.Contains(told[0], "youtube-refused") ||
		!strings.Contains(told[0], "room for recordings is used up") {
		t.Errorf("the chat was told %q", told)
	}
}
