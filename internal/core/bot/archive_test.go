package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// tap presses the first button of message whose data starts with prefix, as the
// owner of the chat, and returns the bot's edits of that message so far.
func tap(t *testing.T, bot *Bot, message telegramOutgoing, prefix string) {
	t.Helper()
	update := callbackByPrefix(t, message.message, prefix)
	update.CallbackID, update.ChatID, update.CallbackMessageID = "tap", message.chatID, message.messageID
	update.UserID = 1
	if message.chatID == 101 {
		update.UserID = 2
	}
	if err := bot.Handle(t.Context(), update); err != nil {
		t.Fatalf("tap %s: %v", prefix, err)
	}
}

// send hands the bot a text message of user 1 (chat 100) or user 2 (chat 101).
func send(t *testing.T, bot *Bot, userID int64, text string) {
	t.Helper()
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{
		UserID: userID, ChatID: 99 + userID, LanguageCode: "en", Text: text,
	}); err != nil {
		t.Fatalf("message %q: %v", text, err)
	}
}

func lastSent(t *testing.T, client *fakeTelegramClient) telegramOutgoing {
	t.Helper()
	sent, _, _ := client.snapshot()
	if len(sent) == 0 {
		t.Fatal("the bot sent nothing")
	}
	return sent[len(sent)-1]
}

func lastEdit(t *testing.T, client *fakeTelegramClient) telegramOutgoing {
	t.Helper()
	_, edited, _ := client.snapshot()
	if len(edited) == 0 {
		t.Fatal("the bot edited nothing")
	}
	return edited[len(edited)-1]
}

func storedJobs(t *testing.T, store ports.JobStore) []domain.Job {
	t.Helper()
	jobs, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

// finishJob runs a new job for url to the given state.
func finishJob(t *testing.T, store ports.JobStore, job domain.Job, state domain.JobState, kind string) domain.Job {
	t.Helper()
	created := mustDispatchEnqueue(t, store, job)
	leased, ok, err := store.Lease(t.Context(), "worker", time.Hour)
	if err != nil || !ok || leased.ID != created.ID {
		t.Fatalf("lease %s: ok=%t err=%v got=%s", created.ID, ok, err, leased.ID)
	}
	if state == domain.JobDownloading {
		leased.State = state
		if err := store.Update(t.Context(), leased); err != nil {
			t.Fatal(err)
		}
		return leased
	}
	leased.State, leased.ErrorKind = state, kind
	if err := store.Complete(t.Context(), leased); err != nil {
		t.Fatal(err)
	}
	return leased
}

func wantText(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, part := range want {
		if !strings.Contains(text, part) {
			t.Errorf("reply lacks %q:\n%s", part, text)
		}
	}
}

func rejectText(t *testing.T, text string, forbidden ...string) {
	t.Helper()
	for _, part := range forbidden {
		if strings.Contains(text, part) {
			t.Errorf("reply must not contain %q:\n%s", part, text)
		}
	}
}

func TestTapOnAnExpiredPreviewSaysSo(t *testing.T) {
	t.Parallel()

	for _, prefix := range []string{"archive:", "quality:", "collection:", "cancel:"} {
		t.Run(strings.TrimSuffix(prefix, ":"), func(t *testing.T) {
			t.Parallel()
			now := time.Now()
			bot, client, store := newTestBot(t)
			bot.Now = func() time.Time { return now }
			send(t, bot, 1, videoURL)
			now = now.Add(16 * time.Minute)
			tap(t, bot, lastSent(t, client), prefix)

			edit := lastEdit(t, client)
			wantText(t, edit.message.Text, "expired", "Send the link again")
			if len(edit.message.Buttons) != 0 {
				t.Error("dead buttons stay on the message")
			}
			if jobs := storedJobs(t, store); len(jobs) != 0 {
				t.Errorf("expired preview queued %d jobs", len(jobs))
			}
		})
	}

	t.Run("after a restart", func(t *testing.T) {
		t.Parallel()
		before, client, _ := newTestBot(t)
		send(t, before, 1, videoURL)
		after, clientAfter, _ := newTestBot(t)
		tap(t, after, lastSent(t, client), "archive:")
		wantText(t, lastEdit(t, clientAfter).message.Text, "expired")
	})

	t.Run("message cannot be edited", func(t *testing.T) {
		t.Parallel()
		bot, client, _ := newTestBot(t)
		client.editErr = errors.New("message is too old")
		if err := bot.Handle(t.Context(), ports.TelegramUpdate{
			UserID: 1, ChatID: 100, CallbackData: "archive:gone", CallbackMessageID: 5,
		}); err != nil {
			t.Fatal(err)
		}
		wantText(t, lastSent(t, client).message.Text, "expired")
	})
}

func TestSecondTapKeepsTheResult(t *testing.T) {
	t.Parallel()

	t.Run("after the first", func(t *testing.T) {
		t.Parallel()
		bot, client, store := newTestBot(t)
		send(t, bot, 1, videoURL)
		preview := lastSent(t, client)
		tap(t, bot, preview, "archive:")
		tap(t, bot, preview, "archive:")
		sent, edited, _ := client.snapshot()
		if len(sent) != 1 || len(edited) != 1 || len(storedJobs(t, store)) != 1 {
			t.Fatalf("second tap changed something: sent=%d edited=%d", len(sent), len(edited))
		}
		wantText(t, edited[0].message.Text, "Queued 1")
	})

	t.Run("during the first", func(t *testing.T) {
		t.Parallel()
		bot, client, base := newTestBot(t)
		store := &gatedStore{JobStore: base, entered: make(chan struct{}), release: make(chan struct{})}
		useStore(bot, store)
		send(t, bot, 1, videoURL)
		preview := lastSent(t, client)
		update := callbackByPrefix(t, preview.message, "archive:")
		update.UserID, update.ChatID, update.CallbackMessageID = 1, 100, preview.messageID
		first := make(chan error, 1)
		go func() { first <- bot.Handle(t.Context(), update) }()
		<-store.entered
		if err := bot.Handle(t.Context(), update); err != nil {
			t.Fatal(err)
		}
		if _, edited, _ := client.snapshot(); len(edited) != 0 {
			t.Fatalf("second tap answered before the first: %+v", edited)
		}
		close(store.release)
		if err := <-first; err != nil {
			t.Fatal(err)
		}
		wantText(t, lastEdit(t, client).message.Text, "Queued 1")
	})

	t.Run("after a failure", func(t *testing.T) {
		t.Parallel()
		bot, client, base := newTestBot(t)
		store := &failingBotStore{JobStore: base, enqueueErr: errors.New("disk full")}
		useStore(bot, store)
		send(t, bot, 1, videoURL)
		preview := lastSent(t, client)
		update := callbackByPrefix(t, preview.message, "archive:")
		update.UserID, update.ChatID, update.CallbackMessageID = 1, 100, preview.messageID
		if err := bot.Handle(t.Context(), update); !errors.Is(err, store.enqueueErr) {
			t.Fatalf("store error = %v", err)
		}
		store.enqueueErr = nil
		tap(t, bot, preview, "archive:")
		if jobs := storedJobs(t, base); len(jobs) != 1 {
			t.Fatalf("the button stopped working after a failure: %d jobs", len(jobs))
		}
	})
}

// gatedStore holds the first Enqueue until release is closed.
type gatedStore struct {
	ports.JobStore
	entered chan struct{}
	release chan struct{}
}

func (s *gatedStore) Enqueue(ctx context.Context, job domain.Job) (domain.Job, error) {
	close(s.entered)
	<-s.release
	return s.JobStore.Enqueue(ctx, job)
}

func TestQueueLimitLargerThanOnePage(t *testing.T) {
	t.Parallel()

	const waiting = 100 + 20
	for _, test := range []struct {
		limit  int
		queued bool
	}{{limit: 500, queued: true}, {limit: waiting + 1, queued: true}, {limit: waiting}} {
		t.Run(fmt.Sprintf("limit %d", test.limit), func(t *testing.T) {
			t.Parallel()
			bot, client, store := telegramBotWithLimits(t, previewResolver(), func(options *Options) {
				options.MaxQueuedJobs = test.limit
			})
			for i := range waiting {
				mustDispatchEnqueue(t, store, domain.Job{
					URL: fmt.Sprintf("https://example.test/%d", i), UserID: 1, ChatID: 100,
				})
			}
			send(t, bot, 1, videoURL)
			tap(t, bot, lastSent(t, client), "archive:")
			job, err := store.Enqueue(t.Context(), domain.Job{URL: videoURL})
			if err != nil {
				t.Fatal(err)
			}
			if job.Existing != test.queued {
				t.Fatalf("queued = %t, want %t", job.Existing, test.queued)
			}
			if !test.queued {
				wantText(t, lastSent(t, client).message.Text, "queue limit", fmt.Sprint(waiting))
			}
		})
	}
}

// twoUserBot has an administrator (user 1) and an ordinary user (user 2), both
// with English messages.
func twoUserBot(t *testing.T, change func(*Options)) (*Bot, *fakeTelegramClient, ports.JobStore) {
	t.Helper()
	return telegramBotWithLimits(t, previewResolver(), func(options *Options) {
		options.Users = []User{
			{ID: 1, Role: RoleAdmin, Language: "en"}, {ID: 2, Role: RoleUser, Language: "en"},
		}
		if change != nil {
			change(options)
		}
	})
}

func TestArchiveTellsAboutExistingJobs(t *testing.T) {
	t.Parallel()

	const foreign, admin = 7, 1
	for _, test := range []struct {
		name  string
		owner int64
		state domain.JobState
		kind  string
		tapBy int64
		want  []string
		never []string
		retry bool
	}{
		{
			name: "own queued job", owner: 2, state: domain.JobQueued, tapBy: 2,
			want: []string{"already has an unfinished job", "job-x", "Queued:"}, never: []string{"Queued 1"},
		},
		{
			name: "own blocked job", owner: 2, state: domain.JobBlocked, kind: "bot_check", tapBy: 2, retry: true,
			want: []string{"already has an unfinished job", "job-x", "Blocked:", "not a bot", "Next step:"},
		},
		{
			name: "job of another user", owner: foreign, state: domain.JobBlocked, kind: "needs_space", tapBy: 2,
			want:  []string{"already handling this link for someone else", "no result message"},
			never: []string{"job-x", "Blocked", "disk", "Queued", "7"},
		},
		{
			name: "administrator sees every job", owner: 2, state: domain.JobBlocked, kind: "bot_check", tapBy: admin,
			retry: true, want: []string{"job-x", "Blocked:"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			bot, client, store := twoUserBot(t, nil)
			job := domain.Job{ID: "job-x", URL: videoURL, UserID: test.owner, ChatID: 99 + test.owner}
			if test.state == domain.JobQueued {
				mustDispatchEnqueue(t, store, job)
			} else {
				finishJob(t, store, job, test.state, test.kind)
			}
			send(t, bot, test.tapBy, videoURL)
			tap(t, bot, lastSent(t, client), "archive:")
			reply := lastEdit(t, client)
			wantText(t, reply.message.Text, test.want...)
			rejectText(t, reply.message.Text, test.never...)
			if len(storedJobs(t, store)) != 1 {
				t.Error("a second job was created")
			}
			if !test.retry {
				if len(reply.message.Buttons) != 0 {
					t.Errorf("unexpected buttons: %s", buttonTexts(reply.message.Buttons))
				}
				return
			}
			tap(t, bot, reply, "retry:")
			wantText(t, lastEdit(t, client).message.Text, "queued for retry")
			if jobs := storedJobs(t, store); jobs[0].State != domain.JobQueued {
				t.Errorf("Retry left the job %s", jobs[0].State)
			}
		})
	}
}

func TestRetryButtonChecksTheOwner(t *testing.T) {
	t.Parallel()

	bot, client, store := twoUserBot(t, nil)
	job := finishJob(t, store, domain.Job{URL: videoURL, UserID: 1, ChatID: 100}, domain.JobBlocked, "bot_check")
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{
		UserID: 2, ChatID: 101, CallbackData: retryCallback + job.ID, CallbackMessageID: 3,
	}); err != nil {
		t.Fatal(err)
	}
	wantText(t, lastEdit(t, client).message.Text, "Job not found")
	if jobs := storedJobs(t, store); jobs[0].State != domain.JobBlocked {
		t.Fatalf("a foreign tap changed the job to %s", jobs[0].State)
	}
}

func TestLiveLinksBecomeLiveJobs(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	start := now.Add(3 * time.Hour)
	const other = "https://live.example.test/show"
	stream := func(status string, at time.Time) *fakeResolver {
		resolver := previewResolver()
		info := resolver.infos[videoURL]
		info.LiveStatus, info.Duration = status, 0
		if !at.IsZero() {
			info.ReleaseTimestamp = at.Unix()
		}
		resolver.infos[videoURL] = info
		return resolver
	}
	notStarted := &domain.StreamNotStartedError{StartsAt: start}
	for _, test := range []struct {
		name      string
		link      string
		resolver  *fakeResolver
		kind      domain.JobKind
		notBefore time.Time
		preview   []string
		reply     []string
	}{
		{
			name: "running stream", link: videoURL, resolver: stream("is_live", time.Time{}), kind: domain.JobLive,
			preview: []string{"live now", "Duration: -"}, reply: []string{"1 live recording"},
		},
		{
			name: "scheduled stream", link: videoURL, resolver: stream("is_upcoming", start), kind: domain.JobLive,
			notBefore: start.Add(-app.StreamLeadTime),
			preview:   []string{"not started", "2026-12-23 15:00 UTC"}, reply: []string{"2026-12-23 15:00 UTC"},
		},
		{
			name: "scheduled stream without a time", link: videoURL, resolver: stream("is_upcoming", time.Time{}),
			kind: domain.JobLive, preview: []string{"no start time"}, reply: []string{"1 live recording"},
		},
		{
			name: "lookup reports the start", link: videoURL, kind: domain.JobLive,
			resolver:  &fakeResolver{probeErr: map[string]error{videoURL: fmt.Errorf("probe: %w", notStarted)}},
			notBefore: start.Add(-app.StreamLeadTime),
			preview:   []string{"2026-12-23 15:00 UTC"}, reply: []string{"2026-12-23 15:00 UTC"},
		},
		{
			name: "listing reports the start", link: other, kind: domain.JobLive,
			resolver:  &fakeResolver{entriesErr: notStarted},
			notBefore: start.Add(-app.StreamLeadTime),
			preview:   []string{"2026-12-23 15:00 UTC", "live.example.test"}, reply: []string{"2026-12-23 15:00 UTC"},
		},
		{
			name: "stream that just ended", link: videoURL, resolver: stream("post_live", time.Time{}),
			kind: domain.JobVideo, preview: []string{"just ended"}, reply: []string{"Queued 1 video"},
		},
		{
			name: "finished stream", link: videoURL, resolver: stream("was_live", time.Time{}),
			kind: domain.JobVideo, reply: []string{"Queued 1 video"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			bot, client, store := telegramBotWithLimits(t, test.resolver, func(options *Options) {
				options.Now = func() time.Time { return now }
			})
			send(t, bot, 1, test.link)
			preview := lastSent(t, client)
			wantText(t, preview.message.Text, test.preview...)
			tap(t, bot, preview, "archive:")
			wantText(t, lastEdit(t, client).message.Text, test.reply...)
			jobs := storedJobs(t, store)
			if len(jobs) != 1 || jobs[0].URL != test.link || jobs[0].Kind != test.kind ||
				!jobs[0].NotBefore.Equal(test.notBefore) {
				t.Fatalf("jobs = %+v, want one %s job not before %s", jobs, test.kind, test.notBefore)
			}
		})
	}
}

func TestLiveLinkOfARunningVideoJobIsExplained(t *testing.T) {
	t.Parallel()

	resolver := previewResolver()
	info := resolver.infos[videoURL]
	info.LiveStatus = "is_live"
	resolver.infos[videoURL] = info
	bot, client, store := telegramBotWithLimits(t, resolver, nil)
	finishJob(t, store, domain.Job{URL: videoURL, UserID: 1, ChatID: 100}, domain.JobDownloading, "")
	send(t, bot, 1, videoURL)
	tap(t, bot, lastSent(t, client), "archive:")
	wantText(t, lastEdit(t, client).message.Text, "Downloading:", "no live recording was started")
}

func TestPreviewWarnsAboutClosedVideos(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		availability string
		age          int
		cookies      string
		want         string
	}{
		{availability: "public"},
		// Most sites do not say who may see a video.
		{availability: ""},
		{availability: "", cookies: "/session/cookies.txt"},
		{availability: "unlisted"},
		{availability: "needs_auth", cookies: "/session/cookies.txt"},
		{availability: "public", age: 18, cookies: "/session/cookies.txt"},
		{availability: "needs_auth", want: "waits until you add one"},
		{availability: "public", age: 18, want: "waits until you add the login of an age-verified account"},
		{availability: "private", want: "It is skipped, unless"},
		{availability: "private", cookies: "/session/cookies.txt", want: "It is skipped, unless"},
		{availability: "subscriber_only", want: "It is skipped, unless"},
		{availability: "subscriber_only", cookies: "/session/cookies.txt", want: "It is skipped, unless"},
	} {
		resolver := previewResolver()
		info := resolver.infos[videoURL]
		info.Availability, info.AgeLimit = tt.availability, tt.age
		resolver.infos[videoURL] = info
		bot, client, _ := telegramBotWithLimits(t, resolver, func(options *Options) {
			options.DefaultOptions.Fetch.CookiesFile = tt.cookies
		})
		send(t, bot, 1, videoURL)
		text := lastSent(t, client).message.Text
		if tt.want == "" {
			rejectText(t, text, "Needs attention", "skipped", "members", "waits", "cookies")
			continue
		}
		wantText(t, text, tt.want)
	}
}

func TestPlaylistPreviewSurvivesItsFirstVideo(t *testing.T) {
	t.Parallel()

	const list = "https://www.youtube.com/playlist?list=PLaaaaaaaaaaaaaaaa"
	for err, note := range map[error]string{
		domain.ErrUnavailable: "", domain.ErrMembersOnly: "", domain.ErrBotCheck: "youtube.com asked for a bot check",
	} {
		resolver := previewResolver()
		resolver.entries[list] = []ports.Entry{
			{ID: "gone", URL: "https://www.youtube.com/watch?v=ccccccccccc", Title: "First title"}, {ID: "b", URL: video2URL},
		}
		resolver.probeErr = map[string]error{"https://www.youtube.com/watch?v=ccccccccccc": err}
		bot, client, _ := telegramBotWithLimits(t, resolver, nil)
		send(t, bot, 1, list)
		text := lastSent(t, client).message.Text
		wantText(t, text, "Archive preview", "First title", "Videos: 2", note)
	}
}
