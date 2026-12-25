package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	telegramadapter "github.com/4r04x4t/YT2Aorg/internal/adapters/telegram"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	corebot "github.com/4r04x4t/YT2Aorg/internal/core/bot"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// rejectingArchive has no items and does not accept the keys. It returns the
// client options and a function that lists the uploads it was asked for.
func rejectingArchive(t *testing.T) (options []iarchive.Option, uploads func() []string) {
	t.Helper()
	var mu sync.Mutex
	var puts []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method != http.MethodGet:
			mu.Lock()
			puts = append(puts, r.Method+" "+r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusForbidden)
		case r.URL.Query().Has("check_auth"):
			_, _ = io.WriteString(w, `{"authorized":false}`)
		case strings.HasPrefix(r.URL.Path, "/advancedsearch.php"):
			_, _ = io.WriteString(w, `{"response":{"numFound":0,"start":0,"docs":[]}}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(server.Close)
	return []iarchive.Option{iarchive.WithArchiveURL(server.URL), iarchive.WithS3URL(server.URL),
		iarchive.WithHTTPClient(server.Client())}, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(puts)
	}
}

// chatLog is a Bot API that keeps the current text of every message.
type chatLog struct {
	mu    sync.Mutex
	sent  int
	texts map[int]string
}

func (c *chatLog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = r.ParseMultipartForm(1 << 20) // #nosec G120 -- the only client is this test
	text := r.FormValue("text")
	c.mu.Lock()
	defer c.mu.Unlock()
	switch path.Base(r.URL.Path) {
	case "getMe":
		_, _ = io.WriteString(w, `{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"T","username":"test_bot"}}`)
	case "sendMessage":
		c.sent++
		c.texts[c.sent] = text
		_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"date":1,"chat":{"id":10,"type":"private"}}}`, c.sent)
	case "editMessageText":
		id, _ := json.Number(r.FormValue("message_id")).Int64()
		c.texts[int(id)] = text
		_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"date":1,"chat":{"id":10,"type":"private"}}}`, id) // #nosec G705 -- the only client is this test
	case "getUpdates":
		_, _ = io.WriteString(w, `{"ok":true,"result":[]}`)
	default:
		_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
	}
}

func (c *chatLog) snapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var texts []string
	for id := 1; id <= c.sent; id++ {
		texts = append(texts, c.texts[id])
	}
	return texts
}

// startRejectedServer builds the whole server with keys that archive.org does
// not accept and queues four videos of different sites. The fake yt-dlp writes
// the links it is called for to the returned file.
func startRejectedServer(t *testing.T, chat http.Handler, archive []iarchive.Option, logs io.Writer) (
	worker ServerComponent, store *sqlstore.Store, calls string,
) {
	t.Helper()
	sys, _ := testSystem(t)
	getenv := sys.Getenv
	sys.Getenv = func(key string) string {
		if key == "YT2AORG_TELEGRAM_TOKEN" {
			return "123456789:test-token"
		}
		return getenv(key)
	}
	api := httptest.NewServer(chat)
	t.Cleanup(api.Close)
	sys.TelegramOptions = []telegramadapter.Option{telegramadapter.WithServerURL(api.URL)}
	sys.ArchiveOptions = archive
	sys.Now = time.Now
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	calls = filepath.Join(t.TempDir(), "calls")
	// Every link is a video of its own; the last argument is the link.
	script := "#!/bin/sh\nfor url; do :; done\necho \"$url\" >> '" + calls + "'\n" +
		`echo '{"_type":"video","id":"'"${url##*/}"'","extractor":"site","webpage_url":"'"$url"'","title":"T"}'` + "\n"
	if err := os.WriteFile(filepath.Join(w.tools(paths).BinDir(), "yt-dlp"), []byte(script), 0o700); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	if _, err := w.SaveCredentials(t.Context(), "ACCESSKEY1", "SECRETKEY1"); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Telegram.Users = []config.TelegramUser{{ID: 10, Role: corebot.RoleAdmin, Language: "en"}}
	cfg.Server.Poll = config.Duration(5 * time.Millisecond)
	cfg.RateLimit.SleepMin, cfg.RateLimit.SleepMax = 0, 0
	components, closer, err := w.buildDefaultServer(t.Context(), cfg, paths, slog.New(slog.NewTextHandler(logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closer.Close() })
	store, ok := closer.(*sqlstore.Store)
	if !ok {
		t.Fatalf("closer = %T, want the job store", closer)
	}
	for i := range 4 {
		job := domain.Job{URL: fmt.Sprintf("https://site%d.example/v%d", i, i), UserID: 10, ChatID: 10}
		if _, err := store.Enqueue(t.Context(), job); err != nil {
			t.Fatal(err)
		}
	}
	return components[0], store, calls
}

// TestRejectedKeysHoldTheServersQueue: one job finds out that the keys do not
// work, its user is told what has to be done, and the rest of the queue is left
// alone.
func TestRejectedKeysHoldTheServersQueue(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	chat := &chatLog{texts: map[int]string{}}
	archive, uploads := rejectingArchive(t)
	var logs bytes.Buffer
	worker, store, calls := startRejectedServer(t, chat, archive, &logs)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- worker(ctx) }()
	waitUntil(ctx, t, done, func() bool { return strings.Contains(strings.Join(chat.snapshot(), "\n"), "On hold") })
	time.Sleep(200 * time.Millisecond) // forty polls in which nothing may happen
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	texts := chat.snapshot()
	if len(texts) != 1 || !strings.Contains(texts[0], "yt2aorg setup") || !strings.Contains(texts[0], "continues by itself") {
		t.Errorf("the chat shows %q, want one message that names the repair", texts)
	}
	if n := strings.Count(logs.String(), "queue is on hold"); n != 1 || strings.Contains(logs.String(), "KEY1") {
		t.Errorf("log mentions the hold %d times:\n%s", n, logs.String())
	}
	if text, err := os.ReadFile(calls); err != nil || strings.Contains(string(text), "site1") { //nolint:gosec // test file
		t.Errorf("yt-dlp was called for %q, %v; want only the first link", text, err)
	}
	if met := requireAllQueued(t, store); met != 1 || len(uploads()) != 0 {
		t.Errorf("%d jobs met the problem and the archive got %q; want one job and no upload", met, uploads())
	}
}

// An administrator who asks the bot must read what is wrong and how to repair it,
// in the language of the chat.
func TestTelegramCheckNamesTheRepair(t *testing.T) {
	sys, _ := testSystem(t)
	sys.ArchiveOptions, _ = rejectingArchive(t)
	w := &wiring{sys: sys}
	if _, err := w.SaveCredentials(t.Context(), "ACCESSKEY1", "SECRETKEY1"); err != nil {
		t.Fatal(err)
	}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	for lang, words := range map[string][]string{
		"en": {"archive.org rejected the keys", "ia.ini", "fix: create new keys at https://archive.org/account/s3.php"},
		"hu": {"az archive.org elutasította a kulcsokat", "ia.ini", "javítás: hozzon létre új kulcsokat", "az ffmpeg illeszti össze"},
	} {
		text, err := w.telegramCheck(t.Context(), lang, paths)
		if err != nil {
			t.Fatal(err)
		}
		for _, word := range words {
			if !strings.Contains(text, word) {
				t.Errorf("%s: the answer lacks %q:\n%s", lang, word, text)
			}
		}
		if strings.Contains(text, "KEY1") || strings.ContainsAny(text, "{}") {
			t.Errorf("%s: the answer shows a key or an unfinished text:\n%s", lang, text)
		}
	}
}

// requireAllQueued checks that all four jobs still have all their attempts, and
// returns how many of them met a problem.
func requireAllQueued(t *testing.T, store *sqlstore.Store) (met int) {
	t.Helper()
	jobs, err := store.List(t.Context(), domain.JobFilter{States: []domain.JobState{domain.JobQueued}}, domain.JobPage{Limit: 10})
	if err != nil || len(jobs) != 4 {
		t.Fatalf("queued jobs = %+v, %v; want all four", jobs, err)
	}
	for _, job := range jobs {
		if job.Attempts != 0 {
			t.Errorf("%s used up %d attempts", job.URL, job.Attempts)
		}
		if job.ErrorKind != "" {
			met++
		}
	}
	return met
}
