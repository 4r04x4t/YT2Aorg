package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeproxy/proxytest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/routetest"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/webstate"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	adminID = 11
	userID  = 22
	otherID = 33

	// Marker secrets must never appear in an answer, a log or a file.
	markerAccess   = "MARKERaccess0001"
	markerSecret   = "MARKERsecret0001"
	markerProxy    = "MARKERproxyPassword"
	markerCookies  = "/MARKERcookies/cookies.txt"
	missingJobID   = "00000000000000000000000000000000"
	exampleChannel = "UCExample0Channel0000000"
)

// fixture is a server with real use cases on a real store.
type fixture struct {
	t        *testing.T
	server   *Server
	deps     Deps
	store    *sqlstore.Store
	state    *webstate.Store
	dir      string
	resolver *fakeResolver
	vault    *fakeVault
	hold     *fakeHold
	hub      *app.ProgressHub
	routes   *routetest.Routes
	gate     *app.Readiness
	logs     *lockedBuffer
	missing  map[string]bool // parts of the setup that are not there
	mu       sync.Mutex
	offset   time.Duration
	frozen   time.Time      // the time that stands still, if any
	users    map[int64]bool // configured users; true for an administrator
}

func (f *fixture) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.frozen.IsZero() {
		return f.frozen.Add(f.offset)
	}
	return time.Now().Add(f.offset)
}

// freeze stops the clock, so that a slow computer does not change a result that
// depends on time. Only advance moves it from then on.
func (f *fixture) freeze() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frozen = time.Now()
}

func (f *fixture) advance(by time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.offset += by
}

func (f *fixture) parts(context.Context, map[string]app.ReadinessItem) []app.ReadinessItem {
	f.mu.Lock()
	defer f.mu.Unlock()
	var items []app.ReadinessItem
	for _, id := range []string{app.PartArchiveKeys, app.PartYtDlp, app.PartDeno, app.PartFFmpeg, app.PartWorkDir} {
		item := app.ReadinessItem{ID: id, OK: !f.missing[id], Required: true, Commands: []string{}}
		if !item.OK {
			item.Commands = []string{"yt2aorg setup"}
		}
		items = append(items, item)
	}
	return items
}

// newFixture builds a server that listens on loopback only; change adapts the
// dependencies before the server is built.
func newFixture(t *testing.T, change ...func(*fixture, *Deps)) *fixture {
	t.Helper()
	f := &fixture{
		t: t, dir: t.TempDir(), resolver: &fakeResolver{}, vault: &fakeVault{}, hold: &fakeHold{},
		logs: &lockedBuffer{}, missing: map[string]bool{},
		users: map[int64]bool{adminID: true, userID: false, otherID: false},
	}
	f.hub = &app.ProgressHub{}
	var err error
	if f.store, err = sqlstore.Open(t.Context(), filepath.Join(f.dir, "jobs.sqlite")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.store.Close() })
	logger := slog.New(slog.NewTextHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if f.state, err = webstate.Open(f.dir, logger); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.state.Close() })
	f.gate = &app.Readiness{Check: f.parts, Now: f.now}
	if _, err := f.gate.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	fetch := domain.FetchOptions{Proxy: "http://user:" + markerProxy + "@proxy.example:8080", CookiesFile: markerCookies}
	intake := &app.Intake{
		Store: f.store, Resolver: f.resolver, Defaults: domain.JobOptions{Fetch: fetch}, CanLookUp: f.gate.CanLookUp, Now: f.now,
	}
	jobs := &app.JobDesk{Store: f.store, Intake: intake, Repair: func(job domain.Job, problem string) string {
		if problem != app.ProblemUnverified {
			return ""
		}
		return "yt2aorg archive '" + job.URL + "'"
	}}
	f.routes = routetest.New(t, routetest.Line{Name: "home", Proxy: (&proxytest.Proxy{Scheme: "http", User: "owner", Password: markerProxy}).Start(t)})
	sites := &app.SiteDesk{Store: f.store, Now: f.now}
	channels := &app.ChannelDesk{
		Manager: &app.ChannelManager{Channels: f.store, Resolver: f.resolver}, Intake: intake,
		OnChange: func() { f.hub.Refresh(app.TopicChannels) },
	}
	f.deps = Deps{
		Access: &app.WebAccess{Store: f.state, Now: f.now, Role: func(id int64) (bool, bool) {
			f.mu.Lock()
			defer f.mu.Unlock()
			admin, known := f.users[id]
			return admin, known
		}},
		View: &app.ServerView{
			Version: "0.3.0", StartedAt: f.now(), VideoWorkers: 1, LiveWorkers: 1, Jobs: jobs, Readiness: f.gate, Hold: f.hold,
			Disk:  func(context.Context) *app.DiskState { return &app.DiskState{Free: 21474836480, Reserve: 1000000000} },
			Sites: sites, Now: f.now,
		},
		Setup:           &app.SetupDesk{Readiness: f.gate, Hold: f.hold},
		Keys:            &app.KeysDesk{Vault: f.vault, Hold: f.hold, Now: f.now},
		Settings:        &app.SettingsDesk{Read: func() app.Settings { return app.Settings{File: "/etc/config.yaml"} }},
		Jobs:            jobs,
		Sites:           sites,
		Routes:          &app.RouteDesk{Gate: f.routes.Gate},
		Previews:        &app.PreviewBoard{Intake: intake, OnChange: f.hub.PreviewChanged},
		Channels:        channels,
		ChannelRequests: &app.ChannelBoard{Desk: channels, OnChange: f.hub.ChannelRequestChanged},
		Hub:             f.hub, LiveSegments: f.store.ListLiveSegments, Version: "0.3.0", TimeZone: "Europe/Budapest",
		Languages: []string{"en", "hu"}, Limits: Limits{MaxAttempts: 5, RetentionDays: 30},
		KeysCommand: "yt2aorg setup --skip-tools", Local: true, Logger: logger, Now: f.now,
	}
	t.Cleanup(f.deps.Previews.Close)
	t.Cleanup(f.deps.ChannelRequests.Close)
	for _, apply := range change {
		apply(f, &f.deps)
	}
	if err := f.deps.Access.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.server, err = New(f.deps); err != nil {
		t.Fatal(err)
	}
	f.server.timing.keepAlive, f.server.timing.collect = 50*time.Millisecond, 5*time.Millisecond
	return f
}

// browser is one logged-in client.
type browser struct {
	f      *fixture
	cookie *http.Cookie
	csrf   string
	host   string
	header http.Header
}

func (f *fixture) actor(id int64) app.Actor {
	f.t.Helper()
	if id == 0 {
		return app.LocalAdmin()
	}
	actor, err := app.NewActor(id, f.users[id])
	if err != nil {
		f.t.Fatal(err)
	}
	return actor
}

func (f *fixture) nobody() *browser {
	return &browser{f: f, host: "127.0.0.1:8091", header: http.Header{}}
}

func (f *fixture) link(id int64) string {
	f.t.Helper()
	token, _, err := f.deps.Access.IssueLink(f.t.Context(), f.actor(id))
	if err != nil {
		f.t.Fatal(err)
	}
	return token
}

// login goes through the real login.
func (f *fixture) login(id int64) *browser {
	f.t.Helper()
	b := f.nobody()
	response := b.do("POST", "/api/v1/login", map[string]string{"token": f.link(id)})
	if response.StatusCode != http.StatusNoContent {
		f.t.Fatalf("login = %d", response.StatusCode)
	}
	b.keep(response)
	return b
}

// keep takes over the cookie of a login and asks for the CSRF value.
func (b *browser) keep(response *http.Response) {
	b.f.t.Helper()
	cookies := response.Cookies()
	if len(cookies) != 1 {
		b.f.t.Fatalf("login set %d cookies", len(cookies))
	}
	b.cookie = cookies[0]
	var session sessionView
	b.get("/api/v1/session", &session)
	b.csrf = session.CSRF
}

func (b *browser) request(method, path string, body any) *http.Request {
	b.f.t.Helper()
	var reader io.Reader
	switch body := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(body)
	default:
		data, err := json.Marshal(body)
		if err != nil {
			b.f.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	request := httptest.NewRequestWithContext(b.f.t.Context(), method, "http://"+b.host+path, reader)
	request.RemoteAddr = "127.0.0.1:54321"
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if b.cookie != nil {
		request.AddCookie(b.cookie)
	}
	if b.csrf != "" && method != http.MethodGet {
		request.Header.Set(csrfHeader, b.csrf)
	}
	for name, values := range b.header {
		request.Header[name] = values
	}
	return request
}

func (b *browser) do(method, path string, body any) *http.Response {
	b.f.t.Helper()
	recorder := httptest.NewRecorder()
	b.f.server.Handler().ServeHTTP(recorder, b.request(method, path, body))
	return recorder.Result()
}

// call sends a request, checks the status and decodes the answer strictly.
func (b *browser) call(method, path string, body any, status int, into any) string {
	b.f.t.Helper()
	response := b.do(method, path, body)
	data, err := io.ReadAll(response.Body)
	if err != nil {
		b.f.t.Fatal(err)
	}
	if response.StatusCode != status {
		b.f.t.Fatalf("%s %s = %d, want %d: %s", method, path, response.StatusCode, status, data)
	}
	if into != nil {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(into); err != nil {
			b.f.t.Fatalf("%s %s: %v: %s", method, path, err, data)
		}
	}
	return string(data)
}

func (b *browser) get(path string, into any) string {
	b.f.t.Helper()
	return b.call("GET", path, nil, http.StatusOK, into)
}

// refused checks the status and the code of an error.
func (b *browser) refused(method, path string, body any, status int, code string) errorView {
	b.f.t.Helper()
	var failure errorBody
	b.call(method, path, body, status, &failure)
	if failure.Error.Code != code {
		b.f.t.Fatalf("%s %s: code %q, want %q", method, path, failure.Error.Code, code)
	}
	return failure.Error
}

// addJob stores a job of a user in a state.
func (f *fixture) addJob(owner int64, url string, state domain.JobState, change ...func(*domain.Job)) domain.Job {
	f.t.Helper()
	job, err := f.store.Enqueue(f.t.Context(), domain.Job{URL: url, UserID: owner, Options: domain.JobOptions{Title: "T"}})
	if err != nil {
		f.t.Fatal(err)
	}
	if state == domain.JobQueued {
		return job
	}
	leased, ok, err := f.store.Lease(f.t.Context(), "worker", time.Hour)
	for ; ok && err == nil && leased.ID != job.ID; leased, ok, err = f.store.Lease(f.t.Context(), "worker", time.Hour) {
		defer func(id string) {
			_ = f.store.Defer(f.t.Context(), domain.Job{ID: id, LeaseOwner: "worker"}, time.Time{})
		}(leased.ID)
	}
	if err != nil || !ok {
		f.t.Fatalf("lease %s: %v %v", job.ID, ok, err)
	}
	job, job.State = leased, state
	for _, apply := range change {
		apply(&job)
	}
	switch state {
	case domain.JobDownloading, domain.JobUploading, domain.JobVerifying, domain.JobLeased:
		err = f.store.Update(f.t.Context(), job)
	case domain.JobFailed:
		err = f.store.Fail(f.t.Context(), job, time.Time{})
	case domain.JobCancelled:
		err = f.store.Cancel(f.t.Context(), job.ID)
	default:
		err = f.store.Complete(f.t.Context(), job)
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return job
}

// addChannel stores the watched example channel.
func (f *fixture) addChannel(owner int64) {
	f.t.Helper()
	if err := f.store.CreateChannel(f.t.Context(), domain.Channel{
		ID: exampleChannel, URL: "https://www.youtube.com/channel/" + exampleChannel, Collection: "test_collection",
		Auto: true, UserID: owner, NextCheck: time.Now(), Options: domain.ChannelOptions{
			Sections: []string{"videos", "shorts", "streams"}, Interval: 15 * time.Minute, Chat: domain.ChatOff,
		},
	}); err != nil {
		f.t.Fatal(err)
	}
}

// wantEqual compares two values.
func wantEqual[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

// text is the value of an optional text, or "null".
func text(value *string) string {
	if value == nil {
		return "null"
	}
	return *value
}

// eventually waits for something that happens in the background.
func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 1000 {
		if done() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", what)
}

var errMarker = errors.New("cannot reach http://user:" + markerProxy + "@proxy.example:8080/path?signature=" + markerSecret)

// do hands a request to the server.
func (f *fixture) do(request *http.Request) *http.Response {
	recorder := httptest.NewRecorder()
	f.server.Handler().ServeHTTP(recorder, request)
	return recorder.Result()
}

// shows compares parts of a JSON answer. A key is a path such as "problem.key"
// or "videos.0.title".
func shows(t *testing.T, what, data string, want map[string]any) {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(data))
	decoder.UseNumber()
	var answer any
	if err := decoder.Decode(&answer); err != nil {
		t.Fatalf("%s: %v: %s", what, err, data)
	}
	for path, value := range want {
		got := answer
		for _, step := range strings.Split(path, ".") {
			switch node := got.(type) {
			case map[string]any:
				got = node[step]
			case []any:
				at, err := strconv.Atoi(step)
				if err != nil || at >= len(node) {
					t.Fatalf("%s: there is no %s in %s", what, path, data)
				}
				got = node[at]
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(value) {
			t.Errorf("%s: %s = %v, want %v", what, path, got, value)
		}
	}
}
