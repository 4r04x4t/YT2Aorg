package bot

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestHelpListsExactlyTheRealCommands(t *testing.T) {
	t.Parallel()

	common := []string{
		"/cancel", "/channels", "/help", "/history", "/job", "/lang", "/queue", "/retry", "/start",
	}
	admin := append([]string{"/check", "/routes", "/stats", "/users"}, common...)
	slices.Sort(admin)
	command := regexp.MustCompile(`(?m)(?:^|\s)(/[a-z]+)`)
	for _, lang := range []string{"en", "hu"} {
		for userID, want := range map[int64][]string{1: admin, 2: common} {
			t.Run(fmt.Sprintf("%s user %d", lang, userID), func(t *testing.T) {
				t.Parallel()
				bot, client, _ := twoUserBot(t, func(options *Options) {
					for i := range options.Users {
						options.Users[i].Language = lang
					}
				})
				send(t, bot, userID, "/help")
				var listed []string
				for _, match := range command.FindAllStringSubmatch(lastSent(t, client).message.Text, -1) {
					listed = append(listed, match[1])
				}
				slices.Sort(listed)
				if listed = slices.Compact(listed); !slices.Equal(listed, want) {
					t.Errorf("help lists %v, want %v", listed, want)
				}
				for _, name := range listed {
					send(t, bot, userID, name)
					rejectText(t, lastSent(t, client).message.Text,
						bot.t(lang, "bot.unknown_command"), bot.t(lang, "bot.admin_only"))
				}
			})
		}
	}
}

func TestRetryRespectsTheQueueLimit(t *testing.T) {
	t.Parallel()

	bot, client, store := twoUserBot(t, func(options *Options) { options.MaxQueuedJobs = 2 })
	queuedOf := func(userID int64) int {
		jobs, err := store.List(t.Context(), domain.JobFilter{
			UserID: userID, States: []domain.JobState{domain.JobQueued},
		}, domain.JobPage{Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		return len(jobs)
	}
	stopped := func(owner int64, name string, state domain.JobState) domain.Job {
		return finishJob(t, store, domain.Job{
			ID: name, URL: "https://example.test/" + name, UserID: owner, ChatID: 99 + owner,
		}, state, "unknown")
	}
	for i := range 6 {
		stopped(2, fmt.Sprintf("cancelled-%d", i), domain.JobCancelled)
	}
	blocked := stopped(1, "blocked", domain.JobBlocked)
	stopped(1, "blocked-2", domain.JobBlocked)
	command := stopped(0, "command-line", domain.JobFailed)

	for i := range 6 {
		send(t, bot, 2, fmt.Sprintf("/retry cancelled-%d", i))
	}
	if got := queuedOf(2); got != 2 {
		t.Errorf("retries queued %d jobs with a limit of 2", got)
	}
	wantText(t, lastSent(t, client).message.Text, "queue limit", "at most 2")

	// The administrator cannot fill another user's queue either.
	send(t, bot, 1, "/retry cancelled-5")
	wantText(t, lastSent(t, client).message.Text, "queue limit")

	// Blocked jobs count already, and command-line jobs belong to nobody.
	for _, job := range []domain.Job{blocked, command} {
		send(t, bot, 1, "/retry "+job.ID)
		wantText(t, lastSent(t, client).message.Text, "queued for retry")
	}
}

func TestRetryOfAReplacedJobIsExplained(t *testing.T) {
	t.Parallel()

	bot, client, store := twoUserBot(t, nil)
	old := finishJob(t, store, domain.Job{URL: videoURL, UserID: 2, ChatID: 101}, domain.JobFailed, "unknown")
	newer := mustDispatchEnqueue(t, store, domain.Job{ID: "newer", URL: videoURL, UserID: 1, ChatID: 100})
	send(t, bot, 2, "/retry "+old.ID)
	reply := lastSent(t, client).message.Text
	wantText(t, reply, "another unfinished job for the same link")
	rejectText(t, reply, newer.ID)
}

func TestJobRepliesNameStateAndNextStep(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	client := &fakeTelegramClient{}
	bot := mustBot(t, store, previewResolver(), client, func(options *Options) {
		options.Now = func() time.Time { return now }
	})
	job := mustDispatchEnqueue(t, store, domain.Job{ID: "capped", URL: videoURL, UserID: 1, ChatID: 100})
	leased, _, err := store.Lease(t.Context(), "worker", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	leased.ErrorKind = "data_cap"
	if err := store.Defer(t.Context(), leased, time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	send(t, bot, 1, "/queue")
	wantText(t, lastSent(t, client).message.Text,
		"Queued: capped", "Paused until 2027-01-01 00:00 UTC", "data cap", "continues by itself")

	now = time.Date(2027, time.January, 1, 0, 0, 1, 0, time.UTC)
	leased, _, err = store.Lease(t.Context(), "worker", time.Hour)
	if err != nil || leased.ID != job.ID {
		t.Fatalf("lease = %s, %v", leased.ID, err)
	}
	leased.State, leased.ErrorKind, leased.Identifier = domain.JobBlocked, "item_ownership_unverified", "youtube-aaaaaaaaaaa"
	if err := store.Complete(t.Context(), leased); err != nil {
		t.Fatal(err)
	}
	send(t, bot, 1, "/job capped")
	reply := lastSent(t, client)
	wantText(t, reply.message.Text, "Blocked: capped", "https://archive.org/details/youtube-aaaaaaaaaaa", "Next step:",
		"yt2aorg jobs retry --item-is-mine capped", "/retry capped")
	if len(reply.message.Buttons) != 1 {
		t.Error("a blocked job has no Retry button")
	}
}

func TestCancelUpdatesTheProgressMessage(t *testing.T) {
	t.Parallel()

	bot, client, store := twoUserBot(t, nil)
	job := finishJob(t, store, domain.Job{
		ID: "running", URL: videoURL, UserID: 2, ChatID: 101, MessageID: 77,
	}, domain.JobDownloading, "")
	client.editErr = nil
	send(t, bot, 2, "/cancel "+job.ID)
	edit := lastEdit(t, client)
	if edit.chatID != 101 || edit.messageID != 77 || !strings.Contains(edit.message.Text, "Cancelled") {
		t.Fatalf("progress message = %+v", edit)
	}
	wantText(t, lastSent(t, client).message.Text, "running was cancelled")
}

// The worker reports its next step before it learns of the cancellation.
func TestLateProgressKeepsTheCancellation(t *testing.T) {
	t.Parallel()

	bot, client, store := twoUserBot(t, nil)
	job := finishJob(t, store, domain.Job{URL: videoURL, UserID: 2, ChatID: 101}, domain.JobDownloading, "")
	if err := bot.Progress(t.Context(), &job); err != nil {
		t.Fatal(err)
	}
	send(t, bot, 2, "/cancel "+job.ID)
	job.State = domain.JobUploading
	if err := bot.Progress(t.Context(), &job); err != nil {
		t.Fatal(err)
	}
	if edit := lastEdit(t, client); edit.messageID != job.MessageID || edit.message.Text != "Cancelled." {
		t.Errorf("progress message = %+v", edit)
	}
	if len(bot.lastEdit) != 0 {
		t.Errorf("%d throttle entries left", len(bot.lastEdit))
	}
	sent, _, _ := client.snapshot()
	job.MessageID = 0
	if err := bot.Progress(t.Context(), &job); err != nil {
		t.Fatal(err)
	}
	if after, _, _ := client.snapshot(); len(after) != len(sent) {
		t.Error("a cancelled job started a new progress message")
	}
}

func TestNotificationDoesNotFixTheLanguage(t *testing.T) {
	t.Parallel()

	bot, client, _ := twoUserBot(t, func(options *Options) { options.Users[1].Language = "" })
	job := domain.Job{ID: "early", UserID: 2, ChatID: 101, URL: videoURL, State: domain.JobDownloading}
	if err := bot.Progress(t.Context(), &job); err != nil {
		t.Fatal(err)
	}
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{
		UserID: 2, ChatID: 101, LanguageCode: "hu-HU", Text: "/queue",
	}); err != nil {
		t.Fatal(err)
	}
	wantText(t, lastSent(t, client).message.Text, "Nincs feladat")
}

func TestCheckAnswersInTheLanguageOfTheChat(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestBot(t)
	for _, lang := range []string{"en", "hu"} {
		send(t, bot, 1, "/lang "+lang)
		send(t, bot, 1, "/check")
		wantText(t, lastSent(t, client).message.Text, "("+lang+")")
	}
}
