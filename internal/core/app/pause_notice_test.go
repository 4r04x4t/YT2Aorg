package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// chatNotifier records what each chat is told about its whole queue.
type chatNotifier struct {
	messageNotifier
	chats []string
	// down is the chat that Telegram cannot reach.
	down int64
}

func (n *chatNotifier) tell(what string, pause domain.QueuePause) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.down != 0 && pause.ChatID == n.down {
		return errors.New("telegram is down")
	}
	n.chats = append(n.chats, fmt.Sprintf("chat %d user %d: %s %s until %s, %d jobs",
		pause.ChatID, pause.UserID, pause.Site, what, pause.Until.Format("15:04"), pause.Jobs))
	return nil
}

func (n *chatNotifier) QueuePaused(_ context.Context, pause domain.QueuePause) error {
	return n.tell("paused", pause)
}

func (n *chatNotifier) QueueResumed(_ context.Context, pause domain.QueuePause) error {
	return n.tell("resumed", pause)
}

func (n *chatNotifier) takeChats() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	chats := n.chats
	n.chats = nil
	slices.Sort(chats)
	return chats
}

// pausedQueue is a server whose site youtube.com asks for a bot check while
// blocked is set.
type pausedQueue struct {
	t        *testing.T
	clock    *testClock
	store    ports.JobStore
	notifier *chatNotifier
	logs     *bytes.Buffer
	pauses   *PauseNotices
	workers  []*Dispatcher
	blocked  bool
	ran      []string
}

func newPausedQueue(t *testing.T, workers int) *pausedQueue {
	t.Helper()
	q := &pausedQueue{t: t, clock: newTestClock(), notifier: &chatNotifier{}, blocked: true}
	q.store = openDispatchStore(t, q.clock.now)
	q.restart(workers)
	return q
}

// restart gives the queue a new server process.
func (q *pausedQueue) restart(workers int) {
	q.logs = &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(q.logs, nil))
	q.pauses = &PauseNotices{Jobs: q.store, Notifier: q.notifier, Logger: logger, Now: q.clock.now}
	cooldown := &SiteCooldown{}
	q.workers = nil
	for i := range workers {
		q.workers = append(q.workers, &Dispatcher{
			Store: q.store, Owner: fmt.Sprintf("worker-%d", i), MaxAttempts: 5, Now: q.clock.now, Cooldown: cooldown,
			Notifier: q.notifier, Pauses: q.pauses, Logger: logger, RunnerFactory: q.runner,
			Jitter: func(time.Duration) time.Duration { return 0 },
		})
	}
}

func (q *pausedQueue) runner(_ context.Context, _ domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
	return dispatchRunnerFunc(func(_ context.Context, urls []string, _ Options) (Report, error) {
		q.ran = append(q.ran, urls[0])
		onEvent(Event{Kind: EventChecking, URL: urls[0]})
		if q.blocked && siteKey(urls[0]) == "youtube.com" {
			return Report{Results: []Result{ResultFor(urls[0], domain.ErrBotCheck)}}, nil
		}
		transferred(urls[0], onEvent)
		return doneReport(urls[0]), nil
	}), nil
}

func (q *pausedQueue) add(chat int64, urls ...string) {
	q.t.Helper()
	for _, url := range urls {
		mustDispatchEnqueue(q.t, q.store, domain.Job{URL: url, UserID: chat, ChatID: chat})
		q.clock.advance(time.Second)
	}
}

// work lets the first worker do everything that can be done now.
func (q *pausedQueue) work() {
	q.t.Helper()
	for {
		handled, err := q.workers[0].DispatchNext(q.t.Context())
		if err != nil {
			q.t.Fatal(err)
		}
		if !handled {
			return
		}
	}
}

func (q *pausedQueue) wantChats(want ...string) {
	q.t.Helper()
	if got := q.notifier.takeChats(); !slices.Equal(got, want) {
		q.t.Fatalf("the chats were told\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func youtube(n int) string { return fmt.Sprintf("https://www.youtube.com/watch?v=video%06d", n) }

// On 2026-12-23 a queue of 61 jobs was paused for two hours and nobody was told.
func TestPausedQueueTellsEveryChatOnce(t *testing.T) {
	t.Parallel()

	q := newPausedQueue(t, 1)
	for i := range 60 {
		q.add(7, youtube(i))
	}
	q.add(8, youtube(100))
	q.add(0, youtube(101)) // from the command line
	q.add(9, "https://vimeo.com/1")
	q.clock.advance(-q.clock.now().Sub(newTestClock().time))
	q.add(7, "https://vimeo.com/2")

	q.work()
	q.wantChats("chat 7 user 7: youtube.com paused until 13:00, 60 jobs", "chat 8 user 8: youtube.com paused until 13:00, 1 jobs")
	if len(q.ran) != 3 {
		t.Errorf("%d videos were tried, want one of youtube.com and both of vimeo.com", len(q.ran))
	}
	if n := strings.Count(q.logs.String(), "queue paused"); n != 1 ||
		!strings.Contains(q.logs.String(), "site=youtube.com until=2026-12-10T13:00") || !strings.Contains(q.logs.String(), "waiting_jobs=62") {
		t.Errorf("the log mentions the pause %d times:\n%s", n, q.logs)
	}

	// The time is over, but only a video that gets through proves that the
	// site answers again.
	q.clock.advance(time.Hour)
	q.wantChats()
	q.blocked = false
	q.work()
	q.wantChats("chat 7 user 7: youtube.com resumed until 13:00, 60 jobs", "chat 8 user 8: youtube.com resumed until 13:00, 1 jobs")
	if n := strings.Count(q.logs.String(), "queue goes on"); n != 1 {
		t.Errorf("the log mentions the end %d times:\n%s", n, q.logs)
	}
}

func TestRepeatedBotCheckIsANewPause(t *testing.T) {
	t.Parallel()

	q := newPausedQueue(t, 1)
	q.add(7, youtube(1), youtube(2))
	q.work()
	q.wantChats("chat 7 user 7: youtube.com paused until 13:00, 2 jobs")
	q.clock.advance(time.Hour)
	q.work()
	q.wantChats("chat 7 user 7: youtube.com paused until 15:00, 2 jobs")
	q.blocked = false
	q.clock.advance(2 * time.Hour)
	q.work()
	q.wantChats("chat 7 user 7: youtube.com resumed until 15:00, 2 jobs")
	// Further videos have nothing to say about the pause.
	q.add(7, youtube(3))
	q.work()
	q.wantChats()
}

// The pause outlives the server, and so does the promise to tell its end.
func TestPauseAcrossARestart(t *testing.T) {
	t.Parallel()

	q := newPausedQueue(t, 1)
	q.add(7, youtube(1), youtube(2))
	q.work()
	q.notifier.takeChats()
	q.restart(1)
	q.work()
	q.wantChats() // told before the restart

	q.clock.advance(3 * time.Hour)
	q.blocked = false
	q.add(8, youtube(3)) // did not wait for the pause
	q.restart(1)
	q.work()
	q.wantChats("chat 7 user 7: youtube.com resumed until 13:00, 2 jobs")
}

// Two workers meet the check at the same time: one message, with the later end.
func TestTwoWorkersMeetTheSameBotCheck(t *testing.T) {
	t.Parallel()

	q := newPausedQueue(t, 2)
	q.add(7, youtube(1), youtube(2), youtube(3))
	until := q.clock.now().Add(time.Hour)
	var both sync.WaitGroup
	for range 2 {
		both.Go(func() { q.pauses.paused(t.Context(), "youtube.com", until) })
	}
	both.Wait()
	q.wantChats("chat 7 user 7: youtube.com paused until 13:00, 3 jobs")
	q.pauses.paused(t.Context(), "youtube.com", until.Add(-time.Minute))
	q.wantChats()
	// The notifier corrects the message it has sent.
	q.pauses.paused(t.Context(), "youtube.com", until.Add(30*time.Minute))
	q.wantChats("chat 7 user 7: youtube.com paused until 13:30, 3 jobs")
}

// A chat that could not be told is told as soon as possible, but Telegram is not
// asked for every waiting job.
func TestPauseIsToldAgainAfterAFailure(t *testing.T) {
	t.Parallel()

	q := newPausedQueue(t, 1)
	q.notifier.down = 7
	q.add(7, youtube(1), youtube(2))
	q.add(8, youtube(20))
	q.work()
	q.wantChats("chat 8 user 8: youtube.com paused until 13:00, 1 jobs")
	q.notifier.down = 0
	q.add(7, youtube(3))
	q.work()
	q.wantChats()
	q.clock.advance(time.Minute)
	q.add(7, youtube(4))
	q.work()
	q.wantChats("chat 7 user 7: youtube.com paused until 13:00, 4 jobs")
	q.add(7, youtube(5))
	q.clock.advance(time.Minute)
	q.work()
	q.wantChats()
}

// What archive.org has already leaves the queue during a pause and after it. That
// is no sign that the site answers again, so nobody is told that the queue goes on
// before another video gets through.
func TestArchivedVideosDoNotEndAPause(t *testing.T) {
	t.Parallel()

	q := newPausedQueue(t, 1)
	e, archive := indexEnv(4)
	archive.hold(videoID(1))
	a := e.indexed(t, archive)
	q.workers[0].RunnerFactory = func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return a, nil }
	e.resolver.probeErr = map[string]error{watch(videoID(0)): domain.ErrBotCheck, watch(videoID(2)): domain.ErrBotCheck}
	q.add(7, watch(videoID(0)), watch(videoID(1)), watch(videoID(2)))
	q.work()
	q.wantChats("chat 7 user 7: youtube.com paused until 13:00, 3 jobs")
	states := func() (skipped, waiting int) {
		for _, job := range storedJobs(t, q.store) {
			switch job.State {
			case domain.JobSkipped:
				skipped++
			case domain.JobQueued:
				waiting++
			}
		}
		return skipped, waiting
	}
	if skipped, waiting := states(); skipped != 1 || waiting != 2 || e.contacts() != 1 {
		t.Fatalf("%d skipped and %d waiting after %d contacts with the site, want 1, 2 and 1", skipped, waiting, e.contacts())
	}

	archive.hold(videoID(0))
	e.resolver.probeErr = nil
	q.clock.advance(time.Hour)
	if _, err := q.workers[0].DispatchNext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if skipped, _ := states(); skipped != 2 {
		t.Fatalf("%d skipped, want 2", skipped)
	}
	q.wantChats()
	q.work()
	q.wantChats("chat 7 user 7: youtube.com resumed until 13:00, 1 jobs")
}

// A job that would have waited longer anyway is not held up by the pause.
func TestPauseCountsOnlyJobsThatWaitForIt(t *testing.T) {
	t.Parallel()

	q := newPausedQueue(t, 1)
	q.add(7, youtube(1))
	mustDispatchEnqueue(t, q.store, domain.Job{URL: youtube(2), Kind: domain.JobLive, UserID: 8, ChatID: 8,
		NotBefore: q.clock.now().Add(48 * time.Hour)})
	q.work()
	q.wantChats("chat 7 user 7: youtube.com paused until 13:00, 1 jobs")
}

// A bot check for the comments pauses the site too, although the video itself is
// archived. So does one that a watched channel meets.
func TestEveryPauseIsTold(t *testing.T) {
	t.Parallel()

	t.Run("extras", func(t *testing.T) {
		q := newPausedQueue(t, 1)
		q.add(7, youtube(1), youtube(2))
		q.workers[0].RunnerFactory = func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(_ context.Context, urls []string, _ Options) (Report, error) {
				report := doneReport(urls[0])
				report.Results[0].Warnings = []error{fmt.Errorf("comments: %w", domain.ErrBotCheck)}
				return report, nil
			}), nil
		}
		q.work()
		q.wantChats("chat 7 user 7: youtube.com paused until 13:00, 1 jobs")
	})
	t.Run("watched channel", func(t *testing.T) {
		q := newPausedQueue(t, 1)
		q.add(7, youtube(1))
		observer := Observer{Jobs: q.store, Pauses: q.pauses, Now: q.clock.now}
		if err := observer.pauseSite(t.Context(), "https://www.youtube.com/@example"); err != nil {
			t.Fatal(err)
		}
		q.wantChats("chat 7 user 7: youtube.com paused until 13:00, 1 jobs")
	})
}

// Without Telegram, the log is where a user sees it. A job store that fails must
// not stop anything.
func TestPauseWithoutAChat(t *testing.T) {
	t.Parallel()

	q := newPausedQueue(t, 1)
	q.pauses.Notifier = nil
	q.add(7, youtube(1))
	q.work()
	if !strings.Contains(q.logs.String(), "queue paused") {
		t.Errorf("log:\n%s", q.logs)
	}
	var none *PauseNotices
	none.paused(t.Context(), "youtube.com", time.Now())
	none.remind(t.Context(), "youtube.com")
	none.resumed(t.Context(), "youtube.com")

	broken := openDispatchStore(t, time.Now)
	if err := broken.Close(); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	notices := &PauseNotices{Jobs: broken, Notifier: q.notifier, Logger: slog.New(slog.NewTextHandler(&logs, nil))}
	notices.paused(t.Context(), "youtube.com", time.Now().Add(time.Hour))
	notices.resumed(t.Context(), "youtube.com")
	if n := strings.Count(logs.String(), "level=WARN"); n < 2 {
		t.Errorf("log:\n%s", &logs)
	}
}

// The server was updated while its queue was paused, and the version before told
// nobody. Everybody is told once, however often the server starts again.
func TestRunningPauseIsToldAfterARestart(t *testing.T) {
	t.Parallel()
	q := newPausedQueue(t, 1)
	q.add(7, "https://youtube.com/watch?v=a", "https://youtube.com/watch?v=b")
	q.add(8, "https://youtube.com/watch?v=c")
	until := q.clock.now().Add(2 * time.Hour)
	if err := q.store.(siteCooldownStore).PauseSite(t.Context(), "youtube.com", until); err != nil {
		t.Fatal(err)
	}
	about := func(chat, jobs int) string {
		return fmt.Sprintf("chat %d user %d: youtube.com paused until %s, %d jobs", chat, chat, until.Format("15:04"), jobs)
	}
	q.notifier.down = 8
	if pending := q.pauses.tellRunning(t.Context()); !pending {
		t.Error("a chat that could not be reached is forgotten")
	}
	q.wantChats(about(7, 2))
	q.restart(1)
	q.notifier.down = 0
	if err := q.pauses.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	q.wantChats(about(7, 2), about(8, 1)) // nobody can tell whom the other process reached
	for range 2 {
		q.restart(1)
		if err := q.pauses.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		q.wantChats()
	}
	// A pause that this version began is not told again either.
	q.clock.advance(3 * time.Hour)
	q.work()
	if chats := q.notifier.takeChats(); len(chats) != 2 {
		t.Fatalf("the next pause was told to %v", chats)
	}
	q.restart(1)
	if err := q.pauses.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	q.wantChats()
}

func TestPauseNoticesRunStopsWithTheServer(t *testing.T) {
	t.Parallel()
	q := newPausedQueue(t, 1)
	q.add(7, "https://youtube.com/watch?v=a")
	if err := q.store.(siteCooldownStore).PauseSite(t.Context(), "youtube.com", q.clock.now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	q.notifier.down = 7
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error)
	go func() { ended <- q.pauses.Run(ctx) }()
	cancel()
	if err := <-ended; err != nil {
		t.Errorf("err = %v", err)
	}
	if err := (*PauseNotices)(nil).Run(t.Context()); err != nil {
		t.Error(err)
	}
}
