package bot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	videoURL  = "https://www.youtube.com/watch?v=aaaaaaaaaaa"
	video2URL = "https://www.youtube.com/watch?v=bbbbbbbbbbb"
)

type fakeResolver struct {
	mu         sync.Mutex
	entries    map[string][]ports.Entry
	entriesErr error
	infos      map[string]domain.Info
	probeErr   map[string]error
	probed     []string
}

func (f *fakeResolver) Entries(_ context.Context, url string, _ domain.FetchOptions) ([]ports.Entry, error) {
	if f.entriesErr != nil {
		return nil, f.entriesErr
	}
	return f.entries[url], nil
}

func (f *fakeResolver) Probe(_ context.Context, url string, _ domain.FetchOptions) (domain.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probed = append(f.probed, url)
	if err := f.probeErr[url]; err != nil {
		return domain.Info{}, err
	}
	info, ok := f.infos[url]
	if !ok {
		return domain.Info{}, errors.New("no such video")
	}
	return info, nil
}

func openDispatchStore(t *testing.T, now func() time.Time) *sqlstore.Store {
	t.Helper()
	store, err := sqlstore.Open(t.Context(), filepath.Join(t.TempDir(), "jobs.sqlite"), sqlstore.WithNow(now))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func mustDispatchEnqueue(t *testing.T, store ports.JobStore, job domain.Job) domain.Job {
	t.Helper()
	stored, err := store.Enqueue(t.Context(), job)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	return stored
}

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

func TestBotIgnoresUnlistedUser(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestBot(t)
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

type proxyListingStore struct {
	ports.JobStore
	proxies []domain.Proxy
	err     error
}

func (s *proxyListingStore) ListProxies(context.Context, domain.ProxyFilter) ([]domain.Proxy, error) {
	return s.proxies, s.err
}

func TestBotProxiesIsAdminOnlyAndMasksCredentials(t *testing.T) {
	bot, client, jobs := newTestBot(t)
	bot.store = &proxyListingStore{
		JobStore: jobs,
		proxies: []domain.Proxy{{
			ID: "proxy", Label: "home", URL: "socks5://user:secret@proxy.example:1080",
		}},
	}
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{UserID: 2, ChatID: 200, Text: "/proxies"}); err != nil {
		t.Fatal(err)
	}
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{UserID: 1, ChatID: 100, Text: "/proxies"}); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	if len(sent) != 2 || !strings.Contains(sent[0].message.Text, "rendszergazdáknak") {
		t.Fatalf("admin authorization reply = %+v", sent)
	}
	if !strings.Contains(sent[1].message.Text, "home") ||
		!strings.Contains(sent[1].message.Text, "proxy") ||
		!strings.Contains(sent[1].message.Text, "redacted") ||
		strings.Contains(sent[1].message.Text, "secret") {
		t.Fatalf("proxy listing leaked credentials or omitted details: %q", sent[1].message.Text)
	}
}

func TestBotProxiesHandlesUnavailableAndEmptyStores(t *testing.T) {
	bot, client, jobs := newTestBot(t)
	bot.store = &failingBotStore{JobStore: jobs}
	if err := bot.commandProxies(t.Context(), 100, "en"); err == nil {
		t.Fatal("proxy listing without access storage succeeded")
	}

	bot.store = &proxyListingStore{JobStore: jobs}
	if err := bot.commandProxies(t.Context(), 100, "en"); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	if len(sent) != 1 || !strings.Contains(sent[0].message.Text, "No proxies") {
		t.Fatalf("empty proxy listing = %+v", sent)
	}

	storeErr := errors.New("list proxies failed")
	bot.store = &proxyListingStore{JobStore: jobs, err: storeErr}
	if err := bot.commandProxies(t.Context(), 100, "en"); !errors.Is(err, storeErr) {
		t.Fatalf("proxy storage error = %v", err)
	}
}

func TestBotCommands(t *testing.T) {
	t.Parallel()

	t.Run("start help check users and language", func(t *testing.T) {
		bot, client, _ := newTestBot(t)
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
		bot, client, store := newTestBot(t)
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

func TestBotPreviewButtonsAndArchive(t *testing.T) {
	t.Parallel()

	bot, client, store := newTestBot(t)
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

func TestBotCollectionQualityAndCancelCallbacks(t *testing.T) {
	t.Parallel()

	bot, client, store := newTestBot(t)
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

	bot2, client2, _ := newTestBot(t)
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

func TestBotTextDocumentCreatesPreviews(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestBot(t)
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

func TestBotProgressIsEditedAndThrottled(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	bot, client, _ := newTestBot(t)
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

func TestBotUsesHungarianAndHidesSecrets(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestBot(t)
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

func TestBotValidatesOptions(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	resolver := &fakeResolver{}
	client := &fakeTelegramClient{}
	users := []User{{ID: 1, Role: RoleAdmin}}
	tests := []struct {
		name   string
		change func(*Options)
	}{
		{name: "store", change: func(options *Options) { options.Store = nil }},
		{name: "resolver", change: func(options *Options) { options.Resolver = nil }},
		{name: "client", change: func(options *Options) { options.Client = nil }},
		{name: "ID", change: func(options *Options) {
			options.Users = []User{{ID: 0, Role: RoleAdmin}}
		}},
		{name: "role", change: func(options *Options) {
			options.Users = []User{{ID: 1, Role: "owner"}}
		}},
		{name: "duplicate", change: func(options *Options) {
			options.Users = []User{
				{ID: 1, Role: RoleAdmin},
				{ID: 1, Role: RoleUser},
			}
		}},
		{name: "no admin", change: func(options *Options) {
			options.Users = []User{{ID: 1, Role: RoleUser}}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := Options{
				Store: store, Resolver: resolver, Client: client,
				Users: append([]User(nil), users...),
			}
			tt.change(&options)
			if _, err := New(options); err == nil {
				t.Fatal("invalid options accepted")
			}
		})
	}
}

func TestBotPreviewAndDocumentFailures(t *testing.T) {
	t.Parallel()

	t.Run("preview resolver", func(t *testing.T) {
		store := openDispatchStore(t, time.Now)
		client := &fakeTelegramClient{}
		resolver := &fakeResolver{entriesErr: domain.ErrBotCheck}
		bot := mustBot(t, store, resolver, client, nil)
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
		bot := mustBot(t, store, resolver, client, nil)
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
		bot := mustBot(t, store, resolver, client, nil)
		if err := bot.Handle(t.Context(), telegramUserUpdate(videoURL)); err == nil {
			t.Fatal("send failure ignored")
		}
	})

	t.Run("document validation", func(t *testing.T) {
		store := openDispatchStore(t, time.Now)
		client := &fakeTelegramClient{}
		bot := mustBot(t, store, previewResolver(), client, nil)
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

func TestBotReportsCommandAndOwnershipErrors(t *testing.T) {
	t.Parallel()

	bot, client, store := newTestBot(t)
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
	sent, _, _ = client.snapshot()
	if !strings.Contains(sent[len(sent)-1].message.Text, "Something went wrong") {
		t.Fatalf("generic update error reply = %q", sent[len(sent)-1].message.Text)
	}
	bot.check = nil
	if err := bot.Handle(t.Context(), telegramUserUpdate("/check")); err != nil {
		t.Fatal(err)
	}
}

func TestBotReportsInvalidJobTransitions(t *testing.T) {
	t.Parallel()

	bot, client, store := newTestBot(t)
	queued := mustDispatchEnqueue(t, store, domain.Job{
		ID: "queued", URL: "https://example.test/queued", UserID: 1, ChatID: 100,
	})
	if err := bot.Handle(t.Context(), telegramUserUpdate("/retry "+queued.ID)); err != nil {
		t.Fatal(err)
	}
	if err := bot.Handle(t.Context(), telegramUserUpdate("/cancel "+queued.ID)); err != nil {
		t.Fatal(err)
	}
	if err := bot.Handle(t.Context(), telegramUserUpdate("/cancel "+queued.ID)); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	combined := strings.Join(messageTexts(sent), "\n")
	for _, want := range []string{"cannot be retried", "cancelled", "already cancelled"} {
		if !strings.Contains(strings.ToLower(combined), want) {
			t.Fatalf("transition replies %q lack %q", combined, want)
		}
	}
}

func TestBotBoundsAndPaginatesMessages(t *testing.T) {
	t.Parallel()

	t.Run("external fields and UTF-16 pages", func(t *testing.T) {
		bot, client, _ := newTestBot(t)
		field := strings.Repeat("😀", 300)
		if units := testTelegramUTF16Units(botText(field)); units > 400 {
			t.Fatalf("external field uses %d UTF-16 units", units)
		}
		text := strings.Repeat("😀", 2_049) + "\nsecond line"
		if err := bot.sendText(t.Context(), 100, text); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		if len(sent) < 2 {
			t.Fatalf("long message was not paginated: %d page(s)", len(sent))
		}
		combined := strings.Builder{}
		for _, outgoing := range sent {
			if units := testTelegramUTF16Units(outgoing.message.Text); units > 4_096 {
				t.Fatalf("page uses %d UTF-16 units: %q", units, outgoing.message.Text)
			}
			combined.WriteString(outgoing.message.Text)
		}
		if combined.String() != text {
			t.Fatalf("paginated text = %q, want exact input", combined.String())
		}
	})

	t.Run("queue list", func(t *testing.T) {
		bot, client, store := newTestBot(t)
		for i := range 20 {
			mustDispatchEnqueue(t, store, domain.Job{
				ID:     fmt.Sprintf("job-%02d", i),
				URL:    "https://example.test/" + fmt.Sprintf("%02d-", i) + strings.Repeat("x", 700),
				UserID: 1, ChatID: 100,
			})
		}
		if err := bot.Handle(t.Context(), telegramUserUpdate("/queue")); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		if len(sent) < 2 {
			t.Fatalf("queue list was not paginated: %d page(s)", len(sent))
		}
		for _, outgoing := range sent {
			if units := testTelegramUTF16Units(outgoing.message.Text); units > 4_096 {
				t.Fatalf("queue page uses %d UTF-16 units", units)
			}
		}
	})
}

//nolint:gocyclo // The table-like subtests keep the complete abuse-limit matrix together.
func TestBotLimitsAbuse(t *testing.T) {
	t.Parallel()

	t.Run("pending previews and expiry", func(t *testing.T) {
		now := time.Now()
		store := openDispatchStore(t, time.Now)
		client := &fakeTelegramClient{}
		bot := mustBot(t, store, previewResolver(), client, func(options *Options) {
			options.MaxPendingPreviews = 1
			options.PreviewTTL = time.Minute
			options.Now = func() time.Time { return now }
		})
		if err := bot.Handle(t.Context(), telegramUserUpdate(videoURL)); err != nil {
			t.Fatal(err)
		}
		if err := bot.Handle(t.Context(), telegramUserUpdate(video2URL)); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		if !strings.Contains(sent[len(sent)-1].message.Text, "pending previews") {
			t.Fatalf("preview limit reply = %q", sent[len(sent)-1].message.Text)
		}
		now = now.Add(2 * time.Minute)
		if err := bot.Handle(t.Context(), telegramUserUpdate(video2URL)); err != nil {
			t.Fatal(err)
		}
		bot.mu.Lock()
		previews := len(bot.previews)
		bot.mu.Unlock()
		if previews != 1 {
			t.Fatalf("expired previews retained capacity: %d", previews)
		}
	})

	t.Run("entries per link", func(t *testing.T) {
		resolver := previewResolver()
		resolver.entries[videoURL] = append(resolver.entries[videoURL], ports.Entry{
			ID: "second", URL: video2URL, Extractor: "youtube",
		})
		bot, client, _ := telegramBotWithLimits(t, resolver, func(options *Options) {
			options.MaxEntriesPerLink = 1
		})
		if err := bot.Handle(t.Context(), telegramUserUpdate(videoURL)); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		if !strings.Contains(sent[len(sent)-1].message.Text, "too many videos") {
			t.Fatalf("entry limit reply = %q", sent[len(sent)-1].message.Text)
		}
		if len(bot.previews) != 0 {
			t.Fatal("over-limit entry list was retained")
		}
	})

	t.Run("queued jobs per user", func(t *testing.T) {
		bot, client, store := telegramBotWithLimits(t, previewResolver(), func(options *Options) {
			options.MaxQueuedJobs = 1
		})
		mustDispatchEnqueue(t, store, domain.Job{
			ID: "existing", URL: "https://example.test/existing", UserID: 1, ChatID: 100,
		})
		if err := bot.Handle(t.Context(), telegramUserUpdate(videoURL)); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		archive := callbackByPrefix(t, sent[0].message, "archive:")
		archive.UserID, archive.ChatID, archive.CallbackID = 1, 100, "archive"
		archive.CallbackMessageID = sent[0].messageID
		if err := bot.Handle(t.Context(), archive); err != nil {
			t.Fatal(err)
		}
		jobs, err := store.List(t.Context(), domain.JobFilter{UserID: 1}, domain.JobPage{})
		if err != nil {
			t.Fatal(err)
		}
		if len(jobs) != 1 {
			t.Fatalf("queue limit allowed %d jobs", len(jobs))
		}
		sent, _, _ = client.snapshot()
		if !strings.Contains(sent[len(sent)-1].message.Text, "queue limit") {
			t.Fatalf("queue limit reply = %q", sent[len(sent)-1].message.Text)
		}
	})

	t.Run("resolve timeout", func(t *testing.T) {
		resolver := &gatedTelegramResolver{release: nil}
		bot, client, _ := telegramBotWithLimits(t, resolver, func(options *Options) {
			options.ResolveTimeout = 20 * time.Millisecond
		})
		if err := bot.Handle(t.Context(), telegramUserUpdate("https://example.test/timeout")); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		if !strings.Contains(sent[len(sent)-1].message.Text, "timed out") {
			t.Fatalf("timeout reply = %q", sent[len(sent)-1].message.Text)
		}
	})

	t.Run("resolve concurrency", func(t *testing.T) {
		release := make(chan struct{})
		resolver := &gatedTelegramResolver{
			entered: make(chan struct{}, 3),
			release: release,
		}
		bot, _, _ := telegramBotWithLimits(t, resolver, func(options *Options) {
			options.MaxConcurrentResolves = 2
			options.MaxPendingPreviews = 10
			options.ResolveTimeout = time.Second
		})
		results := make(chan error, 3)
		for i := range 3 {
			go func() {
				results <- bot.Handle(t.Context(), telegramUserUpdate(
					fmt.Sprintf("https://example.test/concurrent-%d", i)))
			}()
		}
		<-resolver.entered
		<-resolver.entered
		select {
		case <-resolver.entered:
			t.Fatal("third resolve entered above concurrency cap")
		case <-time.After(30 * time.Millisecond):
		}
		close(release)
		for range 3 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		if maximum := resolver.maximum.Load(); maximum > 2 {
			t.Fatalf("concurrent resolves = %d, want at most 2", maximum)
		}
	})
}

func TestBotEnforcesURLPolicy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		userID    int64
		chatID    int64
		policyErr error
		want      string
		wantAdmin bool
	}{
		{
			name:   "generic site needs admin",
			userID: 2, chatID: 101, policyErr: domain.ErrLinkNotAllowed,
			want: "administrator",
		},
		{
			name:   "unsafe target",
			userID: 1, chatID: 100, policyErr: domain.ErrUnsafeLink,
			want: "unsafe", wantAdmin: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			policy := &fakeURLPolicy{err: test.policyErr}
			resolver := previewResolver()
			bot, client, _ := telegramBotWithLimits(t, resolver, func(options *Options) {
				options.URLPolicy = policy
				options.Users = []User{
					{ID: 1, Role: RoleAdmin, Language: "en"},
					{ID: 2, Role: RoleUser, Language: "en"},
				}
			})
			if err := bot.Handle(t.Context(), ports.TelegramUpdate{
				UserID: test.userID, ChatID: test.chatID, LanguageCode: "en",
				Text: "https://public.example/video",
			}); err != nil {
				t.Fatal(err)
			}
			if policy.admin != test.wantAdmin {
				t.Fatalf("policy admin = %t, want %t", policy.admin, test.wantAdmin)
			}
			resolver.mu.Lock()
			resolved := len(resolver.probed)
			resolver.mu.Unlock()
			if resolved != 0 {
				t.Fatal("resolver ran before URL policy succeeded")
			}
			sent, _, _ := client.snapshot()
			if len(sent) != 1 || !strings.Contains(sent[0].message.Text, test.want) {
				t.Fatalf("URL policy reply = %+v", sent)
			}
		})
	}
}

func TestBotSanitizesValuesWithoutFlatteningTemplates(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestBot(t)
	bot.check = func(context.Context) (string, error) {
		return "first line\nsecond line", nil
	}
	if err := bot.Handle(t.Context(), telegramUserUpdate("/check")); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	if sent[len(sent)-1].message.Text != "first line\nsecond line" {
		t.Fatalf("check lines were flattened: %q", sent[len(sent)-1].message.Text)
	}
	if err := bot.Handle(t.Context(), telegramUserUpdate("/stats")); err != nil {
		t.Fatal(err)
	}
	sent, _, _ = client.snapshot()
	if !strings.Contains(sent[len(sent)-1].message.Text, "\nQueued:") {
		t.Fatalf("stats lines were flattened: %q", sent[len(sent)-1].message.Text)
	}
	if got := botText("one\nline\twith controls"); got != "one line with controls" {
		t.Fatalf("interpolated value = %q", got)
	}
}

//nolint:gocyclo // The subtests form one authorization and text-hardening matrix.
func TestBotClosesAuthorizationAndTextEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("commands bypass awaiting collection", func(t *testing.T) {
		bot, client, _ := newTestBot(t)
		bot.mu.Lock()
		bot.awaiting["1:100"] = "preview"
		bot.mu.Unlock()
		if err := bot.Handle(t.Context(), telegramUserUpdate("/help")); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		if !strings.Contains(sent[len(sent)-1].message.Text, "/queue") {
			t.Fatalf("command was swallowed while awaiting collection: %q", sent[len(sent)-1].message.Text)
		}
	})

	t.Run("global diagnostics require admin", func(t *testing.T) {
		bot, client, _ := newTestBot(t)
		checks := 0
		bot.check = func(context.Context) (string, error) {
			checks++
			return "secret configuration", nil
		}
		user := ports.TelegramUpdate{UserID: 2, ChatID: 101, LanguageCode: "hu"}
		for _, command := range []string{"/stats", "/check"} {
			user.Text = command
			if err := bot.Handle(t.Context(), user); err != nil {
				t.Fatal(err)
			}
		}
		if checks != 0 {
			t.Fatal("normal user ran readiness check")
		}
		sent, _, _ := client.snapshot()
		for _, outgoing := range sent {
			if strings.Contains(outgoing.message.Text, "Total") ||
				strings.Contains(outgoing.message.Text, "secret configuration") {
				t.Fatalf("global diagnostics leaked: %+v", outgoing)
			}
		}
	})

	t.Run("external titles cannot spoof text or links", func(t *testing.T) {
		text := botText("\u202e@example https://evil.test /help \u200b")
		for _, forbidden := range []string{"\u202e", "\u200b", "@example", "https://", "/help"} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("unsafe external text kept %q: %q", forbidden, text)
			}
		}
		if got := botURL("https://archive.org/details/item\u200b"); got !=
			"https://archive.org/details/item" {
			t.Fatalf("safe URL = %q", got)
		}
	})

	t.Run("done jobs cannot be retried", func(t *testing.T) {
		bot, client, store := newTestBot(t)
		job := mustDispatchEnqueue(t, store, domain.Job{
			ID: "done-job", URL: "https://example.test/done", UserID: 1, ChatID: 100,
		})
		leased, ok, err := store.Lease(t.Context(), "worker", time.Minute)
		if err != nil || !ok || leased.ID != job.ID {
			t.Fatalf("lease: ok=%t err=%v job=%+v", ok, err, leased)
		}
		leased.State = domain.JobDone
		if err := store.Complete(t.Context(), leased); err != nil {
			t.Fatal(err)
		}
		if err := bot.Handle(t.Context(), telegramUserUpdate("/retry "+job.ID)); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		if !strings.Contains(sent[len(sent)-1].message.Text, "cannot be retried") {
			t.Fatalf("retry reply = %q", sent[len(sent)-1].message.Text)
		}
	})

	t.Run("roles are localized", func(t *testing.T) {
		bot, client, _ := newTestBot(t)
		if err := bot.Handle(t.Context(), telegramUserUpdate("/lang hu")); err != nil {
			t.Fatal(err)
		}
		if err := bot.Handle(t.Context(), telegramUserUpdate("/users")); err != nil {
			t.Fatal(err)
		}
		sent, _, _ := client.snapshot()
		if !strings.Contains(sent[len(sent)-1].message.Text, "rendszergazda") {
			t.Fatalf("localized roles = %q", sent[len(sent)-1].message.Text)
		}
	})
}

func testTelegramUTF16Units(value string) int {
	units := 0
	for _, r := range value {
		units += utf16.RuneLen(r)
	}
	return units
}

type fakeURLPolicy struct {
	err   error
	admin bool
}

func (p *fakeURLPolicy) Validate(_ context.Context, _ string, admin bool) error {
	p.admin = admin
	return p.err
}

type gatedTelegramResolver struct {
	entered chan struct{}
	release <-chan struct{}
	current atomic.Int32
	maximum atomic.Int32
}

func (r *gatedTelegramResolver) Entries(ctx context.Context, raw string, _ domain.FetchOptions) ([]ports.Entry, error) {
	current := r.current.Add(1)
	defer r.current.Add(-1)
	for {
		maximum := r.maximum.Load()
		if current <= maximum || r.maximum.CompareAndSwap(maximum, current) {
			break
		}
	}
	if r.entered != nil {
		r.entered <- struct{}{}
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.release:
		return []ports.Entry{{ID: "gated", URL: raw, Extractor: "generic"}}, nil
	}
}

func (r *gatedTelegramResolver) Probe(_ context.Context, raw string, _ domain.FetchOptions) (domain.Info, error) {
	return domain.Info{
		ID: "gated", Extractor: "generic", WebpageURL: raw, Title: "Gated",
	}, nil
}

func telegramBotWithLimits(
	t *testing.T,
	resolver ports.Resolver,
	change func(*Options),
) (*Bot, *fakeTelegramClient, interface {
	ports.JobStore
}) {
	t.Helper()
	store := openDispatchStore(t, time.Now)
	client := &fakeTelegramClient{}
	return mustBot(t, store, resolver, client, change), client, store
}

func TestBotCallbackEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("collection validation and answer error", func(t *testing.T) {
		bot, client, _ := newTestBot(t)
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
		bot := mustBot(t, store, resolver, client, func(options *Options) {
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
		bot, _, _ := newTestBot(t)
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

	bot, client, _ := newTestBot(t)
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
		{State: domain.JobNeedsSession, ErrorKind: "age_restricted"},
	}
	for _, job := range cases {
		if text := bot.completionText("en", job); text == "" {
			t.Fatalf("empty completion for %+v", job)
		}
	}
	bot.lastEdit["terminal"] = time.Now()
	if err := bot.Complete(t.Context(), &domain.Job{ID: "terminal"}); err != nil {
		t.Fatal(err)
	}
	if _, exists := bot.lastEdit["terminal"]; exists {
		t.Fatal("terminal job progress state was retained")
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

func TestRestrictedContentSkipNotification(t *testing.T) {
	bot, _, _ := newTestBot(t)
	for _, tt := range []struct{ kind, want string }{
		{kind: "members_only", want: "members-only"},
		{kind: "not_public", want: "private or unavailable"},
	} {
		text := bot.completionText("en", domain.Job{State: domain.JobSkipped, ErrorKind: tt.kind})
		if !strings.Contains(text, tt.want) {
			t.Errorf("%s skip notification = %q", tt.kind, text)
		}
	}
}

func TestNeedsSessionNotificationRequestsVerifiedCookies(t *testing.T) {
	bot, _, _ := newTestBot(t)
	text := bot.completionText("en", domain.Job{State: domain.JobNeedsSession})
	if !strings.Contains(text, "age-verified") || !strings.Contains(text, "retry") {
		t.Fatalf("needs-session notification = %q", text)
	}
}

func TestBotHelpers(t *testing.T) {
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

func TestBotCoversStoreAndMissingPreviewBranches(t *testing.T) {
	t.Parallel()

	bot, _, base := newTestBot(t)
	store := &failingBotStore{JobStore: base}
	bot.store = store
	update := telegramUserUpdate("x")
	user := bot.users[1]

	store.listErr = errors.New("list failed")
	if err := bot.commandQueue(t.Context(), user, update, "en", false); !errors.Is(err, store.listErr) {
		t.Fatalf("queue list error = %v", err)
	}
	store.listErr = nil
	store.getErr = errors.New("get failed")
	if err := bot.commandJob(t.Context(), user, update, "en", []string{"/job", "missing"}); !errors.Is(err, store.getErr) {
		t.Fatalf("job get error = %v", err)
	}
	store.getErr = nil
	store.statsErr = errors.New("stats failed")
	if err := bot.commandStats(t.Context(), 100, "en"); !errors.Is(err, store.statsErr) {
		t.Fatalf("stats error = %v", err)
	}
	store.statsErr = nil

	job := mustDispatchEnqueue(t, base, domain.Job{
		ID: "terminal", URL: "https://example.test/terminal", UserID: 1, ChatID: 100,
	})
	leased, ok, err := base.Lease(t.Context(), "worker", time.Minute)
	if err != nil || !ok || leased.ID != job.ID {
		t.Fatalf("lease: ok=%t err=%v job=%+v", ok, err, leased)
	}
	leased.State = domain.JobFailed
	if err := base.Complete(t.Context(), leased); err != nil {
		t.Fatal(err)
	}
	store.retryErr = errors.New("retry failed")
	if err := bot.commandRetry(t.Context(), user, update, "en",
		[]string{"/retry", job.ID}); !errors.Is(err, store.retryErr) {
		t.Fatalf("retry error = %v", err)
	}

	queued := mustDispatchEnqueue(t, base, domain.Job{
		ID: "cancel", URL: "https://example.test/cancel", UserID: 1, ChatID: 100,
	})
	store.cancelErr = errors.New("cancel failed")
	if err := bot.commandCancel(t.Context(), user, update, "en",
		[]string{"/cancel", queued.ID}); !errors.Is(err, store.cancelErr) {
		t.Fatalf("cancel error = %v", err)
	}

	for _, call := range []func() error{
		func() error { return bot.callbackArchive(t.Context(), user, update, "missing", "en") },
		func() error { return bot.callbackQuality(t.Context(), user, update, "missing", "en") },
		func() error {
			return bot.callbackStreams(t.Context(), user, update, "missing", domain.StreamsMux, "en")
		},
		func() error { return bot.callbackCollection(t.Context(), user, update, "missing", "en") },
		func() error { return bot.callbackCancel(t.Context(), user, update, "missing", "en") },
		func() error { return bot.handleCollectionReply(t.Context(), user, update, "missing", "en") },
	} {
		if err := call(); err != nil {
			t.Fatalf("missing preview callback: %v", err)
		}
	}

	preview := &telegramPreview{Entries: []ports.Entry{{URL: "https://example.test/new"}}}
	store.listErr = errors.New("preview list failed")
	if _, err := bot.enqueuePreview(t.Context(), 1, 100, preview); !errors.Is(err, store.listErr) {
		t.Fatalf("enqueue list error = %v", err)
	}
	store.listErr = nil
	store.enqueueErr = errors.New("enqueue failed")
	if _, err := bot.enqueuePreview(t.Context(), 1, 100, preview); !errors.Is(err, store.enqueueErr) {
		t.Fatalf("enqueue error = %v", err)
	}
}

func TestBotTextAndStateHelperBranches(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	for _, r := range []rune{0x061c, 0x200b, 0x202e, 0x206f, 0xfeff} {
		if isBidiOrZeroWidth(r) == false {
			t.Fatalf("spoof rune %U not detected", r)
		}
	}
	if got := firstURL([]ports.Entry{{ID: "one"}}, "fallback"); got != "fallback" {
		t.Fatalf("firstURL fallback = %q", got)
	}
	if err := bot.jobAccessError(t.Context(), 100, "en", errors.New("unexpected")); err == nil {
		t.Fatal("unexpected store error was swallowed")
	}

	bot.mu.Lock()
	bot.awaiting["1:100"] = "expired"
	bot.previews["expired"] = &telegramPreview{
		UserID: 1, CreatedAt: bot.now().Add(-2 * bot.previewTTL),
	}
	bot.mu.Unlock()
	bot.prunePreviews()
	bot.mu.Lock()
	_, hasPreview := bot.previews["expired"]
	_, hasAwaiting := bot.awaiting["1:100"]
	bot.mu.Unlock()
	if hasPreview || hasAwaiting {
		t.Fatal("expired preview or awaiting state retained")
	}

	user := User{ID: 999, Language: "zz"}
	if got := bot.language(user, "zz"); got != i18n.Fallback {
		t.Fatalf("language fallback = %q", got)
	}
	if got := bot.language(user, "en"); got != i18n.Fallback {
		t.Fatalf("saved language fallback = %q", got)
	}
}

func newTestBot(t *testing.T) (*Bot, *fakeTelegramClient, interface {
	ports.JobStore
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
	bot, err := New(Options{
		Store:    store,
		Resolver: resolver,
		Client:   client,
		Users: []User{
			{ID: 1, Role: RoleAdmin, Language: "en"},
			{ID: 2, Role: RoleUser, Language: "hu"},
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

type failingBotStore struct {
	ports.JobStore
	listErr    error
	getErr     error
	retryErr   error
	cancelErr  error
	statsErr   error
	enqueueErr error
}

func (s *failingBotStore) List(
	ctx context.Context,
	filter domain.JobFilter,
	page domain.JobPage,
) ([]domain.Job, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.JobStore.List(ctx, filter, page)
}

func (s *failingBotStore) Get(ctx context.Context, id string) (domain.Job, error) {
	if s.getErr != nil {
		return domain.Job{}, s.getErr
	}
	return s.JobStore.Get(ctx, id)
}

func (s *failingBotStore) Retry(ctx context.Context, id string, at time.Time) error {
	if s.retryErr != nil {
		return s.retryErr
	}
	return s.JobStore.Retry(ctx, id, at)
}

func (s *failingBotStore) Cancel(ctx context.Context, id string) error {
	if s.cancelErr != nil {
		return s.cancelErr
	}
	return s.JobStore.Cancel(ctx, id)
}

func (s *failingBotStore) Stats(ctx context.Context) (domain.JobStats, error) {
	if s.statsErr != nil {
		return domain.JobStats{}, s.statsErr
	}
	return s.JobStore.Stats(ctx)
}

func (s *failingBotStore) Enqueue(ctx context.Context, job domain.Job) (domain.Job, error) {
	if s.enqueueErr != nil {
		return domain.Job{}, s.enqueueErr
	}
	return s.JobStore.Enqueue(ctx, job)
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

func mustBot(
	t *testing.T,
	store ports.JobStore,
	resolver ports.Resolver,
	client ports.TelegramClient,
	change func(*Options),
) *Bot {
	t.Helper()
	options := Options{
		Store: store, Resolver: resolver, Client: client,
		Users: []User{{ID: 1, Role: RoleAdmin, Language: "en"}},
		DefaultOptions: domain.JobOptions{
			Collection: "preservation",
		},
	}
	if change != nil {
		change(&options)
	}
	bot, err := New(options)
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
