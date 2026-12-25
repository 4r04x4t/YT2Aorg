package wire

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// fakeProxy records the hosts it is asked for and refuses all of them, so that
// no request leaves the machine.
func fakeProxy(t *testing.T) (address string, asked func() []string) {
	t.Helper()
	var mu sync.Mutex
	var hosts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hosts = append(hosts, r.Method+" "+r.Host)
		mu.Unlock()
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(server.Close)
	return server.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(hosts)
	}
}

// A user who needs a proxy to reach YouTube needs it for the channel feeds and
// the chat pictures too, and does not expect any request beside it.
func TestRequestsBesideYtDlpUseTheProxy(t *testing.T) {
	address, asked := fakeProxy(t)
	cfg := config.Default()
	cfg.Proxy = strings.Replace(address, "http://", "http://user:s3cret@", 1)
	feed, err := (&wiring{}).channelFeed(cfg, config.Paths{})
	if err != nil {
		t.Fatal(err)
	}
	channel := domain.Channel{ID: "UC1234567890123456789012", URL: "https://www.youtube.com/channel/UC1234567890123456789012"}
	if _, err := feed.Fetch(t.Context(), channel, "", ""); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("feed: err = %v, want a refusal without the password", err)
	}
	sys, _ := testSystem(t)
	extras, err := (&wiring{sys: sys}).extras(cfg, config.Paths{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := extras.Chat.AvatarFetcher.Fetch(t.Context(), "https://yt3.ggpht.com/a.jpg"); err == nil ||
		strings.Contains(err.Error(), "s3cret") {
		t.Errorf("avatar: err = %v, want a refusal without the password", err)
	}
	if got, want := asked(), []string{"CONNECT www.youtube.com:443", "CONNECT yt3.ggpht.com:443"}; !slices.Equal(got, want) {
		t.Errorf("the proxy was asked for %q, want %q", got, want)
	}
}

// lockedLog is a log that can be read while the server writes to it.
type lockedLog struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *lockedLog) Write(line []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(line)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// The test above proves what channelFeed does; this one that the server uses it,
// and names the channel whose feed it cannot read.
func TestServerReadsChannelFeedsThroughTheProxy(t *testing.T) {
	address, asked := fakeProxy(t)
	cfg := config.Default()
	cfg.Proxy = address
	id := "UC1234567890123456789012"
	text := observeOnce(t, cfg, domain.Channel{ID: id, URL: "https://www.youtube.com/channel/" + id, Collection: "c", Auto: true})
	if got := asked(); !slices.Contains(got, "CONNECT www.youtube.com:443") {
		t.Errorf("the proxy was asked for %q, want the feed", got)
	}
	if !strings.Contains(text, id) {
		t.Errorf("the log does not name the channel:\n%s", text)
	}
}

// A source that a bot user added is checked again before each request: its row
// may be older than the check, and its name may lead to another address by now.
func TestServerChecksSourcesOfUsersBeforeEachRequest(t *testing.T) {
	text := observeOnce(t, config.Default(), domain.Channel{ID: "generic:list", URL: "http://127.0.0.1:9/list", Collection: "c", UserID: 7, Auto: true})
	if !strings.Contains(text, domain.ErrUnsafeLink.Error()) {
		t.Errorf("the log lacks the refusal:\n%s", text)
	}
}

// observeOnce runs the real server with one watched channel until its check has
// failed, and returns the log.
func observeOnce(t *testing.T, cfg config.Config, channel domain.Channel) string {
	t.Helper()
	sys, _ := testSystem(t)
	sys.Now = time.Now
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	logs := &lockedLog{}
	components, closer, err := w.buildDefaultServer(t.Context(), cfg, paths, slog.New(slog.NewTextHandler(logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closer.Close() }()
	store, ok := closer.(*sqlstore.Store)
	if !ok {
		t.Fatalf("closer = %T, want the job store", closer)
	}
	if err := store.UpsertChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runServerComponents(ctx, components) }()
	waitUntil(ctx, t, done, func() bool { return strings.Contains(logs.String(), "observer check failed") })
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return logs.String()
}

func TestProxyTransportHidesABrokenAddress(t *testing.T) {
	if _, err := proxyTransport("http://user:s3cret@bad host\x7f"); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("err = %v, want an error without the password", err)
	}
	if transport, err := proxyTransport(""); err != nil || transport == nil {
		t.Errorf("no proxy: %v, %v", transport, err)
	}
}

// warningYtDlp installs a yt-dlp that finds one good and one useless entry.
func warningYtDlp(t *testing.T, w *wiring, paths config.Paths) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake yt-dlp")
	}
	fakeYtDlp(t, w, paths)
	script := "#!/bin/sh\n" +
		`echo '{"_type":"playlist","entries":[{"_type":"url","id":"a","url":"https://a.example/1"},{"_type":"url","id":"b"}]}'` + "\n"
	if err := os.WriteFile(filepath.Join(w.tools(paths).BinDir(), "yt-dlp"), []byte(script), 0o700); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	t.Setenv("PATH", "/usr/bin:/bin")
}

const (
	listLink = "https://a.example/list"
	leftOut  = "listed videos without a link"
)

// warningSystem returns a wiring whose yt-dlp leaves out one entry of listLink,
// and what it writes to the log.
func warningSystem(t *testing.T) (*wiring, config.Paths, *bytes.Buffer) {
	t.Helper()
	sys, _ := testSystem(t)
	logs := &bytes.Buffer{}
	sys.LogOutput = logs
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	warningYtDlp(t, w, paths)
	return w, paths, logs
}

// What yt-dlp leaves out must not vanish without a word: `archive` reports it
// like its other events, the server and the short commands write it to the log.
func TestArchiveReportsLeftOutParts(t *testing.T) {
	w, paths, logs := warningSystem(t)
	var events []app.Event
	runner, err := w.newRunner(t.Context(), config.Default(), paths, false, func(ev app.Event) { events = append(events, ev) })
	if err != nil {
		t.Fatal(err)
	}
	archiver, ok := runner.(*app.Archiver)
	if !ok {
		t.Fatalf("runner = %T", runner)
	}
	if _, err := archiver.Resolver.Entries(t.Context(), listLink, domain.FetchOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Kind != app.EventWarning || !strings.Contains(events[0].Detail, leftOut) {
		t.Errorf("events = %+v, want one warning", events)
	}
	if logs.Len() != 0 {
		t.Errorf("archive also wrote to the log: %s", logs.String())
	}
	archiver.OnEvent = nil
	archiver.Warn("nobody listens")
}

func TestServerLogsLeftOutParts(t *testing.T) {
	w, paths, logs := warningSystem(t)
	if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
		t.Fatal(err)
	}
	shared := &sharedArchiver{w: w, cfg: config.Default(), paths: paths, logger: slog.New(slog.NewTextHandler(logs, nil))}
	archiver, err := shared.get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := archiver.Resolver.Entries(t.Context(), listLink, domain.FetchOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(logs.String(), leftOut); n != 1 || !strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("log = %s", logs.String())
	}
}

func TestJobsAddLogsLeftOutParts(t *testing.T) {
	w, paths, logs := warningSystem(t)
	service, err := w.newJobService(t.Context(), config.Default(), paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = service.Close() }()
	if _, err := service.Add(t.Context(), []string{listLink}, app.Options{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), leftOut) {
		t.Errorf("log = %q", logs.String())
	}
}

// Warnings of a live recording go to the server's log with the job they
// concern, not to stderr.
func TestLiveWarningsNameTheJob(t *testing.T) {
	sys, _ := testSystem(t)
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	shared := &sharedArchiver{w: w, cfg: config.Default(), paths: paths, logger: slog.New(slog.NewTextHandler(&logs, nil))}
	runner, err := shared.runner(t.Context(), domain.Job{ID: "job-7", Kind: domain.JobLive}, nil)
	if err != nil {
		t.Fatal(err)
	}
	live, ok := runner.(*app.LiveArchiver)
	if !ok {
		t.Fatalf("runner = %T", runner)
	}
	if live.Disk == nil {
		t.Error("a recording may fill the disk and use more than max_work")
	}
	live.OnWarning(fmt.Errorf("fetch avatar: %w", &url.Error{
		Op: "Get", URL: "https://yt3.ggpht.com/ytc/USER-PHOTO-ID=s64", Err: errors.New("connection refused")}))
	for _, part := range []string{"level=WARN", "live recording", "job_id=job-7", "fetch avatar", "https://yt3.ggpht.com/", "connection refused"} {
		if !strings.Contains(logs.String(), part) {
			t.Errorf("log lacks %q: %s", part, logs.String())
		}
	}
	if strings.Contains(logs.String(), "USER-PHOTO-ID") {
		t.Errorf("the log names the photo of a viewer: %s", logs.String())
	}
}

// An address in the log can name a person or open a private file (ADR-0012).
func TestLogTextShortensAddresses(t *testing.T) {
	for text, want := range map[string]string{ // #nosec G101 -- invented links
		"subtitle left out: 404 Not Found":                           "subtitle left out: 404 Not Found",
		`Get "https://a.example/x?sig=1": refused`:                   `Get "https://a.example/…": refused`,
		"HTTP://user:pw@a.example:8443/x,y http://[::1]:80/y?z (hu)": "HTTP://a.example:8443/… http://[::1]:80/… (hu)",
		"see https://a.example and rtmps://b.example?key=1#f <end>":  "see https://a.example and rtmps://b.example/… <end>",
	} {
		if got := withoutAddresses(text); got != want {
			t.Errorf("withoutAddresses(%q) = %q, want %q", text, got, want)
		}
	}
	var logs bytes.Buffer
	logYtDlpWarning(slog.New(slog.NewTextHandler(&logs, nil)))("no subtitle at https://a.example/s?sig=SECRET")
	if strings.Contains(logs.String(), "SECRET") || !strings.Contains(logs.String(), "a.example") {
		t.Errorf("log = %s", logs.String())
	}
}

// The other parts of the server, such as the live recorder, use the default
// logger. It must have the configured format.
func TestServeSetsTheDefaultLogger(t *testing.T) {
	before := slog.Default()
	t.Cleanup(func() { slog.SetDefault(before) })
	sys, _ := testSystem(t)
	var logs bytes.Buffer
	sys.LogOutput = &logs
	sys.BuildServer = func(context.Context, config.Config, config.Paths, *slog.Logger) ([]ServerComponent, io.Closer, error) {
		slog.Default().Info("from another part")
		return nil, nil, nil
	}
	w := &wiring{sys: sys}
	paths, err := w.paths()
	if err != nil {
		t.Fatal(err)
	}
	fakeYtDlp(t, w, paths)
	if _, err := w.SaveCredentials(t.Context(), "ACCESS", "SECRET"); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Log.Format = "json"
	if err := w.serve(t.Context(), cfg, paths); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), `"msg":"from another part"`) {
		t.Errorf("log = %s", logs.String())
	}
}
