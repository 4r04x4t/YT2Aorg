package wire

import (
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestPinnedProxyRejectsForeignMissingAndCoolingDownRecords(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	store := &runtimeAccessStoreFake{proxies: []domain.Proxy{
		{ID: "foreign", UserID: 2, Enabled: true},
		{ID: "cooling", UserID: 1, Enabled: true, CooldownUntil: now.Add(time.Minute)},
		{ID: "disabled", UserID: 1},
	}}
	runner := accessArchiveRunner{
		store: store, proxies: &access.ProxyPool{Store: store, Now: func() time.Time { return now }},
		job: domain.Job{UserID: 1},
	}

	for _, id := range []string{"foreign", "cooling", "disabled", "missing"} {
		t.Run(id, func(t *testing.T) {
			_, selected, err := runner.pinnedProxy(t.Context(), domain.CookieSession{ProxyID: id},
				domain.ProxyFilter{UserID: 1, Site: "youtube.com"})
			if err != nil || selected {
				t.Fatalf("selected = %v, error = %v", selected, err)
			}
		})
	}
}

func TestPinnedSessionWaitsForItsProxyInsteadOfSwitching(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	store := &runtimeAccessStoreFake{
		sessions: []domain.CookieSession{{ID: "session", UserID: 1, Site: "youtube.com", ProxyID: "pinned", Cookies: []byte("cookies")}},
		proxies: []domain.Proxy{
			{ID: "pinned", UserID: 1, Site: "youtube.com", URL: "http://pinned", Enabled: true, CooldownUntil: now.Add(time.Minute)},
			{ID: "other", UserID: 1, Site: "youtube.com", URL: "http://other", Enabled: true},
		},
	}

	inner := &captureAccessRunner{runErr: domain.ErrUnavailable}
	runner := accessArchiveRunner{
		inner: inner, store: store, sessions: &access.SessionPool{Store: store, Now: func() time.Time { return now }},
		proxies: &access.ProxyPool{Store: store, Now: func() time.Time { return now }},
		job:     domain.Job{ID: "job", UserID: 1, URL: "https://youtube.com/watch?v=abc", Options: domain.JobOptions{LastFailedProxy: "pinned"}},
	}
	_, err := runner.ArchiveMany(t.Context(), []string{runner.job.URL}, app.Options{})
	var cooldown *domain.AccessCooldown
	if !errors.Is(err, domain.ErrPinnedProxyUnavailable) || !errors.As(err, &cooldown) ||
		!cooldown.Until.Equal(now.Add(time.Minute)) || len(inner.options) != 0 {
		t.Fatalf("pinned proxy cooldown was bypassed: %v", err)
	}
	now = cooldown.Until
	_, err = runner.ArchiveMany(t.Context(), []string{runner.job.URL}, app.Options{})
	if !errors.Is(err, domain.ErrUnavailable) || len(inner.options) != 1 ||
		inner.options[0].Fetch.Proxy != "http://pinned" || string(inner.options[0].Fetch.CookieData) != "cookies" {
		t.Fatalf("session did not resume on its pinned proxy: %v", err)
	}
}

func TestPinnedSessionRequiresProxyStore(t *testing.T) {
	runner := accessArchiveRunner{job: domain.Job{UserID: 1}}
	_, _, err := runner.selectProxy(t.Context(), domain.CookieSession{ProxyID: "missing"}, &app.Options{})
	if !errors.Is(err, domain.ErrPinnedProxyUnavailable) {
		t.Fatalf("pinned session allowed without proxy store: %v", err)
	}
}

func TestPinnedSessionDoesNotWaitPastExpiry(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	store := &runtimeAccessStoreFake{
		sessions: []domain.CookieSession{{ID: "session", UserID: 1, ProxyID: "proxy", ExpiresAt: now.Add(time.Minute)}},
		proxies:  []domain.Proxy{{ID: "proxy", UserID: 1, Enabled: true, CooldownUntil: now.Add(time.Minute)}},
	}
	runner := accessArchiveRunner{
		store: store, sessions: &access.SessionPool{Store: store, Now: func() time.Time { return now }},
		proxies: &access.ProxyPool{Store: store, Now: func() time.Time { return now }},
		job:     domain.Job{ID: "job", UserID: 1, URL: "https://youtube.com/watch?v=abc"},
	}
	_, _, _, _, err := runner.selectAccess(t.Context(), &app.Options{})
	var cooldown *domain.AccessCooldown
	if !errors.Is(err, domain.ErrPinnedProxyUnavailable) || errors.As(err, &cooldown) {
		t.Fatalf("waited for a session that expires before recovery: %v", err)
	}
}

func TestPinnedSessionHonorsConcurrentProxyCooldown(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	proxy := domain.Proxy{ID: "pinned", UserID: 1, Enabled: true}
	store := &runtimeAccessStoreFake{proxies: []domain.Proxy{proxy}}
	pool := &access.ProxyPool{Store: store, Now: func() time.Time { return now }, Cooldown: time.Minute}
	if err := pool.MarkFailure(t.Context(), proxy); err != nil {
		t.Fatal(err)
	}
	store.proxies[0] = proxy
	runner := accessArchiveRunner{store: store, proxies: pool, job: domain.Job{UserID: 1}}
	_, _, err := runner.selectProxy(t.Context(), domain.CookieSession{ProxyID: "pinned"}, &app.Options{})
	var cooldown *domain.AccessCooldown
	if !errors.As(err, &cooldown) || !cooldown.Until.Equal(now.Add(time.Minute)) {
		t.Fatalf("stale pin bypassed the cooldown: %v", err)
	}
}

func TestUnavailablePinnedSessionsFailOverWithoutChangingTheirProxy(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	for _, unavailable := range []string{"cooling", "disabled", "missing"} {
		t.Run(unavailable, func(t *testing.T) {
			store := &runtimeAccessStoreFake{
				sessions: []domain.CookieSession{
					{ID: "a", UserID: 1, ProxyID: unavailable, Cookies: []byte("first")},
					{ID: "b", UserID: 1, ProxyID: "healthy", Cookies: []byte("second")},
				},
				proxies: []domain.Proxy{
					{ID: "cooling", UserID: 1, URL: "http://cooling", Enabled: true, CooldownUntil: now.Add(time.Minute)},
					{ID: "disabled", UserID: 1},
					{ID: "healthy", UserID: 1, URL: "http://healthy", Enabled: true},
				},
			}
			inner := &captureAccessRunner{runErr: domain.ErrUnavailable}
			runner := accessArchiveRunner{
				inner: inner, store: store,
				sessions: &access.SessionPool{Store: store, Now: func() time.Time { return now }},
				proxies:  &access.ProxyPool{Store: store, Now: func() time.Time { return now }},
				job:      domain.Job{ID: "job", UserID: 1, URL: "https://youtube.com/watch?v=abc"},
			}
			_, err := runner.ArchiveMany(t.Context(), []string{runner.job.URL}, app.Options{})
			if !errors.Is(err, domain.ErrUnavailable) || len(inner.options) != 1 ||
				string(inner.options[0].Fetch.CookieData) != "second" || inner.options[0].Fetch.Proxy != "http://healthy" {
				t.Fatalf("healthy pinned session was not selected: %v", err)
			}
		})
	}
}

func TestUnavailablePinnedSessionsWaitForEarliestRecovery(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	store := &runtimeAccessStoreFake{
		sessions: []domain.CookieSession{
			{ID: "a", UserID: 1, ProxyID: "p1"},
			{ID: "b", UserID: 1, ProxyID: "p2"},
			{ID: "c", UserID: 1, CooldownUntil: now.Add(30 * time.Second)},
		},
		proxies: []domain.Proxy{
			{ID: "p1", UserID: 1, Enabled: true, CooldownUntil: now.Add(2 * time.Minute)},
			{ID: "p2", UserID: 1, Enabled: true, CooldownUntil: now.Add(time.Minute)},
		},
	}
	runner := accessArchiveRunner{
		store: store, sessions: &access.SessionPool{Store: store, Now: func() time.Time { return now }},
		proxies: &access.ProxyPool{Store: store, Now: func() time.Time { return now }},
		job:     domain.Job{ID: "job", UserID: 1, URL: "https://youtube.com/watch?v=abc"},
	}
	_, _, _, _, err := runner.selectAccess(t.Context(), &app.Options{})
	var cooldown *domain.AccessCooldown
	if !errors.Is(err, domain.ErrPinnedProxyUnavailable) || !errors.As(err, &cooldown) ||
		!cooldown.Until.Equal(now.Add(30*time.Second)) {
		t.Fatalf("did not wait for earliest recovery: %v", err)
	}
}
