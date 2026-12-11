package wire

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	coreaccess "github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type runtimeAccessStoreFake struct {
	sessions         []domain.CookieSession
	proxies          []domain.Proxy
	listSessionsErr  error
	listProxiesErr   error
	sessionHealthErr error
}

func TestRuntimeAccessSeparatesLocalAndTelegramOwners(t *testing.T) {
	store := &runtimeAccessStoreFake{
		sessions: []domain.CookieSession{
			{ID: "local", UserID: domain.LocalAccessOwner, Site: "youtube.com", Cookies: []byte("local-cookies")},
			{ID: "telegram", UserID: 1, Site: "youtube.com", Cookies: []byte("telegram-cookies")},
		},
		proxies: []domain.Proxy{
			{ID: "local", UserID: domain.LocalAccessOwner, Site: "youtube.com", URL: "http://local", Enabled: true},
			{ID: "telegram", UserID: 1, Site: "youtube.com", URL: "http://telegram", Enabled: true},
		},
	}
	shared := sharedArchiver{
		accessStore: store, sessions: &coreaccess.SessionPool{Store: store}, proxies: &coreaccess.ProxyPool{Store: store},
	}
	for _, owner := range []int64{domain.LocalAccessOwner, 1} {
		want := "local"
		if owner == 1 {
			want = "telegram"
		}
		fetch, err := shared.previewFetch(t.Context(), owner, "https://youtube.com/watch?v=abc", domain.FetchOptions{})
		if err != nil || string(fetch.CookieData) != want+"-cookies" || fetch.Proxy != "http://"+want {
			t.Fatalf("wrong access selected for owner %d: %v", owner, err)
		}
	}
}

func TestExplicitFetchOptionsOverrideStoredAccess(t *testing.T) {
	store := &runtimeAccessStoreFake{
		sessions: []domain.CookieSession{{ID: "session", UserID: domain.LocalAccessOwner, Site: "youtube.com", Cookies: []byte("stored"), ProxyID: "proxy"}},
		proxies:  []domain.Proxy{{ID: "proxy", UserID: domain.LocalAccessOwner, Site: "youtube.com", URL: "http://stored", Enabled: true}},
	}
	shared := sharedArchiver{
		accessStore: store, sessions: &coreaccess.SessionPool{Store: store}, proxies: &coreaccess.ProxyPool{Store: store},
	}
	for _, tt := range []struct {
		name        string
		fetch       domain.FetchOptions
		wantCookies string
		wantData    string
		wantProxy   string
	}{
		{name: "explicit cookies", fetch: domain.FetchOptions{CookiesFile: "chosen", CookiesExplicit: true}, wantCookies: "chosen", wantProxy: "http://stored"},
		{name: "explicit proxy", fetch: domain.FetchOptions{Proxy: "http://chosen", ProxyExplicit: true}, wantData: "stored", wantProxy: "http://chosen"},
		{name: "explicit empty proxy", fetch: domain.FetchOptions{ProxyExplicit: true}, wantData: "stored"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := shared.previewFetch(t.Context(), domain.LocalAccessOwner, "https://youtube.com/watch?v=abc", tt.fetch)
			if err != nil || got.CookiesFile != tt.wantCookies || string(got.CookieData) != tt.wantData || got.Proxy != tt.wantProxy {
				t.Fatalf("explicit access was not respected: %v", err)
			}
		})
	}
}

type captureScopedResolver struct {
	seen []domain.FetchOptions
}

func (r *captureScopedResolver) Entries(_ context.Context, rawURL string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	r.seen = append(r.seen, fetch)
	return []ports.Entry{{URL: rawURL, ID: rawURL, Extractor: "generic"}}, nil
}

func (r *captureScopedResolver) Probe(_ context.Context, _ string, fetch domain.FetchOptions) (domain.Info, error) {
	r.seen = append(r.seen, fetch)
	return domain.Info{}, nil
}

func TestScopedResolverSelectsLocalAccessPerURL(t *testing.T) {
	store := &runtimeAccessStoreFake{
		sessions: []domain.CookieSession{{ID: "local", UserID: domain.LocalAccessOwner, Site: "youtube.com", Cookies: []byte("local-cookies")}},
		proxies:  []domain.Proxy{{ID: "local", UserID: domain.LocalAccessOwner, Site: "youtube.com", URL: "http://local", Enabled: true}},
	}
	shared := sharedArchiver{
		accessStore: store, sessions: &coreaccess.SessionPool{Store: store}, proxies: &coreaccess.ProxyPool{Store: store},
	}
	inner := &captureScopedResolver{}
	resolver := &scopedResolver{inner: inner, fetch: shared.previewFetch, owner: domain.LocalAccessOwner}
	options := domain.FetchOptions{CookiesFile: "machine-cookies", Proxy: "http://machine"}
	if _, err := resolver.Entries(t.Context(), "https://youtube.com/watch?v=abc", options); err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.Probe(t.Context(), "https://media.example.org/watch/1", options); err != nil {
		t.Fatal(err)
	}
	if len(inner.seen) != 2 || string(inner.seen[0].CookieData) != "local-cookies" ||
		inner.seen[0].Proxy != "http://local" || inner.seen[0].CookiesFile != "" {
		t.Fatal("local site-scoped credentials were not used for resolution")
	}
	if len(inner.seen[1].CookieData) != 0 || inner.seen[1].CookiesFile != "machine-cookies" ||
		inner.seen[1].Proxy != "http://machine" {
		t.Fatal("credentials crossed site boundaries during resolution")
	}
}

type standaloneCaptureRunner struct{ fetch domain.FetchOptions }

func (r *standaloneCaptureRunner) ArchiveMany(ctx context.Context, urls []string, options app.Options) (app.Report, error) {
	if options.FetchForURL == nil {
		return app.Report{}, errors.New("standalone access selection not configured")
	}
	fetch, err := options.FetchForURL(ctx, urls[0], options.Fetch)
	r.fetch = fetch
	return app.Report{}, err
}

func TestStandaloneRunnerUsesLocalAccess(t *testing.T) {
	sys, home := testSystem(t)
	w := &wiring{sys: sys}
	paths := config.Paths{Config: filepath.Join(home, "config"), Data: filepath.Join(home, "data")}
	if err := w.EnsureSecretKey(t.Context(), paths); err != nil {
		t.Fatal(err)
	}
	store, err := w.openJobs(t.Context(), config.Config{}, paths)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertSession(t.Context(), domain.CookieSession{
		ID: "local", Name: "local", Site: "youtube.com", UserID: domain.LocalAccessOwner, Cookies: []byte("local-cookies"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertSession(t.Context(), domain.CookieSession{
		ID: "telegram", Name: "telegram", Site: "youtube.com", UserID: 1, Cookies: []byte("telegram-cookies"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	inner := &standaloneCaptureRunner{}
	runner := standaloneRunner{inner: inner, wiring: w, cfg: config.Config{}, paths: paths}
	if _, err := runner.ArchiveMany(t.Context(), []string{"https://youtube.com/watch?v=abc"}, app.Options{}); err != nil {
		t.Fatal(err)
	}
	if string(inner.fetch.CookieData) != "local-cookies" {
		t.Fatal("standalone archive selected the wrong owner's session")
	}
}

func (s *runtimeAccessStoreFake) ListSessions(_ context.Context, filter domain.SessionFilter) ([]domain.CookieSession, error) {
	if s.listSessionsErr != nil {
		return nil, s.listSessionsErr
	}
	var out []domain.CookieSession
	for _, session := range s.sessions {
		if filter.UserID == session.UserID && (filter.Site == "" || session.Site == "" || filter.Site == session.Site) {
			out = append(out, session)
		}
	}
	return out, nil
}

func (s *runtimeAccessStoreFake) SetSessionHealth(_ context.Context, id string, userID int64, cooldown time.Time) error {
	if s.sessionHealthErr != nil {
		return s.sessionHealthErr
	}
	for index := range s.sessions {
		if s.sessions[index].ID == id && s.sessions[index].UserID == userID {
			s.sessions[index].CooldownUntil = cooldown
			return nil
		}
	}
	return domain.ErrAccessNotFound
}

func TestAccessHealthFailureKeepsBotCheckClassification(t *testing.T) {
	healthErr := errors.New("session health unavailable")
	store := &runtimeAccessStoreFake{
		sessions:         []domain.CookieSession{{ID: "session", UserID: 42, Site: "youtube.com", Cookies: []byte("cookies")}},
		proxies:          []domain.Proxy{{ID: "proxy", UserID: 42, Site: "youtube.com", URL: "http://proxy", Enabled: true}},
		sessionHealthErr: healthErr,
	}
	inner := &failoverArchiveRunner{}
	runner := accessArchiveRunner{
		inner: inner, store: store, sessions: &coreaccess.SessionPool{Store: store},
		proxies: &coreaccess.ProxyPool{Store: store},
		job:     domain.Job{ID: "job", UserID: 42, URL: "https://youtube.com/watch?v=abc"},
	}
	_, err := runner.ArchiveMany(t.Context(), []string{runner.job.URL}, app.Options{})
	var failure *domain.AccessFailure
	if !errors.Is(err, healthErr) || !errors.Is(err, domain.ErrBotCheck) || !errors.As(err, &failure) ||
		failure.SessionID != "session" || failure.ProxyID != "proxy" || store.proxies[0].Failures != 1 {
		t.Fatalf("health failure lost bot check or proxy update: %v", err)
	}
}

func (s *runtimeAccessStoreFake) ListProxies(_ context.Context, filter domain.ProxyFilter) ([]domain.Proxy, error) {
	if s.listProxiesErr != nil {
		return nil, s.listProxiesErr
	}
	var out []domain.Proxy
	for _, proxy := range s.proxies {
		if filter.UserID == proxy.UserID && (filter.Site == "" || proxy.Site == "" || filter.Site == proxy.Site) {
			out = append(out, proxy)
		}
	}
	return out, nil
}

func (s *runtimeAccessStoreFake) GetProxy(_ context.Context, id string) (domain.Proxy, error) {
	for _, proxy := range s.proxies {
		if proxy.ID == id {
			return proxy, nil
		}
	}
	return domain.Proxy{}, domain.ErrAccessNotFound
}

func (s *runtimeAccessStoreFake) SetProxyHealth(_ context.Context, id string, userID int64, cooldown time.Time) error {
	for index := range s.proxies {
		if s.proxies[index].ID == id && s.proxies[index].UserID == userID {
			s.proxies[index].Failures++
			s.proxies[index].CooldownUntil = cooldown
			return nil
		}
	}
	return domain.ErrAccessNotFound
}

type captureAccessRunner struct {
	options []app.Options
	runErr  error
}

type failoverArchiveRunner struct {
	proxies []string
	cookies []string
	failure error
}

func (r *failoverArchiveRunner) ArchiveMany(_ context.Context, urls []string, options app.Options) (app.Report, error) {
	r.proxies = append(r.proxies, options.Fetch.Proxy)
	r.cookies = append(r.cookies, string(options.Fetch.CookieData))
	if len(r.proxies) == 1 {
		if r.failure != nil {
			return app.Report{Results: []app.Result{{URL: urls[0], Status: app.StatusFailed, Err: r.failure}}}, nil
		}
		return app.Report{Results: []app.Result{{URL: urls[0], Status: app.StatusBlocked, Err: domain.ErrBotCheck}}}, nil
	}
	return app.Report{Results: []app.Result{{URL: urls[0], Status: app.StatusDone}}}, nil
}

func TestDispatcherFailsOverProxyAfterNetworkTimeoutAndRestart(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "jobs.db")
	jobs, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = jobs.Close() })
	job, err := jobs.Enqueue(t.Context(), domain.Job{URL: "https://youtube.com/watch?v=abc", UserID: 42})
	if err != nil {
		t.Fatal(err)
	}
	store := &runtimeAccessStoreFake{
		proxies: []domain.Proxy{
			{ID: "a", UserID: 42, Site: "youtube.com", URL: "http://proxy-a", Enabled: true},
			{ID: "b", UserID: 42, Site: "youtube.com", URL: "http://proxy-b", Enabled: true},
		},
		sessions: []domain.CookieSession{{
			ID: "session", UserID: 42, Site: "youtube.com", Cookies: []byte("cookies"),
		}},
	}
	pool := &coreaccess.ProxyPool{Store: store, Now: func() time.Time { return now }}
	sessions := &coreaccess.SessionPool{Store: store, Now: func() time.Time { return now }}
	inner := &failoverArchiveRunner{failure: domain.ErrAccessTimeout}
	dispatcher := app.Dispatcher{
		Store: jobs, Owner: "worker", MaxAttempts: 3, Now: func() time.Time { return now },
		Jitter: func(time.Duration) time.Duration { return 0 },
		RunnerFactory: func(_ context.Context, job domain.Job, _ func(app.Event)) (app.ArchiveJobRunner, error) {
			return &accessArchiveRunner{inner: inner, store: store, sessions: sessions, proxies: pool, job: job}, nil
		},
	}
	if handled, err := dispatcher.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("first dispatch: handled=%v error=%v", handled, err)
	}
	waiting := requireTimeoutWaiting(t, jobs, job.ID, store, sessions)
	// The persisted hint must still select the other proxy after cooldown expires.
	now = waiting.NotBefore.Add(10 * time.Minute)
	jobs = reopenFailoverStore(t, jobs, path, func() time.Time { return now })
	dispatcher.Store = jobs
	pool = &coreaccess.ProxyPool{Store: store, Now: func() time.Time { return now }}
	sessions = &coreaccess.SessionPool{Store: store, Now: func() time.Time { return now }}
	if handled, err := dispatcher.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("retry dispatch: handled=%v error=%v", handled, err)
	}
	done, err := jobs.Get(t.Context(), job.ID)
	if err != nil || done.State != domain.JobDone || len(inner.proxies) != 2 ||
		inner.proxies[0] != "http://proxy-a" || inner.proxies[1] != "http://proxy-b" {
		t.Fatalf("proxy timeout did not fail over: job=%+v proxies=%v err=%v", done, inner.proxies, err)
	}
	if len(inner.cookies) != 2 || inner.cookies[0] != "cookies" || inner.cookies[1] != "cookies" {
		t.Fatal("proxy timeout incorrectly rotated the cookie session")
	}
}

func TestDispatcherWaitsForOnlyProxyCooldownWithoutSpendingRetry(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	jobs, err := sqlstore.Open(t.Context(), filepath.Join(t.TempDir(), "jobs.db"), sqlstore.WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = jobs.Close() })
	job, err := jobs.Enqueue(t.Context(), domain.Job{URL: "https://youtube.com/watch?v=abc", UserID: 42})
	if err != nil {
		t.Fatal(err)
	}
	store := &runtimeAccessStoreFake{proxies: []domain.Proxy{
		{ID: "only", UserID: 42, Site: "youtube.com", URL: "http://proxy", Enabled: true},
	}}
	pool := &coreaccess.ProxyPool{Store: store, Now: func() time.Time { return now }, Cooldown: 5 * time.Minute}
	inner := &failoverArchiveRunner{failure: domain.ErrAccessTimeout}
	dispatcher := app.Dispatcher{
		Store: jobs, Owner: "worker", MaxAttempts: 2, Now: func() time.Time { return now },
		Jitter: func(time.Duration) time.Duration { return 0 },
		RunnerFactory: func(_ context.Context, job domain.Job, _ func(app.Event)) (app.ArchiveJobRunner, error) {
			return &accessArchiveRunner{inner: inner, store: store, proxies: pool, job: job}, nil
		},
	}
	if handled, err := dispatcher.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("first dispatch: handled=%v error=%v", handled, err)
	}
	waiting, err := jobs.Get(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	now = waiting.NotBefore
	if handled, err := dispatcher.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("cooldown dispatch: handled=%v error=%v", handled, err)
	}
	now = requireProxyCooldownWaiting(t, jobs, job.ID, store, inner)
	if handled, err := dispatcher.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("post-cooldown dispatch: handled=%v error=%v", handled, err)
	}
	requireSingleProxyDone(t, jobs, job.ID, inner)
}

func TestDispatcherWaitsForPreviouslyFailedCoolingSession(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "jobs.db")
	jobs, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = jobs.Close() })
	job, err := jobs.Enqueue(t.Context(), domain.Job{
		URL: "https://youtube.com/watch?v=abc", UserID: 42,
		Options: domain.JobOptions{LastFailedSession: "session"},
	})
	if err != nil {
		t.Fatal(err)
	}
	until := now.Add(5 * time.Minute)
	store := &runtimeAccessStoreFake{sessions: []domain.CookieSession{{
		ID: "session", UserID: 42, Site: "youtube.com", Cookies: []byte("cookies"), CooldownUntil: until,
	}}}
	sessions := &coreaccess.SessionPool{Store: store, Now: func() time.Time { return now }}
	inner := &failoverArchiveRunner{proxies: []string{"previous"}, cookies: []string{"previous"}}
	dispatcher := app.Dispatcher{
		Store: jobs, Owner: "worker", MaxAttempts: 1, Now: func() time.Time { return now },
		RunnerFactory: func(_ context.Context, job domain.Job, _ func(app.Event)) (app.ArchiveJobRunner, error) {
			return &accessArchiveRunner{inner: inner, store: store, sessions: sessions, job: job}, nil
		},
	}
	if handled, err := dispatcher.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("cooldown dispatch: handled=%v error=%v", handled, err)
	}
	waiting, err := jobs.Get(t.Context(), job.ID)
	requireSessionCooldownWaiting(t, waiting, err, until, inner)
	jobs = reopenFailoverStore(t, jobs, path, func() time.Time { return now })
	dispatcher.Store = jobs
	sessions = &coreaccess.SessionPool{Store: store, Now: func() time.Time { return now }}
	now = until
	if handled, err := dispatcher.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("post-cooldown dispatch: handled=%v error=%v", handled, err)
	}
	finished, err := jobs.Get(t.Context(), job.ID)
	if err != nil || finished.State != domain.JobDone || len(inner.cookies) != 2 || inner.cookies[1] != "cookies" {
		t.Fatalf("job did not resume with session: job=%+v err=%v", finished, err)
	}
}

func requireSessionCooldownWaiting(t *testing.T, job domain.Job, err error, until time.Time, inner *failoverArchiveRunner) {
	t.Helper()
	if err != nil || job.State != domain.JobQueued || job.Attempts != 0 ||
		!job.NotBefore.Equal(until) || len(inner.cookies) != 1 {
		t.Fatalf("cooldown consumed a retry or ran anonymously: job=%+v err=%v", job, err)
	}
}

func TestCoolingSessionDoesNotBlockNewOrExplicitAccess(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	store := &runtimeAccessStoreFake{sessions: []domain.CookieSession{{
		ID: "session", UserID: 42, Site: "youtube.com", CooldownUntil: now.Add(time.Minute),
	}}}
	for _, tt := range []struct {
		name        string
		failed      string
		fetch       domain.FetchOptions
		wantCookies string
	}{
		{name: "new job"},
		{name: "explicit cookies", failed: "session", fetch: domain.FetchOptions{CookiesExplicit: true, CookiesFile: "chosen"}, wantCookies: "chosen"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := accessArchiveRunner{store: store, sessions: &coreaccess.SessionPool{Store: store, Now: func() time.Time { return now }},
				job: domain.Job{ID: "job", UserID: 42, URL: "https://youtube.com/watch?v=abc", Options: domain.JobOptions{LastFailedSession: tt.failed}}}
			options := app.Options{Fetch: tt.fetch}
			_, selected, _, _, err := runner.selectAccess(t.Context(), &options)
			if err != nil || selected || options.Fetch.CookiesFile != tt.wantCookies {
				t.Fatalf("unexpected access selection: selected=%v error=%v", selected, err)
			}
		})
	}
}

func TestDispatcherWaitsForCoolingAgeVerifiedSession(t *testing.T) {
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	jobs, err := sqlstore.Open(t.Context(), filepath.Join(t.TempDir(), "jobs.db"), sqlstore.WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = jobs.Close() })
	job, err := jobs.Enqueue(t.Context(), domain.Job{URL: "https://youtube.com/watch?v=abc", UserID: 42})
	if err != nil {
		t.Fatal(err)
	}
	until := now.Add(5 * time.Minute)
	store := &runtimeAccessStoreFake{sessions: []domain.CookieSession{{
		ID: "session", UserID: 42, Site: "youtube.com", AgeVerified: true,
		Cookies: []byte("cookies"), CooldownUntil: until,
	}}}
	sessions := &coreaccess.SessionPool{Store: store, Now: func() time.Time { return now }}
	inner := &failoverArchiveRunner{failure: domain.ErrAgeRestricted}
	dispatcher := app.Dispatcher{
		Store: jobs, Owner: "worker", Now: func() time.Time { return now },
		RunnerFactory: func(_ context.Context, job domain.Job, _ func(app.Event)) (app.ArchiveJobRunner, error) {
			return &accessArchiveRunner{inner: inner, store: store, sessions: sessions, job: job}, nil
		},
	}
	if handled, err := dispatcher.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("first dispatch: handled=%v error=%v", handled, err)
	}
	waiting, err := jobs.Get(t.Context(), job.ID)
	if err != nil || waiting.State != domain.JobQueued || waiting.Attempts != 0 || !waiting.NotBefore.Equal(until) {
		t.Fatalf("job did not wait for session: job=%+v err=%v", waiting, err)
	}
	now = until
	if handled, err := dispatcher.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("post-cooldown dispatch: handled=%v error=%v", handled, err)
	}
	finished, err := jobs.Get(t.Context(), job.ID)
	if err != nil || finished.State != domain.JobDone || len(inner.cookies) != 2 || inner.cookies[1] != "cookies" {
		t.Fatalf("job did not resume with session: job=%+v err=%v", finished, err)
	}
}

func requireProxyCooldownWaiting(t *testing.T, jobs *sqlstore.Store, id string, store *runtimeAccessStoreFake, inner *failoverArchiveRunner) time.Time {
	t.Helper()
	waiting, err := jobs.Get(t.Context(), id)
	if err != nil || waiting.State != domain.JobQueued || waiting.Attempts != 1 ||
		!waiting.NotBefore.Equal(store.proxies[0].CooldownUntil) || len(inner.proxies) != 1 {
		t.Fatalf("cooldown waiting job=%+v calls=%d err=%v", waiting, len(inner.proxies), err)
	}
	return waiting.NotBefore
}

func requireSingleProxyDone(t *testing.T, jobs *sqlstore.Store, id string, inner *failoverArchiveRunner) {
	t.Helper()
	finished, err := jobs.Get(t.Context(), id)
	if err != nil || finished.State != domain.JobDone || len(inner.proxies) != 2 ||
		inner.proxies[0] != "http://proxy" || inner.proxies[1] != "http://proxy" {
		t.Fatalf("post-cooldown job=%+v calls=%v err=%v", finished, inner.proxies, err)
	}
}

func requireTimeoutWaiting(t *testing.T, jobs *sqlstore.Store, jobID string, store *runtimeAccessStoreFake, sessions *coreaccess.SessionPool) domain.Job {
	t.Helper()
	waiting, err := jobs.Get(t.Context(), jobID)
	if err != nil || waiting.State != domain.JobQueued || waiting.Options.LastFailedProxy != "a" ||
		waiting.Options.LastFailedSession != "" || store.proxies[0].Failures != 1 {
		t.Fatalf("timeout recovery: job=%+v proxy failures=%d err=%v", waiting, store.proxies[0].Failures, err)
	}
	if _, err := sessions.Select(t.Context(), domain.SessionFilter{UserID: 42, Site: "youtube.com"}, coreaccess.SessionRequirements{}, "other"); err != nil {
		t.Fatalf("timeout cooled down the session: %v", err)
	}
	return waiting
}

func TestAccessArchiveRunnerLeavesTimeoutUnchangedWithoutStoredProxy(t *testing.T) {
	store := &runtimeAccessStoreFake{}
	inner := &captureAccessRunner{runErr: domain.ErrAccessTimeout}
	runner := accessArchiveRunner{
		inner: inner, store: store, proxies: &coreaccess.ProxyPool{Store: store},
		job: domain.Job{ID: "job", URL: "https://youtube.com/watch?v=abc", UserID: 42},
	}
	_, err := runner.ArchiveMany(t.Context(), []string{runner.job.URL}, app.Options{})
	var failure *domain.AccessFailure
	if !errors.Is(err, domain.ErrAccessTimeout) || errors.As(err, &failure) {
		t.Fatalf("timeout without selected proxy = %v", err)
	}
}

func TestAccessArchiveRunnerDoesNotCoolProxyForCancelledContext(t *testing.T) {
	store := &runtimeAccessStoreFake{proxies: []domain.Proxy{
		{ID: "a", UserID: 42, Site: "youtube.com", URL: "http://proxy-a", Enabled: true},
	}}
	ctx, cancel := context.WithCancel(t.Context())
	inner := &cancelAccessRunner{cancel: cancel}
	runner := accessArchiveRunner{
		inner: inner, store: store, proxies: &coreaccess.ProxyPool{Store: store},
		job: domain.Job{ID: "job", URL: "https://youtube.com/watch?v=abc", UserID: 42},
	}
	if _, err := runner.ArchiveMany(ctx, []string{runner.job.URL}, app.Options{}); !errors.Is(err, domain.ErrAccessTimeout) {
		t.Fatalf("ArchiveMany error = %v, want timeout", err)
	}
	if store.proxies[0].Failures != 0 {
		t.Fatal("cancellation incorrectly marked proxy unhealthy")
	}
}

type cancelAccessRunner struct{ cancel context.CancelFunc }

func (r *cancelAccessRunner) ArchiveMany(context.Context, []string, app.Options) (app.Report, error) {
	r.cancel()
	return app.Report{}, domain.ErrAccessTimeout
}

func TestDispatcherAutomaticallyFailsOverAfterBotCheck(t *testing.T) {
	t.Run("unpinned", func(t *testing.T) { testAutomaticProxyFailover(t, false, false, false) })
	t.Run("pinned", func(t *testing.T) { testAutomaticProxyFailover(t, true, false, false) })
	t.Run("unpinned after restart", func(t *testing.T) { testAutomaticProxyFailover(t, false, true, false) })
	t.Run("pinned after restart", func(t *testing.T) { testAutomaticProxyFailover(t, true, true, false) })
	t.Run("manual retry after restart", func(t *testing.T) { testAutomaticProxyFailover(t, true, true, true) })
}

func testAutomaticProxyFailover(t *testing.T, pinned, restart, terminal bool) {
	t.Helper()
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "jobs.db")
	jobs, err := sqlstore.Open(t.Context(), path, sqlstore.WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = jobs.Close() })
	job, err := jobs.Enqueue(t.Context(), domain.Job{URL: "https://youtube.com/watch?v=abc", UserID: 42})
	if err != nil {
		t.Fatal(err)
	}
	store := &runtimeAccessStoreFake{proxies: []domain.Proxy{
		{ID: "a", UserID: 42, Site: "youtube.com", URL: "http://proxy-a", Enabled: true},
		{ID: "b", UserID: 42, Site: "youtube.com", URL: "http://proxy-b", Enabled: true},
	}}
	if pinned {
		store.sessions = []domain.CookieSession{{
			ID: "session", UserID: 42, Site: "youtube.com", Cookies: []byte("cookies"), ProxyID: "a",
		}}
	} else {
		store.sessions = []domain.CookieSession{
			{ID: "a", UserID: 42, Site: "youtube.com", Cookies: []byte("cookies-a")},
			{ID: "b", UserID: 42, Site: "youtube.com", Cookies: []byte("cookies-b")},
		}
	}
	pool := &coreaccess.ProxyPool{Store: store, Now: func() time.Time { return now }}
	sessions := &coreaccess.SessionPool{Store: store, Now: func() time.Time { return now }}
	inner := &failoverArchiveRunner{}
	dispatcher := app.Dispatcher{
		Store: jobs, Owner: "worker", MaxAttempts: 3, Now: func() time.Time { return now },
		Jitter: func(time.Duration) time.Duration { return 0 },
		RunnerFactory: func(_ context.Context, job domain.Job, _ func(app.Event)) (app.ArchiveJobRunner, error) {
			return &accessArchiveRunner{inner: inner, store: store, sessions: sessions, proxies: pool, job: job}, nil
		},
	}
	if terminal {
		dispatcher.MaxAttempts = 1
	}
	if handled, err := dispatcher.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("first dispatch: handled=%v error=%v", handled, err)
	}
	waiting := requireFailoverWaiting(t, jobs, job.ID, pinned, terminal)
	if terminal {
		now = now.Add(time.Hour)
		if err := jobs.Retry(t.Context(), job.ID, now); err != nil {
			t.Fatal(err)
		}
		dispatcher.MaxAttempts = 3
	} else {
		now = waiting.NotBefore
	}
	if restart {
		jobs = reopenFailoverStore(t, jobs, path, func() time.Time { return now })
		dispatcher.Store = jobs
		pool = &coreaccess.ProxyPool{Store: store, Now: func() time.Time { return now }}
		sessions = &coreaccess.SessionPool{Store: store, Now: func() time.Time { return now }}
	}
	if handled, err := dispatcher.DispatchNext(t.Context()); !handled || err != nil {
		t.Fatalf("retry dispatch: handled=%v error=%v", handled, err)
	}
	requireFailoverDone(t, jobs, job.ID, inner, pinned)
}

func requireFailoverWaiting(t *testing.T, jobs *sqlstore.Store, jobID string, pinned, terminal bool) domain.Job {
	t.Helper()
	waiting, err := jobs.Get(t.Context(), jobID)
	wantState := domain.JobQueued
	if terminal {
		wantState = domain.JobBlocked
	}
	if err != nil || waiting.State != wantState {
		t.Fatalf("unexpected retry state=%s error=%v", waiting.State, err)
	}
	sessionID := "a"
	if pinned {
		sessionID = "session"
	}
	if waiting.Options.LastFailedProxy != "a" || waiting.Options.LastFailedSession != sessionID {
		t.Fatal("retry did not persist the failed access record IDs")
	}
	return waiting
}

func reopenFailoverStore(t *testing.T, jobs *sqlstore.Store, path string, now func() time.Time) *sqlstore.Store {
	t.Helper()
	if err := jobs.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- path is under t.TempDir
	if err != nil || bytes.Contains(raw, []byte("cookies-a")) || bytes.Contains(raw, []byte("http://proxy-a")) {
		t.Fatalf("job database contained access secrets or could not be read: %v", err)
	}
	jobs, err = sqlstore.Open(t.Context(), path, sqlstore.WithNow(now))
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

func requireFailoverDone(t *testing.T, jobs *sqlstore.Store, jobID string, inner *failoverArchiveRunner, pinned bool) {
	t.Helper()
	done, err := jobs.Get(t.Context(), jobID)
	if err != nil || done.State != domain.JobDone {
		t.Fatalf("job did not finish: state=%s error=%v", done.State, err)
	}
	wantProxy := "http://proxy-b"
	if pinned {
		wantProxy = "http://proxy-a"
	}
	if len(inner.proxies) != 2 || inner.proxies[0] != "http://proxy-a" || inner.proxies[1] != wantProxy {
		t.Fatalf("automatic failover proxies = %v", inner.proxies)
	}
	if !pinned && (len(inner.cookies) != 2 || inner.cookies[0] != "cookies-a" || inner.cookies[1] != "cookies-b") {
		t.Fatal("automatic failover did not rotate the cookie session")
	}
}

func (r *captureAccessRunner) ArchiveMany(_ context.Context, _ []string, options app.Options) (app.Report, error) {
	r.options = append(r.options, options)
	if len(r.options) == 1 {
		if r.runErr != nil {
			return app.Report{}, r.runErr
		}
		return app.Report{Results: []app.Result{{Err: domain.ErrBotCheck}}}, nil
	}
	return app.Report{}, nil
}

func TestAccessArchiveRunnerRotatesSessionsAndProxiesAfterBotCheck(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &runtimeAccessStoreFake{
		sessions: []domain.CookieSession{
			{ID: "session-a", UserID: 42, Site: "youtube.com", Cookies: []byte("cookies-a"), AgeVerified: true},
			{ID: "session-b", UserID: 42, Site: "youtube.com", Cookies: []byte("cookies-b"), AgeVerified: true},
		},
		proxies: []domain.Proxy{
			{ID: "proxy-a", UserID: 42, Site: "youtube.com", URL: "socks5://proxy-a", Enabled: true},
			{ID: "proxy-b", UserID: 42, Site: "youtube.com", URL: "socks5://proxy-b", Enabled: true},
		},
	}
	sessions := &coreaccess.SessionPool{Store: store, Now: func() time.Time { return now }, Cooldown: time.Minute}
	proxies := &coreaccess.ProxyPool{Store: store, Now: func() time.Time { return now }, Cooldown: time.Minute}
	inner := &captureAccessRunner{}
	runner := accessArchiveRunner{
		inner: inner, store: store, sessions: sessions, proxies: proxies,
		job: domain.Job{ID: "job-1", URL: "https://www.youtube.com/watch?v=abc", UserID: 42},
	}

	for range 2 {
		options := app.Options{Fetch: domain.FetchOptions{CookiesFile: "machine-cookies.txt"}}
		if _, err := runner.ArchiveMany(t.Context(), []string{runner.job.URL}, options); err != nil {
			t.Fatal(err)
		}
	}
	if len(inner.options) != 2 {
		t.Fatalf("runner calls = %d, want 2", len(inner.options))
	}
	if got := string(inner.options[0].Fetch.CookieData); got != "cookies-a" {
		t.Fatalf("first cookies = %q", got)
	}
	if inner.options[0].Fetch.CookiesFile != "" {
		t.Fatal("machine cookie path was not cleared when a stored session was selected")
	}
	if got := inner.options[0].Fetch.Proxy; got != "socks5://proxy-a" {
		t.Fatalf("first proxy = %q", got)
	}
	if !inner.options[0].Fetch.AgeVerified {
		t.Fatal("age-verified session flag was not passed to archiver")
	}
	if got := string(inner.options[1].Fetch.CookieData); got != "cookies-b" {
		t.Fatalf("second cookies = %q", got)
	}
	if got := inner.options[1].Fetch.Proxy; got != "socks5://proxy-b" {
		t.Fatalf("second proxy = %q", got)
	}
	if store.proxies[0].Failures != 1 {
		t.Fatalf("failed proxy count = %d, want 1", store.proxies[0].Failures)
	}
	durable := inner.options[0].Fetch.Durable()
	if len(durable.CookieData) != 0 || durable.Proxy != "" || durable.AgeVerified {
		t.Fatal("durable options retained runtime access data")
	}
}

func TestAccessRunnerUsesObservedChannelScope(t *testing.T) {
	store := &runtimeAccessStoreFake{
		sessions: []domain.CookieSession{
			{ID: "a-wrong", UserID: 42, Site: "youtube.com", ChannelID: "other", Cookies: []byte("wrong")},
			{ID: "b-matching", UserID: 42, Site: "youtube.com", ChannelID: "channel", Cookies: []byte("matching")},
		},
		proxies: []domain.Proxy{
			{ID: "a-wrong", UserID: 42, Site: "youtube.com", ChannelID: "other", URL: "http://wrong", Enabled: true},
			{ID: "b-matching", UserID: 42, Site: "youtube.com", ChannelID: "channel", URL: "http://matching", Enabled: true},
		},
	}
	inner := &captureAccessRunner{}
	runner := accessArchiveRunner{
		inner: inner, store: store, sessions: &coreaccess.SessionPool{Store: store},
		proxies: &coreaccess.ProxyPool{Store: store},
		job: domain.Job{ID: "job", UserID: 42, URL: "https://youtube.com/watch?v=abc",
			Options: domain.JobOptions{ChannelID: "channel"}},
	}
	if _, err := runner.ArchiveMany(t.Context(), []string{runner.job.URL}, app.Options{}); err != nil {
		t.Fatal(err)
	}
	if len(inner.options) != 1 || string(inner.options[0].Fetch.CookieData) != "matching" ||
		inner.options[0].Fetch.Proxy != "http://matching" {
		t.Fatal("job did not use access scoped to its channel")
	}
}

func TestChannelFetchUsesChannelScopedAccess(t *testing.T) {
	store := &runtimeAccessStoreFake{
		sessions: []domain.CookieSession{
			{ID: "other", UserID: 42, Site: "youtube.com", ChannelID: "other", Cookies: []byte("wrong")},
			{ID: "target", UserID: 42, Site: "youtube.com", ChannelID: "channel", Cookies: []byte("right"), ProxyID: "p"},
		},
		proxies: []domain.Proxy{{ID: "p", UserID: 42, Site: "youtube.com", ChannelID: "channel", URL: "http://proxy", Enabled: true}},
	}
	shared := sharedArchiver{
		accessStore: store, sessions: &coreaccess.SessionPool{Store: store}, proxies: &coreaccess.ProxyPool{Store: store},
	}
	fetch, err := shared.channelFetch(t.Context(), domain.Channel{
		ID: "channel", UserID: 42, URL: "https://youtube.com/channel/channel",
	}, domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if string(fetch.CookieData) != "right" || fetch.Proxy != "http://proxy" {
		t.Fatal("channel discovery did not select its scoped session and proxy")
	}
}

func TestPreviewFetchUsesOnlyOwnerAccess(t *testing.T) {
	store := &runtimeAccessStoreFake{
		sessions: []domain.CookieSession{{
			ID: "session", UserID: 42, Site: "youtube.com", Cookies: []byte("private-cookie"),
			AgeVerified: true, ProxyID: "proxy",
		}},
		proxies: []domain.Proxy{{ID: "proxy", UserID: 42, Site: "youtube.com", URL: "http://private-proxy", Enabled: true}},
	}
	shared := sharedArchiver{
		accessStore: store, sessions: &coreaccess.SessionPool{Store: store}, proxies: &coreaccess.ProxyPool{Store: store},
	}
	input := domain.FetchOptions{CookiesFile: "machine-cookies.txt"}
	fetch, err := shared.previewFetch(t.Context(), 42, "https://www.youtube.com/watch?v=abc", input)
	if err != nil {
		t.Fatal(err)
	}
	if string(fetch.CookieData) != "private-cookie" || fetch.CookiesFile != "" || fetch.Proxy != "http://private-proxy" {
		t.Fatal("owner's session and pinned proxy were not selected")
	}
	other, err := shared.previewFetch(t.Context(), 99, "https://youtube.com/watch?v=abc", input)
	if err != nil {
		t.Fatal(err)
	}
	if len(other.CookieData) != 0 || other.Proxy != "" || other.CookiesFile != input.CookiesFile {
		t.Fatal("another user received private access")
	}
}

func TestAccessArchiveRunnerPreservesMachineSessionWhenNoUserSession(t *testing.T) {
	inner := &captureAccessRunner{}
	runner := accessArchiveRunner{
		inner: inner, job: domain.Job{ID: "job", URL: "https://youtube.com/watch?v=abc"},
	}
	options := app.Options{Fetch: domain.FetchOptions{CookiesFile: "machine-cookies.txt", Proxy: "http://machine-proxy"}}
	if _, err := runner.ArchiveMany(t.Context(), []string{runner.job.URL}, options); err != nil {
		t.Fatal(err)
	}
	if got := inner.options[0].Fetch.CookiesFile; got != "machine-cookies.txt" {
		t.Fatalf("cookies file = %q", got)
	}
	if got := inner.options[0].Fetch.Proxy; got != "http://machine-proxy" {
		t.Fatalf("proxy = %q", got)
	}
}

func TestAccessArchiveRunnerUsesPinnedProxyAndFallsBackFromIneligibleSession(t *testing.T) {
	store := &runtimeAccessStoreFake{
		sessions: []domain.CookieSession{
			{ID: "not-member", UserID: 42, Site: "youtube.com", Cookies: []byte("cookies")},
			{ID: "member", UserID: 42, Site: "youtube.com", Cookies: []byte("member-cookies"), Member: true, ProxyID: "pinned"},
		},
		proxies: []domain.Proxy{
			{ID: "pinned", UserID: 42, Site: "youtube.com", URL: "socks5://pinned", Enabled: true},
		},
	}
	sessions := &coreaccess.SessionPool{Store: store}
	proxies := &coreaccess.ProxyPool{Store: store}
	inner := &captureAccessRunner{}
	runner := accessArchiveRunner{
		inner: inner, store: store, sessions: sessions, proxies: proxies,
		job: domain.Job{ID: "job", URL: "https://youtube.com/watch?v=abc", UserID: 42},
	}
	options := app.Options{IncludeMembersOnly: true}
	if _, err := runner.ArchiveMany(t.Context(), []string{runner.job.URL}, options); err != nil {
		t.Fatal(err)
	}
	if got := string(inner.options[0].Fetch.CookieData); got != "member-cookies" {
		t.Fatalf("member session = %q", got)
	}
	if got := inner.options[0].Fetch.Proxy; got != "socks5://pinned" {
		t.Fatalf("pinned proxy = %q", got)
	}
}

func TestAccessArchiveRunnerSkipsSessionsThatDoNotMeetMembershipPolicy(t *testing.T) {
	store := &runtimeAccessStoreFake{
		sessions: []domain.CookieSession{{ID: "regular", UserID: 42, Site: "youtube.com", Cookies: []byte("cookies")}},
	}
	inner := &captureAccessRunner{}
	runner := accessArchiveRunner{
		inner: inner, store: store, sessions: &coreaccess.SessionPool{Store: store},
		job: domain.Job{ID: "job", URL: "https://youtube.com/watch?v=abc", UserID: 42},
	}
	if _, err := runner.ArchiveMany(t.Context(), []string{runner.job.URL}, app.Options{IncludeMembersOnly: true}); err != nil {
		t.Fatal(err)
	}
	if got := inner.options[0].Fetch.CookieData; len(got) != 0 {
		t.Fatalf("non-member session was used: %q", got)
	}
}

func TestAccessArchiveRunnerReturnsErrorWhenConfiguredProxiesAreUnhealthy(t *testing.T) {
	store := &runtimeAccessStoreFake{
		proxies: []domain.Proxy{{ID: "disabled", UserID: 42, Enabled: false}},
	}
	runner := accessArchiveRunner{
		inner: &captureAccessRunner{}, store: store,
		sessions: &coreaccess.SessionPool{Store: store},
		proxies:  &coreaccess.ProxyPool{Store: store},
		job:      domain.Job{ID: "job", URL: "https://youtube.com/watch?v=abc", UserID: 42},
	}
	if _, err := runner.ArchiveMany(t.Context(), []string{runner.job.URL}, app.Options{}); !errors.Is(err, coreaccess.ErrNoHealthyProxy) {
		t.Fatalf("ArchiveMany error = %v, want ErrNoHealthyProxy", err)
	}
}

func TestAccessArchiveRunnerFallsBackToMachineProxyWhenNoProxyIsConfigured(t *testing.T) {
	store := &runtimeAccessStoreFake{}
	inner := &captureAccessRunner{runErr: domain.ErrBotCheck}
	runner := accessArchiveRunner{
		inner: inner, store: store,
		sessions: &coreaccess.SessionPool{Store: store},
		proxies:  &coreaccess.ProxyPool{Store: store},
		job:      domain.Job{ID: "job", URL: "https://media.example.org/watch/1", UserID: 42},
	}
	options := app.Options{Fetch: domain.FetchOptions{Proxy: "http://machine-proxy"}}
	if _, err := runner.ArchiveMany(t.Context(), []string{runner.job.URL}, options); !errors.Is(err, domain.ErrBotCheck) {
		t.Fatalf("ArchiveMany error = %v, want bot check", err)
	}
	if got := inner.options[0].Fetch.Proxy; got != "http://machine-proxy" {
		t.Fatalf("proxy = %q", got)
	}
}

func TestAccessArchiveRunnerRejectsPinnedProxyForAnotherSite(t *testing.T) {
	store := &runtimeAccessStoreFake{
		sessions: []domain.CookieSession{
			{ID: "session", UserID: 42, Site: "youtube.com", Cookies: []byte("cookies"), ProxyID: "wrong-site"},
		},
		proxies: []domain.Proxy{
			{ID: "wrong-site", UserID: 42, Site: "example.org", URL: "socks5://wrong", Enabled: true},
			{ID: "global", UserID: 42, URL: "socks5://global", Enabled: true},
		},
	}
	inner := &captureAccessRunner{runErr: domain.ErrBotCheck}
	runner := accessArchiveRunner{
		inner: inner, store: store,
		sessions: &coreaccess.SessionPool{Store: store},
		proxies:  &coreaccess.ProxyPool{Store: store},
		job:      domain.Job{ID: "job", URL: "https://youtube.com/watch?v=abc", UserID: 42},
	}
	_, err := runner.ArchiveMany(t.Context(), []string{runner.job.URL}, app.Options{})
	if !errors.Is(err, domain.ErrPinnedProxyUnavailable) || len(inner.options) != 0 {
		t.Fatalf("invalid pinned proxy was bypassed: %v", err)
	}
}

func TestAccessScopeMatching(t *testing.T) {
	if got := accessSite("https://www.youtube.com/watch?v=abc"); got != "youtube.com" {
		t.Fatalf("YouTube site = %q", got)
	}
	if got := accessSite("https://clips.example.org/watch/1"); got != "clips.example.org" {
		t.Fatalf("other site = %q", got)
	}
	filter := domain.ProxyFilter{Site: "youtube.com"}
	if !proxySiteMatches(domain.Proxy{}, filter) {
		t.Fatal("global proxy did not match")
	}
	if proxySiteMatches(domain.Proxy{Site: "example.org"}, filter) {
		t.Fatal("proxy scoped to another site matched")
	}
	if proxySiteMatches(domain.Proxy{ChannelID: "channel"}, filter) {
		t.Fatal("proxy scoped to another channel matched")
	}
}

func TestAccessArchiveRunnerPropagatesAccessStoreErrors(t *testing.T) {
	sessionErr := errors.New("session database unavailable")
	sessionStore := &runtimeAccessStoreFake{listSessionsErr: sessionErr}
	sessionRunner := accessArchiveRunner{
		inner: &captureAccessRunner{}, store: sessionStore,
		sessions: &coreaccess.SessionPool{Store: sessionStore},
		job:      domain.Job{ID: "job", URL: "https://youtube.com/watch?v=abc", UserID: 42},
	}
	if _, err := sessionRunner.ArchiveMany(t.Context(), []string{sessionRunner.job.URL}, app.Options{}); !errors.Is(err, sessionErr) {
		t.Fatalf("session store error = %v", err)
	}

	proxyErr := errors.New("proxy database unavailable")
	proxyStore := &runtimeAccessStoreFake{listProxiesErr: proxyErr}
	proxyRunner := accessArchiveRunner{
		inner: &captureAccessRunner{}, store: proxyStore,
		sessions: &coreaccess.SessionPool{Store: proxyStore},
		proxies:  &coreaccess.ProxyPool{Store: proxyStore},
		job:      domain.Job{ID: "job", URL: "https://youtube.com/watch?v=abc", UserID: 42},
	}
	if _, err := proxyRunner.ArchiveMany(t.Context(), []string{proxyRunner.job.URL}, app.Options{}); !errors.Is(err, proxyErr) {
		t.Fatalf("proxy store error = %v", err)
	}
}
