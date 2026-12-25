package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/webstate"
	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	markerAccess = "MARKERaccess0001"
	markerSecret = "MARKERsecret0001"
)

// syncBuffer collects logs of several goroutines.
type syncBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (b *syncBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Write(data)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

// webServer is a complete server with a web interface.
type webServer struct {
	t       *testing.T
	w       *wiring
	cfg     config.Config
	paths   config.Paths
	logs    *syncBuffer
	address chan string
	done    chan error
	stop    context.CancelFunc

	base, cookie, csrf string
}

func newWebServer(t *testing.T) *webServer {
	t.Helper()
	sys, _ := testSystem(t)
	s := &webServer{t: t, logs: &syncBuffer{}, address: make(chan string, 10), done: make(chan error, 1)}
	sys.LogOutput, sys.Now = s.logs, time.Now
	sys.Host.Listen = func(network, _ string) (net.Listener, error) {
		listener, err := net.Listen(network, "127.0.0.1:0")
		if err == nil {
			s.address <- listener.Addr().String()
		}
		return listener, err
	}
	s.w = &wiring{sys: sys, info: buildinfo.Info{Version: "test"}}
	var err error
	if s.paths, err = s.w.paths(); err != nil {
		t.Fatal(err)
	}
	s.cfg = config.Default()
	s.cfg.Log.Level = "debug"
	s.cfg.Server.Poll = config.Duration(5 * time.Millisecond)
	s.cfg.Server.MaxAttempts = 1
	return s
}

// start runs `serve` and waits for its web interface.
func (s *webServer) start() {
	s.t.Helper()
	var ctx context.Context
	ctx, s.stop = context.WithCancel(s.t.Context())
	s.t.Cleanup(s.stop)
	ready := func() int { return strings.Count(s.logs.String(), "web interface ready") }
	before := ready()
	go func() { s.done <- s.w.serve(ctx, s.cfg, s.paths) }()
	for ready() == before {
		select {
		case err := <-s.done:
			s.t.Fatalf("the server ended: %v\n%s", err, s.logs)
		case <-time.After(5 * time.Millisecond):
		}
	}
	for len(s.address) > 0 { // the first one only tested the address
		s.base = "http://" + <-s.address
	}
}

func (s *webServer) end() {
	s.t.Helper()
	s.stop()
	if err := <-s.done; err != nil {
		s.t.Errorf("serve: %v", err)
	}
}

func (s *webServer) call(method, path string, body, into any) int {
	s.t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		s.t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(s.t.Context(), method, s.base+path, bytes.NewReader(data))
	if err != nil {
		s.t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Cookie", s.cookie)
	request.Header.Set("X-CSRF-Token", s.csrf)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	if strings.Contains(string(answer), "MARKER") {
		s.t.Errorf("%s %s answers with a secret: %s", method, path, answer)
	}
	if set := response.Header.Get("Set-Cookie"); set != "" {
		s.cookie, _, _ = strings.Cut(set, ";")
	}
	if into != nil {
		if err := json.Unmarshal(answer, into); err != nil {
			s.t.Fatalf("%s %s: %v: %s", method, path, err, answer)
		}
	}
	return response.StatusCode
}

// login goes the way of the user: the command prints a link, the page sends it.
func (s *webServer) login() cli.WebLink {
	s.t.Helper()
	link, err := s.w.webLogin(s.t.Context(), s.cfg, s.paths)
	if err != nil {
		s.t.Fatal(err)
	}
	_, token, ok := strings.Cut(link.URL, "/login#t=")
	if !ok || len(token) != 43 {
		s.t.Fatalf("link = %q", link.URL)
	}
	if status := s.call("POST", "/api/v1/login", map[string]string{"token": token}, nil); status != http.StatusNoContent {
		s.t.Fatalf("login = %d", status)
	}
	if strings.Contains(s.logs.String(), token) {
		s.t.Error("the token is in the log")
	}
	var session struct{ CSRF string }
	s.call("GET", "/api/v1/session", nil, &session)
	s.csrf = session.CSRF
	return link
}

type setupAnswer struct {
	Ready bool
	Items []struct {
		ID, State string
		Commands  []string
	}
}

func (a setupAnswer) missing() (ids []string) {
	for _, item := range a.Items {
		if item.State != "ready" {
			ids = append(ids, item.ID)
		}
	}
	return ids
}

// installTools puts programs into the tool directory that only tell a version.
func (s *webServer) installTools() {
	s.t.Helper()
	if err := ensureDirs(s.paths.Bin); err != nil {
		s.t.Fatal(err)
	}
	for name, version := range map[string]string{
		"yt-dlp": "2026.12.08", "deno": "deno 2.9.1", "ffmpeg": "ffmpeg version 8.1 Copyright",
	} {
		script := "#!/bin/sh\necho '" + version + "'\n"
		if err := os.WriteFile(filepath.Join(s.paths.Bin, name), []byte(script), 0o700); err != nil { // #nosec G306 -- a program
			s.t.Fatal(err)
		}
	}
}

// archiveOrg is archive.org as far as the check of the keys goes. It accepts
// one access key and remembers the last one that it was asked about.
type archiveOrg struct{ accepted, asked atomic.Value }

func (s *webServer) archiveOrg() *archiveOrg {
	s.t.Helper()
	archive := &archiveOrg{}
	archive.accepted.Store("")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		access, _, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("Authorization"), "LOW "), ":")
		archive.asked.Store(access)
		answer := `{"authorized": false}`
		if access == archive.accepted.Load() {
			answer = `{"authorized": true}`
		}
		_, _ = io.WriteString(w, answer)
	}))
	s.t.Cleanup(server.Close)
	s.w.sys.ArchiveOptions = []iarchive.Option{
		iarchive.WithHTTPClient(server.Client()), iarchive.WithS3URL(server.URL), iarchive.WithArchiveURL(server.URL),
	}
	return archive
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: err = %v, want %v", what, err, want)
	}
}

func wantEqual[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func (s *webServer) openStore() *sqlstore.Store {
	s.t.Helper()
	store, err := sqlstore.Open(s.t.Context(), filepath.Join(s.paths.Data, "jobs.sqlite"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = store.Close() })
	return store
}

// setup returns the parts that are missing, after another look or not.
func (s *webServer) setup(method, path string) string {
	s.t.Helper()
	var setup setupAnswer
	wantEqual(s.t, "status of the setup page", s.call(method, path, nil, &setup), http.StatusOK)
	for _, item := range setup.Items {
		if item.State != "ready" && item.ID != "archive_keys" && len(item.Commands) == 0 {
			s.t.Errorf("%s: no command", item.ID)
		}
	}
	wantEqual(s.t, "ready", setup.Ready, len(setup.missing()) == 0)
	return strings.Join(setup.missing(), " ")
}

// noKeyOutside looks for a key in the log and in every file but the one that is
// made for it.
func (s *webServer) noKeyOutside(keyFile string) {
	s.t.Helper()
	wantEqual(s.t, "keys in the log", strings.Contains(s.logs.String(), "MARKER"), false)
	files := os.DirFS(s.paths.Data)
	if err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Join(s.paths.Data, name) == keyFile {
			return err
		}
		data, err := fs.ReadFile(files, name)
		wantEqual(s.t, "keys in "+name, strings.Contains(string(data), "MARKER"), false)
		return err
	}); err != nil {
		s.t.Fatal(err)
	}
}

// TestSetupModeUntilTheQueueRuns is the first evening of a new user: nothing is
// there, and everything is completed without a restart.
func TestSetupModeUntilTheQueueRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts as tools")
	}
	s := newWebServer(t)
	archive := s.archiveOrg()
	s.start()
	link := s.login()
	wantEqual(t, "minutes", link.Minutes, 10)
	wantEqual(t, "the link starts with the usual address", strings.HasPrefix(link.URL, "http://127.0.0.1:8091/"), true)
	var overview struct {
		Server  struct{ Queue string }
		Notices []struct{ Code string }
	}
	s.call("GET", "/api/v1/overview", nil, &overview)
	wantEqual(t, "queue", overview.Server.Queue, "paused")
	wantEqual(t, "first notice", overview.Notices[0].Code, "setup")
	wantEqual(t, "missing", s.setup("POST", "/api/v1/setup/check"), "archive_keys ytdlp deno ffmpeg")
	text := map[string]string{"text": "https://www.youtube.com/watch?v=aaaaaaaaaaa"}
	wantEqual(t, "preview without yt-dlp", s.call("POST", "/api/v1/previews", text, nil), http.StatusServiceUnavailable)

	store := s.openStore()
	waiting, err := store.Enqueue(t.Context(), domain.Job{URL: "https://site.example/video"})
	wantErr(t, "add a job", err, nil)
	const keysPath = "/api/v1/settings/archive-keys"
	keys := map[string]string{"access_key": markerAccess, "secret_key": markerSecret}
	wantEqual(t, "rejected keys", s.call("PUT", keysPath, keys, nil), http.StatusUnprocessableEntity)
	wantEqual(t, "rejected keys were saved", s.w.HasCredentials(), false)
	archive.accepted.Store(markerAccess)
	var state struct{ State, Path string }
	s.call("PUT", keysPath, keys, &state)
	wantEqual(t, "accepted keys", state.State, "accepted")
	info, err := os.Stat(state.Path)
	wantErr(t, "key file", err, nil)
	wantEqual(t, "mode of the key file", info.Mode().Perm(), 0o600)
	wantEqual(t, "missing after the keys", s.setup("GET", "/api/v1/setup"), "ytdlp deno ffmpeg")
	job, err := store.Get(t.Context(), waiting.ID)
	wantErr(t, "job", err, nil)
	wantEqual(t, "runs before the setup was complete", job.Attempts, 0)

	s.installTools()
	wantEqual(t, "missing at the end", s.setup("POST", "/api/v1/setup/check"), "")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	waitUntil(ctx, t, s.done, func() bool {
		job, err := store.Get(ctx, waiting.ID)
		return err == nil && job.Attempts > 0 // the queue runs without a restart
	})
	s.end()
	wantEqual(t, "the log tells about it", strings.Contains(s.logs.String(), "the setup is complete"), true)
	s.noKeyOutside(state.Path)
}

func TestStatusInSetupMode(t *testing.T) {
	s := newWebServer(t)
	status, err := s.w.serverStatus(t.Context(), s.cfg, s.paths)
	wantErr(t, "status", err, nil)
	wantEqual(t, "ready", status.Ready, false)
	wantEqual(t, "web interface", status.WebEnabled, true)
	wantEqual(t, "address", status.WebURL, "http://127.0.0.1:8091")
	wantEqual(t, "tunnel", status.WebTunnel != "" && status.WebTunnelHost, true)
	wantEqual(t, "login command", strings.HasSuffix(status.WebLogin, "web login"), true)
}

func TestPortThatIsTaken(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts as tools")
	}
	taken := func(string, string) (net.Listener, error) {
		return nil, &net.OpError{Op: "listen", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
	}
	t.Run("during the setup", func(t *testing.T) {
		s := newWebServer(t)
		calls := 0
		s.w.sys.Host.Listen = func(network, address string) (net.Listener, error) {
			if calls++; calls <= 1 {
				return net.Listen(network, "127.0.0.1:0") // it was free when the server looked
			}
			return taken(network, address)
		}
		if err := s.w.serve(t.Context(), s.cfg, s.paths); err == nil || !strings.Contains(err.Error(), "web interface cannot start") {
			t.Errorf("serve = %v", err)
		}
	})
	t.Run("server that is ready", func(t *testing.T) {
		s := newWebServer(t)
		s.installTools()
		// Nobody could install a recommended part without the web interface.
		if err := os.Remove(filepath.Join(s.paths.Bin, "deno")); err != nil {
			t.Fatal(err)
		}
		if _, err := s.w.SaveCredentials(t.Context(), markerAccess, markerSecret); err != nil {
			t.Fatal(err)
		}
		s.w.sys.Host.Listen = taken
		status, err := s.w.serverStatus(t.Context(), s.cfg, s.paths)
		if err != nil || status.WebEnabled || status.WebReason != "address_in_use" || !status.Ready {
			t.Fatalf("status = %+v %v", status, err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		go func() { s.done <- s.w.serve(ctx, s.cfg, s.paths) }()
		waitUntil(ctx, t, s.done, func() bool { return strings.Contains(s.logs.String(), "the web interface is off") })
		store := s.openStore()
		job, err := store.Enqueue(ctx, domain.Job{URL: "https://site.example/video"})
		if err != nil {
			t.Fatal(err)
		}
		waitUntil(ctx, t, s.done, func() bool { got, err := store.Get(ctx, job.ID); return err == nil && got.Attempts > 0 })
		cancel()
		if err := <-s.done; err != nil {
			t.Errorf("serve = %v", err)
		}
	})
}

func TestWebStatusNamesTheReason(t *testing.T) {
	s := newWebServer(t)
	reason := func(change func(*config.Config)) string {
		t.Helper()
		cfg := s.cfg
		change(&cfg)
		status, err := s.w.serverStatus(t.Context(), cfg, s.paths)
		if err != nil || status.WebEnabled || status.WebDir == "" {
			t.Fatalf("status = %+v %v", status, err)
		}
		return status.WebReason
	}
	if got := reason(func(c *config.Config) { c.Web.Enabled = false }); got != "disabled" {
		t.Errorf("reason = %q", got)
	}
	if got := reason(func(c *config.Config) { c.Web.TLSCert, c.Web.TLSKey = "/none", "/none" }); got != "tls_files" {
		t.Errorf("reason = %q", got)
	}
	state, err := webstate.Open(s.paths.Data, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.Close() }()
	release, err := state.Lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := reason(func(*config.Config) {}); got != "already_running" {
		t.Errorf("reason = %q", got)
	}
	release()
	s.w.sys.Host.Listen = func(string, string) (net.Listener, error) { return nil, errors.New("no such address") }
	if got := reason(func(*config.Config) {}); got != "address_unusable" {
		t.Errorf("reason = %q", got)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(webstate.Path(s.paths.Data), 0o755); err != nil { // #nosec G302 -- the test needs an open directory
			t.Fatal(err)
		}
		if got := reason(func(*config.Config) {}); got != "state_dir" {
			t.Errorf("reason = %q", got)
		}
	}
}
