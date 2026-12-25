package bot

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// pauseChat is a bot whose clock the test moves.
type pauseChat struct {
	*Bot
	client *fakeTelegramClient
	store  *sqlstore.Store
	mu     sync.Mutex
	time   time.Time
}

func newPauseChat(t *testing.T) *pauseChat {
	t.Helper()
	chat := &pauseChat{client: &fakeTelegramClient{}, time: time.Date(2026, time.December, 23, 14, 1, 0, 0, time.UTC)}
	chat.store = openDispatchStore(t, chat.now)
	resolver := previewResolver()
	const other = "https://example.test/video"
	resolver.entries[other] = []ports.Entry{{ID: "video", Extractor: "generic", URL: other}}
	resolver.infos[other] = domain.Info{ID: "video", Extractor: "generic", WebpageURL: other, Title: "Elsewhere"}
	chat.Bot = mustBot(t, chat.store, resolver, chat.client, func(options *Options) {
		options.Now, options.Pauses = chat.now, chat.store
		options.Users = []User{{ID: 1, Role: RoleAdmin, Language: "en"}, {ID: 2, Role: RoleUser, Language: "hu"}}
	})
	return chat
}

func (c *pauseChat) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.time
}

func (c *pauseChat) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.time = c.time.Add(d)
}

func (c *pauseChat) sentMessages() int {
	messages, _, _ := c.client.snapshot()
	return len(messages)
}

func TestQueuePausedSaysWhatHappensAndWhatHelps(t *testing.T) {
	t.Parallel()

	chat := newPauseChat(t)
	pause := domain.QueuePause{SitePause: domain.SitePause{Site: "youtube.com", Until: chat.now().Add(118 * time.Minute)}, UserID: 1, ChatID: 100, Jobs: 61}
	if err := chat.QueuePaused(t.Context(), pause); err != nil {
		t.Fatal(err)
	}
	text := lastSent(t, chat.client).message.Text
	wantText(t, text, "youtube.com asked for a bot check", "2026-12-23 15:59 UTC (in 1 h 58 min)", "61 of your videos wait",
		"continue by themselves", "I tell you when they do", "does not help to retry", "yt2aorg sessions add cookies.txt --site youtube.com")
	checkRendered(t, strings.ReplaceAll(text, "rate_limit.sleep_min", ""))

	// A longer pause corrects the message instead of adding one.
	pause.Until = pause.Until.Add(30 * time.Minute)
	if err := chat.QueuePaused(t.Context(), pause); err != nil {
		t.Fatal(err)
	}
	wantText(t, lastEdit(t, chat.client).message.Text, "16:29 UTC (in 2 h 28 min)")
	if sent := chat.sentMessages(); sent != 1 {
		t.Errorf("%d messages for one pause", sent)
	}

	chat.advance(3 * time.Hour)
	pause.Until, pause.Jobs = chat.now().Add(45*time.Minute), 1
	if err := chat.QueuePaused(t.Context(), pause); err != nil {
		t.Fatal(err)
	}
	wantText(t, lastSent(t, chat.client).message.Text, "bot check again", "goes on until 2026-12-23 17:46 UTC (in 45 min)", "One of your videos waits")

	if err := chat.QueueResumed(t.Context(), pause); err != nil {
		t.Fatal(err)
	}
	wantText(t, lastSent(t, chat.client).message.Text, "The queue goes on", "youtube.com answers again", "One of your videos is still to be archived")

	// Much later, a check has nothing to do with this pause any more.
	pause.Until = chat.now().Add(time.Hour)
	if err := chat.QueuePaused(t.Context(), pause); err != nil {
		t.Fatal(err)
	}
	rejectText(t, lastSent(t, chat.client).message.Text, "again,")
	if sent := chat.sentMessages(); sent != 4 {
		t.Errorf("%d messages, want 4", sent)
	}
}

func TestQueuePausedInHungarian(t *testing.T) {
	t.Parallel()

	chat := newPauseChat(t)
	pause := domain.QueuePause{SitePause: domain.SitePause{Site: "youtube.com", Until: chat.now().Add(2 * time.Hour)}, UserID: 2, ChatID: 101, Jobs: 3}
	if err := errors.Join(chat.QueuePaused(t.Context(), pause), chat.QueueResumed(t.Context(), pause)); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := chat.client.snapshot()
	wantText(t, sent[0].message.Text, "youtube.com webhely robotellenőrzést kért", "(2 óra 0 perc múlva)", "3 videója vár", "maguktól folytatódnak", "yt2aorg sessions add cookies.txt --site youtube.com")
	wantText(t, sent[1].message.Text, "A sor folytatódik", "3 videója van még hátra")
}

func TestQueuePausedFindsANewMessageForADeletedOne(t *testing.T) {
	t.Parallel()

	chat := newPauseChat(t)
	pause := domain.QueuePause{SitePause: domain.SitePause{Site: "youtube.com", Until: chat.now().Add(time.Hour)}, UserID: 1, ChatID: 100, Jobs: 3}
	chat.client.sendErr = errors.New("telegram is down")
	if err := chat.QueuePaused(t.Context(), pause); err == nil {
		t.Error("the caller must learn that the chat knows nothing")
	}
	chat.client.sendErr = nil
	if err := chat.QueuePaused(t.Context(), pause); err != nil {
		t.Fatal(err)
	}
	chat.client.editErr = goneError{errors.New("message to edit not found")}
	pause.Until = pause.Until.Add(time.Minute)
	if err := chat.QueuePaused(t.Context(), pause); err != nil {
		t.Fatal(err)
	}
	if sent := chat.sentMessages(); sent != 2 {
		t.Errorf("%d messages, want a second one for the deleted first", sent)
	}
	if err := chat.QueuePaused(t.Context(), domain.QueuePause{}); err != nil {
		t.Errorf("a pause without a chat: %v", err)
	}
}

// waitingJob queues a job as the server leaves it during a pause.
func (c *pauseChat) waitingJob(t *testing.T, user int64, url string, until time.Time) domain.Job {
	t.Helper()
	job := mustDispatchEnqueue(t, c.store, domain.Job{URL: url, UserID: user, ChatID: 99 + user})
	leased, ok, err := c.store.Lease(t.Context(), "worker", time.Minute)
	if err != nil || !ok || leased.ID != job.ID {
		t.Fatalf("lease: %+v %t %v", leased, ok, err)
	}
	leased.ErrorKind, leased.ErrorMessage = "bot_check", "site requests are paused"
	if err := c.store.Defer(t.Context(), leased, until); err != nil {
		t.Fatal(err)
	}
	return job
}

func TestQueueCommandShowsThePause(t *testing.T) {
	t.Parallel()

	chat := newPauseChat(t)
	until := chat.now().Add(2 * time.Hour)
	for _, site := range []string{"youtube.com", "secret.example"} {
		if err := chat.store.PauseSite(t.Context(), site, until); err != nil {
			t.Fatal(err)
		}
	}
	for _, url := range []string{videoURL, video2URL} {
		chat.waitingJob(t, 2, url, until)
	}
	mustDispatchEnqueue(t, chat.store, domain.Job{URL: "https://secret.example/1", UserID: 1, ChatID: 100})

	send(t, chat.Bot, 2, "/queue")
	text := lastSent(t, chat.client).message.Text
	wantText(t, text, "youtube.com összes videója szünetel", "2026-12-23 16:01 UTC (2 óra 0 perc múlva)", videoURL, video2URL)
	// The user learns nothing about the sites of others, and reads the reason once.
	rejectText(t, text, "secret.example")
	if n := strings.Count(text, "robotellenőrzést"); n != 1 {
		t.Errorf("the reason is there %d times:\n%s", n, text)
	}

	send(t, chat.Bot, 1, "/queue")
	wantText(t, lastSent(t, chat.client).message.Text, "All videos from youtube.com are paused", "All videos from secret.example are paused")
	send(t, chat.Bot, 2, "/history")
	rejectText(t, lastSent(t, chat.client).message.Text, "szünetel")

	chat.advance(3 * time.Hour)
	send(t, chat.Bot, 1, "/queue")
	rejectText(t, lastSent(t, chat.client).message.Text, "are paused")
}

// Who adds a video during a pause must not wonder why nothing happens.
func TestNewJobsDuringAPauseSayThatTheyWait(t *testing.T) {
	t.Parallel()

	chat := newPauseChat(t)
	if err := chat.store.PauseSite(t.Context(), "youtube.com", chat.now().Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	send(t, chat.Bot, 1, videoURL)
	tap(t, chat.Bot, lastSent(t, chat.client), "archive:")
	wantText(t, lastEdit(t, chat.client).message.Text, "Queued 1 video job(s).", "youtube.com are paused until 2026-12-23 16:01 UTC")

	send(t, chat.Bot, 1, "https://example.test/video")
	tap(t, chat.Bot, lastSent(t, chat.client), "archive:")
	rejectText(t, lastEdit(t, chat.client).message.Text, "paused")

	stopped := finishJob(t, chat.store, domain.Job{ID: "0", URL: video2URL, UserID: 1, ChatID: 100}, domain.JobBlocked, "bot_check")
	send(t, chat.Bot, 1, "/retry "+stopped.ID)
	wantText(t, lastSent(t, chat.client).message.Text, "queued for retry", "youtube.com are paused")
}

// brokenPauses cannot be read.
type brokenPauses struct{ ports.SitePauseStore }

func (brokenPauses) SitePauses(context.Context) ([]domain.SitePause, error) {
	return nil, errors.New("database is locked")
}

// The jobs are what the user asked for; a missing remark must not hide them.
func TestQueueCommandWorksWithoutThePauses(t *testing.T) {
	t.Parallel()

	for _, pauses := range []PauseLister{nil, brokenPauses{}} {
		bot, client, store := telegramBotWithLimits(t, previewResolver(), func(options *Options) { options.Pauses = pauses })
		mustDispatchEnqueue(t, store, domain.Job{URL: videoURL, UserID: 1, ChatID: 100})
		send(t, bot, 1, "/queue")
		wantText(t, lastSent(t, client).message.Text, videoURL)
	}
}

var _ ports.PauseNotifier = (*Bot)(nil)
