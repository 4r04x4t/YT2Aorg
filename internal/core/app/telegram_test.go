package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type fakeTelegramClient struct {
	mu          sync.Mutex
	sent        []telegramOutgoing
	edited      []telegramOutgoing
	answered    []string
	download    []byte
	nextID      int64
	sendErr     error
	editErr     error
	answerErr   error
	downloadErr error
}

type telegramOutgoing struct {
	chatID    int64
	messageID int64
	message   ports.TelegramMessage
}

func (f *fakeTelegramClient) Send(_ context.Context, chatID int64, message ports.TelegramMessage) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return 0, f.sendErr
	}
	f.nextID++
	f.sent = append(f.sent, telegramOutgoing{chatID: chatID, messageID: f.nextID, message: message})
	return f.nextID, nil
}

func (f *fakeTelegramClient) Edit(_ context.Context, chatID, messageID int64, message ports.TelegramMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.edited = append(f.edited, telegramOutgoing{chatID: chatID, messageID: messageID, message: message})
	return f.editErr
}

func (f *fakeTelegramClient) Answer(_ context.Context, callbackID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answered = append(f.answered, callbackID)
	return f.answerErr
}

func (f *fakeTelegramClient) Download(_ context.Context, _ string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.download...), f.downloadErr
}

func (f *fakeTelegramClient) snapshot() ([]telegramOutgoing, []telegramOutgoing, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]telegramOutgoing(nil), f.sent...),
		append([]telegramOutgoing(nil), f.edited...),
		append([]string(nil), f.answered...)
}

func TestTelegramBotIgnoresUnlistedUser(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestTelegramBot(t)
	err := bot.Handle(t.Context(), ports.TelegramUpdate{
		UserID: 999, ChatID: 100, Text: "/start", LanguageCode: "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	sent, edited, answered := client.snapshot()
	if len(sent) != 0 || len(edited) != 0 || len(answered) != 0 {
		t.Fatalf("unauthorized user got a reply: sent=%d edited=%d answered=%d",
			len(sent), len(edited), len(answered))
	}
}

func TestTelegramBotCommands(t *testing.T) {
	t.Parallel()

	t.Run("start help check users and language", func(t *testing.T) {
		bot, client, _ := newTestTelegramBot(t)
		commands := []string{"/start", "/help", "/check", "/users", "/lang hu"}
		for _, command := range commands {
			if err := bot.Handle(t.Context(), telegramUserUpdate(command)); err != nil {
				t.Fatalf("%s: %v", command, err)
			}
		}
		if err := bot.Handle(t.Context(), telegramUserUpdate("/help")); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		combined := strings.Join(messageTexts(sent), "\n")
		for _, want := range []string{"Archive", "ready", "admin", "Magyar"} {
			if !strings.Contains(combined, want) {
				t.Errorf("command output %q lacks %q", combined, want)
			}
		}
	})

	t.Run("queue job retry cancel history and stats", func(t *testing.T) {
		bot, client, store := newTestTelegramBot(t)
		queued := mustDispatchEnqueue(t, store, domain.Job{
			ID: "job-queue", URL: "https://example.test/queue", UserID: 1, ChatID: 100,
		})
		leased, ok, err := store.Lease(t.Context(), "test-worker", time.Minute)
		if err != nil || !ok {
			t.Fatalf("lease: ok=%t err=%v", ok, err)
		}
		leased.State = domain.JobBlocked
		leased.ErrorKind = "bot_check"
		leased.ErrorMessage = "needs attention"
		if err := store.Complete(t.Context(), leased); err != nil {
			t.Fatal(err)
		}
		for _, command := range []string{
			"/queue", "/job " + queued.ID, "/retry " + queued.ID,
			"/cancel " + queued.ID, "/history", "/stats",
		} {
			if err := bot.Handle(t.Context(), telegramUserUpdate(command)); err != nil {
				t.Fatalf("%s: %v", command, err)
			}
		}
		sent, _, _ := client.snapshot()
		combined := strings.Join(messageTexts(sent), "\n")
		for _, want := range []string{"job-queue", "blocked", "retry", "cancelled", "total"} {
			if !strings.Contains(strings.ToLower(combined), want) {
				t.Errorf("command output %q lacks %q", combined, want)
			}
		}
	})
}

func TestTelegramBotPreviewButtonsAndArchive(t *testing.T) {
	t.Parallel()

	bot, client, store := newTestTelegramBot(t)
	update := telegramUserUpdate("Please keep https://example.test/video")
	if err := bot.Handle(t.Context(), update); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	if len(sent) != 1 {
		t.Fatalf("sent = %d, want one preview", len(sent))
	}
	preview := sent[0].message
	for _, want := range []string{"Preview title", "example.test", "preservation"} {
		if !strings.Contains(preview.Text, want) {
			t.Errorf("preview %q lacks %q", preview.Text, want)
		}
	}
	if strings.Contains(preview.Text, "\x1b") || len(preview.Buttons) == 0 {
		t.Fatalf("unsafe or buttonless preview: %+v", preview)
	}
	actions := buttonTexts(preview.Buttons)
	for _, want := range []string{"Archive", "Quality", "Collection", "Cancel"} {
		if !strings.Contains(actions, want) {
			t.Errorf("buttons %q lack %q", actions, want)
		}
	}

	archive := callbackByPrefix(t, preview, "archive:")
	archive.UserID = 1
	archive.ChatID = 100
	archive.CallbackID = "callback-1"
	archive.CallbackMessageID = sent[0].messageID
	if err := bot.Handle(t.Context(), archive); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.List(t.Context(), domain.JobFilter{UserID: 1}, domain.JobPage{})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].URL != "https://example.test/video" ||
		jobs[0].Options.Collection != "preservation" {
		t.Fatalf("jobs = %+v", jobs)
	}
}

func TestTelegramBotCollectionQualityAndCancelCallbacks(t *testing.T) {
	t.Parallel()

	bot, client, store := newTestTelegramBot(t)
	if err := bot.Handle(t.Context(), telegramUserUpdate(videoURL)); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	preview := sent[0].message

	quality := callbackByPrefix(t, preview, "quality:")
	quality.UserID, quality.ChatID, quality.CallbackID = 1, 100, "quality"
	quality.CallbackMessageID = sent[0].messageID
	if err := bot.Handle(t.Context(), quality); err != nil {
		t.Fatal(err)
	}
	_, edited, _ := client.snapshot()
	qualityChoices := edited[len(edited)-1].message
	separate := callbackByPrefix(t, qualityChoices, "streams:separate:")
	separate.UserID, separate.ChatID, separate.CallbackID = 1, 100, "separate"
	separate.CallbackMessageID = sent[0].messageID
	if err := bot.Handle(t.Context(), separate); err != nil {
		t.Fatal(err)
	}

	collection := callbackByPrefix(t, preview, "collection:")
	collection.UserID, collection.ChatID, collection.CallbackID = 1, 100, "collection"
	collection.CallbackMessageID = sent[0].messageID
	if err := bot.Handle(t.Context(), collection); err != nil {
		t.Fatal(err)
	}
	reply := telegramUserUpdate("new_collection")
	if err := bot.Handle(t.Context(), reply); err != nil {
		t.Fatal(err)
	}
	archive := callbackByPrefix(t, preview, "archive:")
	archive.UserID, archive.ChatID, archive.CallbackID = 1, 100, "archive"
	archive.CallbackMessageID = sent[0].messageID
	if err := bot.Handle(t.Context(), archive); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.List(t.Context(), domain.JobFilter{UserID: 1}, domain.JobPage{})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Options.Collection != "new_collection" ||
		jobs[0].Options.Fetch.Streams != domain.StreamsSeparate {
		t.Fatalf("queued options = %+v", jobs)
	}

	bot2, client2, _ := newTestTelegramBot(t)
	if err := bot2.Handle(t.Context(), telegramUserUpdate(video2URL)); err != nil {
		t.Fatal(err)
	}
	sent2, _, _ := client2.snapshot()
	cancel := callbackByPrefix(t, sent2[0].message, "cancel:")
	cancel.UserID, cancel.ChatID, cancel.CallbackID = 1, 100, "cancel"
	cancel.CallbackMessageID = sent2[0].messageID
	if err := bot2.Handle(t.Context(), cancel); err != nil {
		t.Fatal(err)
	}
	_, edited2, _ := client2.snapshot()
	if len(edited2) == 0 || !strings.Contains(strings.ToLower(edited2[len(edited2)-1].message.Text), "cancel") {
		t.Fatalf("cancel edit = %+v", edited2)
	}
}

func TestTelegramBotTextDocumentCreatesPreviews(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestTelegramBot(t)
	client.download = []byte(videoURL + "\n# comment\n" + video2URL + "\n")
	err := bot.Handle(t.Context(), ports.TelegramUpdate{
		UserID: 1, ChatID: 100, LanguageCode: "en",
		Document: &ports.TelegramDocument{ID: "doc-1", Name: "links.txt", Size: int64(len(client.download))},
	})
	if err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	if len(sent) != 2 {
		t.Fatalf("sent = %d previews, want 2", len(sent))
	}
}

func TestTelegramBotProgressIsEditedAndThrottled(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	bot, client, _ := newTestTelegramBot(t)
	bot.Now = func() time.Time { return now }
	job := domain.Job{
		ID: "job-1", UserID: 1, ChatID: 100, URL: videoURL,
		State: domain.JobDownloading, Identifier: "youtube-test",
	}
	if err := bot.Progress(t.Context(), &job); err != nil {
		t.Fatal(err)
	}
	firstID := job.MessageID
	job.State = domain.JobUploading
	if err := bot.Progress(t.Context(), &job); err != nil {
		t.Fatal(err)
	}
	_, edits, _ := client.snapshot()
	if len(edits) != 0 {
		t.Fatalf("throttled progress edited %d times", len(edits))
	}
	now = now.Add(bot.EditInterval)
	job.State = domain.JobVerifying
	if err := bot.Progress(t.Context(), &job); err != nil {
		t.Fatal(err)
	}
	_, edits, _ = client.snapshot()
	if len(edits) != 1 || edits[0].messageID != firstID {
		t.Fatalf("progress edits = %+v", edits)
	}

	job.State = domain.JobDone
	job.ItemURL = "https://archive.org/details/example"
	if err := bot.Complete(t.Context(), &job); err != nil {
		t.Fatal(err)
	}
	_, edits, _ = client.snapshot()
	if len(edits) != 2 || !strings.Contains(edits[len(edits)-1].message.Text, job.ItemURL) {
		t.Fatalf("terminal edits = %+v", edits)
	}
}

func TestTelegramBotUsesHungarianAndHidesSecrets(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestTelegramBot(t)
	job := domain.Job{
		ID: "job-1", UserID: 2, ChatID: 101, URL: videoURL, State: domain.JobBlocked,
		ErrorKind: "bot_check", ErrorMessage: "s3cr3t",
		Options: domain.JobOptions{Fetch: domain.FetchOptions{
			Proxy: "socks5://alice:s3cr3t@203.0.113.2:1080",
		}},
	}
	if err := bot.Complete(t.Context(), &job); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	if len(sent) != 1 || !strings.Contains(sent[0].message.Text, "robot") {
		t.Fatalf("Hungarian completion = %+v", sent)
	}
	for _, secret := range []string{"s3cr3t", "alice"} {
		if strings.Contains(sent[0].message.Text, secret) {
			t.Fatalf("completion leaked %q: %q", secret, sent[0].message.Text)
		}
	}
}

func TestTelegramBotChannelCommands(t *testing.T) {
	t.Parallel()

	bot, client, store := newTestTelegramBot(t)
	id := "UC0000000000000000000001"
	url := "https://www.youtube.com/channel/" + id
	commands := []string{
		"/channels add " + url + " preservation auto=true delay=1h",
		"/channels list",
		"/channels set " + id + " collection=science auto=false",
		"/channels list",
		"/channels pause " + id,
		"/channels resume " + id,
	}
	for _, command := range commands {
		if err := bot.Handle(t.Context(), telegramUserUpdate(command)); err != nil {
			t.Fatalf("%s: %v", command, err)
		}
	}
	channel, err := store.GetChannel(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if channel.Collection != "science" || channel.Auto || channel.Paused {
		t.Fatalf("channel = %+v", channel)
	}
	sent, _, _ := client.snapshot()
	joined := strings.Join(messageTexts(sent), "\n")
	for _, want := range []string{id, "Watching", "science"} {
		if !strings.Contains(joined, want) {
			t.Errorf("channel messages %q lack %q", joined, want)
		}
	}
	if err := bot.Handle(t.Context(), telegramUserUpdate("/channels remove "+id)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetChannel(t.Context(), id); !errors.Is(err, domain.ErrChannelNotFound) {
		t.Fatalf("removed channel = %v", err)
	}
}

func TestTelegramChannelOptionParsing(t *testing.T) {
	t.Parallel()

	options, auto, err := parseTelegramChannelOptions([]string{
		"sections=videos,streams",
		"interval=30m",
		"cron=0 * * * *",
		"quiet=22:00-06:00",
		"delay=2h",
		"max-videos=7",
		"max-bytes=1000000",
		"backfill=true",
		"chat=messages",
		"auto=false",
	})
	if err != nil {
		t.Fatal(err)
	}
	if auto || len(options.Sections) != 2 || options.Interval != 30*time.Minute ||
		options.Cron != "0 * * * *" || options.QuietStart != "22:00" ||
		options.Delay != 2*time.Hour || options.DailyVideos != 7 ||
		options.DailyBytes != 1_000_000 || !options.Backfill ||
		options.Chat != domain.ChatMessages {
		t.Fatalf("options = %+v auto=%t", options, auto)
	}
}

func TestTelegramChannelOptionApplication(t *testing.T) {
	t.Parallel()

	channel := domain.Channel{Options: domain.ChannelOptions{}}
	err := applyTelegramChannelValues(&channel, []string{
		"collection=science",
		"auto=false",
		"paused=true",
		"sections=shorts",
		"interval=1h",
		"cron=*/30 * * * *",
		"quiet=01:00-02:00",
		"delay=3h",
		"max-videos=9",
		"max-bytes=2000000",
		"backfill=true",
		"chat=messages+avatars",
	})
	if err != nil {
		t.Fatal(err)
	}
	if channel.Collection != "science" || channel.Auto || !channel.Paused ||
		channel.Options.Cron == "" || channel.Options.Interval != 0 ||
		channel.Options.DailyBytes != 2_000_000 ||
		channel.Options.Chat != domain.ChatMessagesAndAvatars {
		t.Fatalf("channel = %+v", channel)
	}
}

func TestTelegramChannelOptionErrors(t *testing.T) {
	t.Parallel()

	invalid := [][]string{
		{"broken"}, {"unknown=value"}, {"interval=later"}, {"max-videos=many"},
		{"max-bytes=many"}, {"backfill=maybe"}, {"auto=maybe"}, {"quiet=bad"},
	}
	for _, values := range invalid {
		if _, _, err := parseTelegramChannelOptions(values); err == nil {
			t.Errorf("invalid options %v accepted", values)
		}
	}
}

func TestTelegramChannelErrorsAndOwnership(t *testing.T) {
	t.Parallel()

	bot, client, store := newTestTelegramBot(t)
	channel, err := bot.channels.Add(t.Context(), ChannelAdd{
		URL:        "https://example.test/source",
		Collection: "preservation",
		Auto:       true,
		UserID:     1,
		ChatID:     100,
	})
	if err != nil {
		t.Fatal(err)
	}
	userTwo := ports.TelegramUpdate{UserID: 2, ChatID: 101, LanguageCode: "hu"}
	for _, command := range []string{
		"/channels pause " + channel.ID,
		"/channels remove missing",
		"/channels set missing collection=x",
		"/channels add",
		"/channels wat",
	} {
		update := userTwo
		update.Text = command
		if err := bot.Handle(t.Context(), update); err != nil {
			t.Fatalf("%s: %v", command, err)
		}
	}
	sent, _, _ := client.snapshot()
	if len(sent) < 5 {
		t.Fatalf("channel error replies = %+v", sent)
	}
	if _, err := store.GetChannel(t.Context(), channel.ID); err != nil {
		t.Fatal(err)
	}

	bot.channels = nil
	if err := bot.Handle(t.Context(), telegramUserUpdate("/channels list")); err != nil {
		t.Fatal(err)
	}
}

func TestTelegramBotValidatesOptions(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	resolver := &fakeResolver{}
	client := &fakeTelegramClient{}
	users := []TelegramUser{{ID: 1, Role: TelegramRoleAdmin}}
	tests := []struct {
		name   string
		change func(*TelegramBotOptions)
	}{
		{name: "store", change: func(options *TelegramBotOptions) { options.Store = nil }},
		{name: "resolver", change: func(options *TelegramBotOptions) { options.Resolver = nil }},
		{name: "client", change: func(options *TelegramBotOptions) { options.Client = nil }},
		{name: "ID", change: func(options *TelegramBotOptions) {
			options.Users = []TelegramUser{{ID: 0, Role: TelegramRoleAdmin}}
		}},
		{name: "role", change: func(options *TelegramBotOptions) {
			options.Users = []TelegramUser{{ID: 1, Role: "owner"}}
		}},
		{name: "duplicate", change: func(options *TelegramBotOptions) {
			options.Users = []TelegramUser{
				{ID: 1, Role: TelegramRoleAdmin},
				{ID: 1, Role: TelegramRoleUser},
			}
		}},
		{name: "no admin", change: func(options *TelegramBotOptions) {
			options.Users = []TelegramUser{{ID: 1, Role: TelegramRoleUser}}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := TelegramBotOptions{
				Store: store, Resolver: resolver, Client: client,
				Users: append([]TelegramUser(nil), users...),
			}
			tt.change(&options)
			if _, err := NewTelegramBot(options); err == nil {
				t.Fatal("invalid options accepted")
			}
		})
	}
}

func TestTelegramBotPreviewAndDocumentFailures(t *testing.T) {
	t.Parallel()

	t.Run("preview resolver", func(t *testing.T) {
		store := openDispatchStore(t, time.Now)
		client := &fakeTelegramClient{}
		resolver := &fakeResolver{entriesErr: domain.ErrBotCheck}
		bot := mustTelegramBot(t, store, resolver, client, nil)
		if err := bot.Handle(t.Context(), telegramUserUpdate(videoURL)); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		if len(sent) != 1 || !strings.Contains(sent[0].message.Text, "bot check") {
			t.Fatalf("preview error = %+v", sent)
		}
	})

	t.Run("no videos", func(t *testing.T) {
		store := openDispatchStore(t, time.Now)
		client := &fakeTelegramClient{}
		resolver := &fakeResolver{entries: map[string][]ports.Entry{}}
		bot := mustTelegramBot(t, store, resolver, client, nil)
		if err := bot.Handle(t.Context(), telegramUserUpdate(videoURL)); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		if len(sent) != 1 {
			t.Fatalf("empty preview replies = %d", len(sent))
		}
	})

	t.Run("preview send failure", func(t *testing.T) {
		store := openDispatchStore(t, time.Now)
		resolver := previewResolver()
		client := &fakeTelegramClient{sendErr: errors.New("send failed")}
		bot := mustTelegramBot(t, store, resolver, client, nil)
		if err := bot.Handle(t.Context(), telegramUserUpdate(videoURL)); err == nil {
			t.Fatal("send failure ignored")
		}
	})

	t.Run("document validation", func(t *testing.T) {
		store := openDispatchStore(t, time.Now)
		client := &fakeTelegramClient{}
		bot := mustTelegramBot(t, store, previewResolver(), client, nil)
		updates := []ports.TelegramUpdate{
			telegramUserUpdate("plain"),
			{UserID: 1, ChatID: 100, Document: &ports.TelegramDocument{
				ID: "doc", Name: "links.pdf", Size: 1,
			}},
			{UserID: 1, ChatID: 100, Document: &ports.TelegramDocument{
				ID: "doc", Name: "links.txt", Size: maxTelegramDocumentBytes + 1,
			}},
		}
		for _, update := range updates {
			if err := bot.Handle(t.Context(), update); err != nil {
				t.Fatal(err)
			}
		}
		client.download = bytes.Repeat([]byte("x"), maxTelegramDocumentBytes+1)
		err := bot.Handle(t.Context(), ports.TelegramUpdate{
			UserID: 1, ChatID: 100,
			Document: &ports.TelegramDocument{ID: "doc", Name: "links.txt", Size: 1},
		})
		if err != nil {
			t.Fatal(err)
		}
		client.downloadErr = errors.New("download failed")
		if err := bot.Handle(t.Context(), ports.TelegramUpdate{
			UserID: 1, ChatID: 100,
			Document: &ports.TelegramDocument{ID: "doc", Name: "links.txt", Size: 1},
		}); err == nil {
			t.Fatal("download failure ignored")
		}
	})
}

func TestTelegramBotReportsCommandAndOwnershipErrors(t *testing.T) {
	t.Parallel()

	bot, client, store := newTestTelegramBot(t)
	own := mustDispatchEnqueue(t, store, domain.Job{
		ID: "owned", URL: "https://example.test/owned", UserID: 1, ChatID: 100,
	})
	other := mustDispatchEnqueue(t, store, domain.Job{
		ID: "other", URL: "https://example.test/other", UserID: 2, ChatID: 101,
	})
	commands := []string{
		"/unknown", "/job", "/job missing", "/retry", "/retry missing",
		"/cancel", "/cancel missing", "/lang de", "/lang",
	}
	for _, command := range commands {
		if err := bot.Handle(t.Context(), telegramUserUpdate(command)); err != nil {
			t.Fatalf("%s: %v", command, err)
		}
	}
	userTwo := func(text string) ports.TelegramUpdate {
		return ports.TelegramUpdate{UserID: 2, ChatID: 101, LanguageCode: "hu", Text: text}
	}
	for _, command := range []string{"/job " + own.ID, "/retry " + own.ID, "/cancel " + own.ID, "/users"} {
		if err := bot.Handle(t.Context(), userTwo(command)); err != nil {
			t.Fatalf("%s: %v", command, err)
		}
	}
	if err := bot.Handle(t.Context(), userTwo("/queue")); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	if len(sent) < 10 {
		t.Fatalf("command replies = %d", len(sent))
	}
	_ = other

	checkErr := errors.New("check failed")
	bot.check = func(context.Context) (string, error) { return "", checkErr }
	if err := bot.Handle(t.Context(), telegramUserUpdate("/check")); !errors.Is(err, checkErr) {
		t.Fatalf("check error = %v", err)
	}
	bot.check = nil
	if err := bot.Handle(t.Context(), telegramUserUpdate("/check")); err != nil {
		t.Fatal(err)
	}
}

func TestTelegramBotCallbackEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("collection validation and answer error", func(t *testing.T) {
		bot, client, _ := newTestTelegramBot(t)
		if err := bot.Handle(t.Context(), telegramUserUpdate(videoURL)); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		collection := callbackByPrefix(t, sent[0].message, "collection:")
		collection.UserID, collection.ChatID = 1, 100
		collection.CallbackID = "collection"
		collection.CallbackMessageID = sent[0].messageID
		if err := bot.Handle(t.Context(), collection); err != nil {
			t.Fatal(err)
		}
		client.answerErr = errors.New("answer failed")
		if err := bot.Handle(t.Context(), collection); err == nil {
			t.Fatal("answer failure ignored")
		}
		client.answerErr = nil
		if err := bot.Handle(t.Context(), telegramUserUpdate("bad collection")); err != nil {
			t.Fatal(err)
		}
		sent, _, _ = client.snapshot()
		if !strings.Contains(sent[len(sent)-1].message.Text, "letters") {
			t.Fatalf("collection error = %q", sent[len(sent)-1].message.Text)
		}
	})

	t.Run("multi video needs collection", func(t *testing.T) {
		store := openDispatchStore(t, time.Now)
		resolver := previewResolver()
		resolver.entries["https://example.test/list"] = []ports.Entry{
			{ID: "one", Extractor: "generic", URL: videoURL},
			{ID: "two", Extractor: "generic", URL: video2URL},
		}
		client := &fakeTelegramClient{}
		bot := mustTelegramBot(t, store, resolver, client, func(options *TelegramBotOptions) {
			options.DefaultOptions.Collection = ""
		})
		if err := bot.Handle(t.Context(), telegramUserUpdate("https://example.test/list")); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		archive := callbackByPrefix(t, sent[0].message, "archive:")
		archive.UserID, archive.ChatID, archive.CallbackMessageID = 1, 100, sent[0].messageID
		if err := bot.Handle(t.Context(), archive); err != nil {
			t.Fatal(err)
		}
		jobs, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{})
		if err != nil {
			t.Fatal(err)
		}
		if len(jobs) != 0 {
			t.Fatalf("collectionless multi-video jobs = %+v", jobs)
		}
	})

	t.Run("unknown and foreign callbacks", func(t *testing.T) {
		bot, _, _ := newTestTelegramBot(t)
		updates := []ports.TelegramUpdate{
			{UserID: 1, ChatID: 100, CallbackData: "unknown:value"},
			{UserID: 2, ChatID: 101, CallbackData: "archive:missing"},
		}
		for _, update := range updates {
			if err := bot.Handle(t.Context(), update); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestTelegramNotifierOutcomeHelpers(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestTelegramBot(t)
	noChat := domain.Job{ID: "no-chat"}
	if err := bot.Progress(t.Context(), &noChat); err != nil {
		t.Fatal(err)
	}
	if err := bot.Complete(t.Context(), &noChat); err != nil {
		t.Fatal(err)
	}
	cases := []domain.Job{
		{State: domain.JobDone, ItemURL: "https://archive.org/details/done"},
		{State: domain.JobSkipped},
		{State: domain.JobSkipped, ItemURL: "https://archive.org/details/existing"},
		{State: domain.JobCancelled},
		{State: domain.JobFailed},
		{State: domain.JobBlocked, ErrorKind: "bot_check"},
		{State: domain.JobBlocked, ErrorKind: "age_restricted"},
		{State: domain.JobBlocked, ErrorKind: "needs_space"},
		{State: domain.JobBlocked, ErrorKind: "data_cap"},
		{State: domain.JobBlocked, ErrorKind: "other"},
	}
	for _, job := range cases {
		if text := bot.completionText("en", job); text == "" {
			t.Fatalf("empty completion for %+v", job)
		}
	}
	client.sendErr = errors.New("send failed")
	job := domain.Job{ChatID: 100, UserID: 1, State: domain.JobDownloading}
	if err := bot.Progress(t.Context(), &job); err == nil {
		t.Fatal("progress send error ignored")
	}
	client.sendErr = nil
	client.editErr = errors.New("edit failed")
	job.MessageID = 1
	bot.lastEdit[job.ID] = time.Time{}
	if err := bot.Progress(t.Context(), &job); err == nil {
		t.Fatal("progress edit error ignored")
	}
}

func TestTelegramBotHelpers(t *testing.T) {
	t.Parallel()

	if got := humanBytes(0); got != "-" {
		t.Fatalf("zero bytes = %q", got)
	}
	if got := humanBytes(512); got != "512 B" {
		t.Fatalf("small bytes = %q", got)
	}
	if got := humanBytes(1536); got != "1.5 KiB" {
		t.Fatalf("KiB = %q", got)
	}
	for collection, want := range map[string]bool{
		"": false, "good.collection-1": true, "with space": false, "slash/name": false,
	} {
		if got := validTelegramCollection(collection); got != want {
			t.Errorf("collection %q = %t, want %t", collection, got, want)
		}
	}
	entries := []ports.Entry{{}, {URL: videoURL}}
	if got := firstURL(entries, "fallback"); got != videoURL {
		t.Fatalf("first URL = %q", got)
	}
	if got := telegramSite("not a URL", "fallback"); got != "fallback" {
		t.Fatalf("site = %q", got)
	}
	links := extractTelegramLinks(videoURL + " and " + video2URL + " and " + videoURL)
	if len(links) != 2 {
		t.Fatalf("links = %v", links)
	}
	original := domain.JobOptions{Meta: map[string][]string{"subject": {"one"}}}
	cloned := cloneJobOptions(original)
	cloned.Meta["subject"][0] = "two"
	if original.Meta["subject"][0] != "one" {
		t.Fatal("metadata clone shares storage")
	}
}

func newTestTelegramBot(t *testing.T) (*TelegramBot, *fakeTelegramClient, interface {
	ports.JobStore
	ports.ChannelStore
}) {
	t.Helper()
	store := openDispatchStore(t, time.Now)
	resolver := &fakeResolver{
		entries: map[string][]ports.Entry{
			videoURL:                     {{ID: "aaaaaaaaaaa", Extractor: "youtube", URL: videoURL}},
			video2URL:                    {{ID: "bbbbbbbbbbb", Extractor: "youtube", URL: video2URL}},
			"https://example.test/video": {{ID: "example-video", Extractor: "generic", URL: "https://example.test/video"}},
		},
		infos: map[string]domain.Info{
			videoURL: {
				ID: "aaaaaaaaaaa", Extractor: "youtube", WebpageURL: videoURL,
				Title: "Preview title\x1b[31m", Duration: 75, FilesizeApprox: 1_500_000,
			},
			video2URL: {
				ID: "bbbbbbbbbbb", Extractor: "youtube", WebpageURL: video2URL,
				Title: "Second title", Duration: 30, FilesizeApprox: 500_000,
			},
			"https://example.test/video": {
				ID: "example-video", Extractor: "generic", WebpageURL: "https://example.test/video",
				Title: "Preview title\x1b[31m", Duration: 15, FilesizeApprox: 1_500_000,
			},
		},
	}
	client := &fakeTelegramClient{}
	bot, err := NewTelegramBot(TelegramBotOptions{
		Store:    store,
		Resolver: resolver,
		Client:   client,
		Channels: &ChannelManager{Channels: store, Resolver: resolver},
		Users: []TelegramUser{
			{ID: 1, Role: TelegramRoleAdmin, Language: "en"},
			{ID: 2, Role: TelegramRoleUser, Language: "hu"},
		},
		DefaultOptions: domain.JobOptions{
			Collection: "preservation",
			Fetch:      domain.FetchOptions{Streams: domain.StreamsMux},
		},
		Check: func(context.Context) (string, error) { return "Everything is ready.", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return bot, client, store
}

func previewResolver() *fakeResolver {
	return &fakeResolver{
		entries: map[string][]ports.Entry{
			videoURL:  {{ID: "aaaaaaaaaaa", Extractor: "youtube", URL: videoURL}},
			video2URL: {{ID: "bbbbbbbbbbb", Extractor: "youtube", URL: video2URL}},
		},
		infos: map[string]domain.Info{
			videoURL: {
				ID: "aaaaaaaaaaa", Extractor: "youtube", WebpageURL: videoURL,
				Title: "Title", Duration: 60, FilesizeApprox: 1_000,
			},
			video2URL: {
				ID: "bbbbbbbbbbb", Extractor: "youtube", WebpageURL: video2URL,
				Title: "Second", Duration: 30, FilesizeApprox: 500,
			},
		},
	}
}

func mustTelegramBot(
	t *testing.T,
	store ports.JobStore,
	resolver ports.Resolver,
	client ports.TelegramClient,
	change func(*TelegramBotOptions),
) *TelegramBot {
	t.Helper()
	options := TelegramBotOptions{
		Store: store, Resolver: resolver, Client: client,
		Users: []TelegramUser{{ID: 1, Role: TelegramRoleAdmin, Language: "en"}},
		DefaultOptions: domain.JobOptions{
			Collection: "preservation",
		},
	}
	if change != nil {
		change(&options)
	}
	bot, err := NewTelegramBot(options)
	if err != nil {
		t.Fatal(err)
	}
	return bot
}

func telegramUserUpdate(text string) ports.TelegramUpdate {
	return ports.TelegramUpdate{
		UserID: 1, ChatID: 100, LanguageCode: "en", MessageID: 10, Text: text,
	}
}

func callbackByPrefix(t *testing.T, message ports.TelegramMessage, prefix string) ports.TelegramUpdate {
	t.Helper()
	for _, row := range message.Buttons {
		for _, button := range row {
			if strings.HasPrefix(button.CallbackData, prefix) {
				return ports.TelegramUpdate{CallbackData: button.CallbackData}
			}
		}
	}
	t.Fatalf("no callback %q in %+v", prefix, message.Buttons)
	return ports.TelegramUpdate{}
}

func messageTexts(messages []telegramOutgoing) []string {
	texts := make([]string, len(messages))
	for i := range messages {
		texts[i] = messages[i].message.Text
	}
	return texts
}

func buttonTexts(rows [][]ports.TelegramButton) string {
	var parts []string
	for _, row := range rows {
		for _, button := range row {
			parts = append(parts, fmt.Sprintf("%s=%s", button.Text, button.CallbackData))
		}
	}
	return strings.Join(parts, " ")
}

var _ ports.TelegramClient = (*fakeTelegramClient)(nil)
