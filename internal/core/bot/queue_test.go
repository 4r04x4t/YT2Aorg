package bot

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// fill queues count videos of a user and lets the first one run.
func fill(t *testing.T, chat *pauseChat, user int64, count int) (running domain.Job) {
	t.Helper()
	for i := range count {
		mustDispatchEnqueue(t, chat.store, domain.Job{ID: fmt.Sprintf("job-%03d", i), URL: watchURL(i), UserID: user, ChatID: 99 + user})
		chat.advance(time.Second)
	}
	running, _, err := chat.store.Lease(t.Context(), "worker", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return running
}

// The queue of a channel does not fit one message. What runs and what comes next is
// what the user wants to see, and how much is left.
func TestQueueShowsWhatHappensNext(t *testing.T) {
	t.Parallel()

	chat := newPauseChat(t)
	finishJob(t, chat.store, domain.Job{ID: "done", URL: videoURL, UserID: 1, ChatID: 100}, domain.JobDone, "")
	fill(t, chat, 1, 93)
	send(t, chat.Bot, 1, "/queue")
	text := lastSent(t, chat.client).message.Text
	wantText(t, text, "Running: 1 · waiting: 92 · blocked: 0 · done: 1", "Starting: job-000", "Queued: job-001", "Queued: job-019", "... and 73 more.")
	rejectText(t, text, "job-020", "job-092")
	if strings.Index(text, "job-000") > strings.Index(text, "job-001") {
		t.Errorf("order:\n%s", text)
	}

	// Another user learns only how many videos come first.
	send(t, chat.Bot, 2, video2URL)
	tap2 := callbackByPrefix(t, lastSent(t, chat.client).message, "archive:")
	tap2.UserID, tap2.ChatID, tap2.CallbackID, tap2.CallbackMessageID = 2, 101, "x", lastSent(t, chat.client).messageID
	if err := chat.Handle(t.Context(), tap2); err != nil {
		t.Fatal(err)
	}
	reply := lastEdit(t, chat.client).message.Text
	wantText(t, reply, "93 másik videó van előtte")
	rejectText(t, reply, "job-")
	send(t, chat.Bot, 2, "/queue")
	wantText(t, lastSent(t, chat.client).message.Text, "Fut: 0 · várakozik: 1 · elakadt: 0 · kész: 0")
}

// A job that waits for a login is none of the blocked ones: it needs no retry.
func TestQueueTotalsNameJobsThatWaitForALogin(t *testing.T) {
	t.Parallel()

	chat := newPauseChat(t)
	finishJob(t, chat.store, domain.Job{ID: "login", URL: videoURL, UserID: 2, ChatID: 101}, domain.JobNeedsSession, "session_age")
	for user, want := range map[int64]string{1: "blocked: 0 · done: 0\nWaiting for a login: 1.", 2: "elakadt: 0 · kész: 0\nBejelentkezésre vár: 1."} {
		send(t, chat.Bot, user, "/queue")
		text := lastSent(t, chat.client).message.Text
		wantText(t, text, want, "/sessions")
		rejectText(t, text, "/retry")
		send(t, chat.Bot, user, "/history")
		wantText(t, lastSent(t, chat.client).message.Text, "login")
	}
}

func TestStreamsDoNotCountAsVideosAhead(t *testing.T) {
	t.Parallel()

	chat := newPauseChat(t)
	mustDispatchEnqueue(t, chat.store, domain.Job{ID: "stream", URL: watchURL(1), Kind: domain.JobLive, UserID: 1, ChatID: 100})
	video := mustDispatchEnqueue(t, chat.store, domain.Job{ID: "video", URL: watchURL(2), UserID: 1, ChatID: 100})
	if text := chat.aheadText(t.Context(), "en", []domain.Job{video}); text != "" {
		t.Errorf("text = %q", text)
	}
	if text := chat.aheadText(t.Context(), "en", []domain.Job{{ID: "stream", Kind: domain.JobLive}}); text != "" {
		t.Errorf("text = %q", text)
	}
}

// Only the oldest job knows that the server has a problem, and it may be somebody
// else's. Everybody whose videos wait gets to know it.
func TestQueueShowsTheHold(t *testing.T) {
	t.Parallel()

	chat := newPauseChat(t)
	held := fill(t, chat, 1, 3)
	held.ErrorKind = "archive_keys"
	if err := chat.store.Defer(t.Context(), held, time.Time{}); err != nil {
		t.Fatal(err)
	}
	mustDispatchEnqueue(t, chat.store, domain.Job{ID: "other", URL: videoURL, UserID: 2, ChatID: 101})
	send(t, chat.Bot, 1, "/queue")
	text := lastSent(t, chat.client).message.Text
	wantText(t, text, "The queue is on hold: Archive.org did not accept", "yt2aorg setup", "all waiting videos continue by themselves", "job-000")
	if n := strings.Count(text, "on hold"); n != 1 {
		t.Errorf("the reason is there %d times:\n%s", n, text)
	}
	send(t, chat.Bot, 2, "/queue")
	text = lastSent(t, chat.client).message.Text
	wantText(t, text, "A sor várakozik. Oka:", "other")
	rejectText(t, text, "job-000")
}

func TestQueueWithoutTotals(t *testing.T) {
	t.Parallel()

	bot, client, store := newTestBot(t)
	bot.store = &failingBotStore{JobStore: store}
	mustDispatchEnqueue(t, store, domain.Job{URL: videoURL, UserID: 1, ChatID: 100})
	send(t, bot, 1, "/queue")
	text := lastSent(t, client).message.Text
	wantText(t, text, videoURL)
	rejectText(t, text, "Running:")
}

// Before the job knows its item, the message shows the link, which must work.
func TestProgressShowsAUsableLink(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	job := domain.Job{ID: "j", URL: videoURL, State: domain.JobLeased}
	wantText(t, bot.progressText("en", job), videoURL)
	job.Identifier = "youtube-aaaaaaaaaaa"
	rejectText(t, bot.progressText("en", job), videoURL)
}

// Only live recordings wait for free space, because their uploads make some.
func TestWaitingForSpaceNamesTheStep(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	job := domain.Job{ID: "j", URL: videoURL, State: domain.JobQueued, ErrorKind: "needs_space", NotBefore: bot.now().Add(time.Hour)}
	for lang, words := range map[string][]string{"en": {"Paused until", "Next step: "}, "hu": {"Szünetel eddig", "Teendő: "}} {
		text := bot.progressText(lang, job)
		checkRendered(t, text)
		wantText(t, text, words...)
		rejectText(t, text, "you do not have to do anything", "nincs teendője")
	}
}

// A job that has sent only a part of the video can add the rest. A new one could not.
func TestPartlyArchivedVideoShowsItsJob(t *testing.T) {
	bot, client, store, resolver, archive := archivedBot(t, "aaaaaaaaaaa")
	job := domain.Job{ID: "cut", URL: videoURL, UserID: 1, ChatID: 100}
	mustDispatchEnqueue(t, store, job)
	leased, _, err := store.Lease(t.Context(), "worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	leased.State, leased.Options.Fetch.Streams = domain.JobUploading, domain.StreamsSeparate
	leased.Options.Upload = &domain.UploadJournal{Identifier: "youtube-aaaaaaaaaaa",
		Names: []string{"aaaaaaaaaaa.f1.webm", "aaaaaaaaaaa.f2.m4a"}, Files: []domain.SentFile{{Name: "aaaaaaaaaaa.f1.webm", Accepted: true}}}
	if err := store.Update(t.Context(), leased); err != nil {
		t.Fatal(err)
	}
	leased.State, leased.ErrorKind = domain.JobFailed, "unknown"
	if err := store.Complete(t.Context(), leased); err != nil {
		t.Fatal(err)
	}
	archive.files = []string{"aaaaaaaaaaa.f1.webm"}

	say(t, bot, 1, videoURL)
	reply := lastSent(t, client)
	wantText(t, reply.message.Text, "only a part of this video", "Failed: cut")
	if len(resolver.asked) != 0 {
		t.Errorf("the site was asked about %v", resolver.asked)
	}
	const channel = "https://www.youtube.com/@example/videos"
	resolver.entries = map[string][]ports.Entry{channel: {{ID: "aaaaaaaaaaa", Extractor: "youtube", URL: videoURL}, {ID: "video000001", Extractor: "youtube", URL: watchURL(1)}}}
	say(t, bot, 1, channel)
	tapArchive(t, bot, lastSent(t, client).message)
	wantText(t, lastEdit(t, client).message.Text, "Queued 1 video job(s).", "Failed: cut")
	tap(t, bot, reply, retryCallback)
	if stored, err := store.Get(t.Context(), "cut"); err != nil || stored.State != domain.JobQueued {
		t.Errorf("after Retry: %+v, %v", stored, err)
	}
}
