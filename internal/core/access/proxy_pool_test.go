package access

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type proxyStoreFake struct {
	proxies []domain.Proxy
	updated domain.Proxy
}

type staleProxyStore struct {
	proxy   domain.Proxy
	started chan struct{}
	release chan struct{}
}

func (s *staleProxyStore) ListProxies(ctx context.Context, _ domain.ProxyFilter) ([]domain.Proxy, error) {
	close(s.started)
	select {
	case <-s.release:
		return []domain.Proxy{s.proxy}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *staleProxyStore) SetProxyHealth(context.Context, string, int64, time.Time) error {
	return nil
}

func TestProxyPoolRejectsStaleListAfterHealthUpdate(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	proxy := domain.Proxy{ID: "a", UserID: 1, Enabled: true}
	store := &staleProxyStore{proxy: proxy, started: make(chan struct{}), release: make(chan struct{})}
	pool := ProxyPool{Store: store, Now: func() time.Time { return now }, Cooldown: time.Minute}
	result := make(chan error, 1)
	go func() {
		_, err := pool.Select(t.Context(), domain.ProxyFilter{UserID: 1}, "job")
		result <- err
	}()
	<-store.started
	if err := pool.MarkFailure(t.Context(), proxy); err != nil {
		close(store.release)
		t.Fatal(err)
	}
	close(store.release)
	if err := <-result; !errors.Is(err, ErrNoHealthyProxy) {
		t.Fatalf("stale proxy was selected: %v", err)
	}
	if until := pool.EffectiveCooldown(proxy); !until.Equal(now.Add(time.Minute)) {
		t.Fatalf("effective cooldown = %v", until)
	}
}

func (s *proxyStoreFake) ListProxies(_ context.Context, _ domain.ProxyFilter) ([]domain.Proxy, error) {
	return append([]domain.Proxy(nil), s.proxies...), nil
}

func (s *proxyStoreFake) SetProxyHealth(_ context.Context, id string, userID int64, until time.Time) error {
	for i := range s.proxies {
		if s.proxies[i].ID == id && s.proxies[i].UserID == userID {
			s.proxies[i].Failures++
			s.proxies[i].CooldownUntil = until
			s.updated = s.proxies[i]
			return nil
		}
	}
	return domain.ErrAccessNotFound
}

func TestProxyPoolRoundRobinAndStickySelection(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &proxyStoreFake{proxies: []domain.Proxy{
		{ID: "b", UserID: 1, Enabled: true},
		{ID: "a", UserID: 1, Enabled: true},
	}}
	pool := ProxyPool{Store: store, Now: func() time.Time { return now }}

	first, err := pool.Select(t.Context(), domain.ProxyFilter{UserID: 1}, "job-1")
	if err != nil {
		t.Fatal(err)
	}
	sticky, err := pool.Select(t.Context(), domain.ProxyFilter{UserID: 1}, "job-1")
	if err != nil || sticky.ID != first.ID {
		t.Fatalf("sticky proxy = %q, want %q; error = %v", sticky.ID, first.ID, err)
	}
	second, err := pool.Select(t.Context(), domain.ProxyFilter{UserID: 1}, "job-2")
	if err != nil || second.ID == first.ID {
		t.Fatalf("next proxy = %q, previous = %q; error = %v", second.ID, first.ID, err)
	}
}

func TestProxyPoolFailsOverDuringCooldown(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &proxyStoreFake{proxies: []domain.Proxy{
		{ID: "a", UserID: 1, Enabled: true},
		{ID: "b", UserID: 1, Enabled: true},
	}}
	pool := ProxyPool{
		Store: store, Now: func() time.Time { return now }, Cooldown: time.Minute,
	}
	first, err := pool.Select(t.Context(), domain.ProxyFilter{UserID: 1}, "job-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.MarkFailure(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	next, err := pool.Select(t.Context(), domain.ProxyFilter{UserID: 1}, "job-1")
	if err != nil || next.ID == first.ID {
		t.Fatalf("failover proxy = %q, failed = %q; error = %v", next.ID, first.ID, err)
	}
	if store.updated.Failures != 1 || !store.updated.CooldownUntil.Equal(now.Add(time.Minute)) {
		t.Fatalf("health update = %+v", store.updated)
	}
	now = now.Add(2 * time.Minute)
	recovered, err := pool.Select(t.Context(), domain.ProxyFilter{UserID: 1}, "job-2")
	if err != nil || recovered.ID != first.ID {
		t.Fatalf("recovered proxy = %q, want %q; error = %v", recovered.ID, first.ID, err)
	}
}

func TestProxyPoolAvoidsFailedStickyProxyAfterCooldown(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	pool := ProxyPool{Store: &proxyStoreFake{proxies: []domain.Proxy{
		{ID: "a", UserID: 1, Enabled: true}, {ID: "b", UserID: 1, Enabled: true},
	}}, Now: func() time.Time { return now }, Cooldown: time.Minute}
	filter := domain.ProxyFilter{UserID: 1}
	first, err := pool.Select(t.Context(), filter, "job")
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.MarkFailure(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	next, err := pool.Select(t.Context(), filter, "job")
	if err != nil || next.ID == first.ID {
		t.Fatalf("retry selected proxy %q after failure %q: %v", next.ID, first.ID, err)
	}
}

func TestProxyPoolRequiresHealthyProxy(t *testing.T) {
	store := &proxyStoreFake{proxies: []domain.Proxy{{ID: "off", UserID: 1}}}
	pool := ProxyPool{Store: store}
	if _, err := pool.Select(t.Context(), domain.ProxyFilter{UserID: 1}, "job"); !errors.Is(err, ErrNoHealthyProxy) {
		t.Fatalf("Select error = %v, want ErrNoHealthyProxy", err)
	}
}

func TestProxyPoolRejectsUnownedAccess(t *testing.T) {
	pool := ProxyPool{Store: &proxyStoreFake{proxies: []domain.Proxy{
		{ID: "foreign", UserID: 2, Enabled: true},
	}}}
	if _, err := pool.Select(t.Context(), domain.ProxyFilter{UserID: 1}, "job"); !errors.Is(err, ErrNoHealthyProxy) {
		t.Fatalf("foreign proxy selection error = %v", err)
	}
	if _, err := pool.Select(t.Context(), domain.ProxyFilter{}, "job"); err == nil {
		t.Fatal("proxy selection without an owner succeeded")
	}
}

func TestProxyPoolRetriesOnlyHealthyChoice(t *testing.T) {
	pool := ProxyPool{Store: &proxyStoreFake{proxies: []domain.Proxy{{ID: "only", UserID: 1, Enabled: true}}}}
	proxy, err := pool.SelectAvoid(t.Context(), domain.ProxyFilter{UserID: 1}, "job", "only")
	if err != nil || proxy.ID != "only" {
		t.Fatalf("single-proxy retry = %q, %v", proxy.ID, err)
	}
}

func TestProxyPoolAvoidsPreviouslySelectedProxy(t *testing.T) {
	pool := ProxyPool{Store: &proxyStoreFake{proxies: []domain.Proxy{
		{ID: "a", UserID: 1, Enabled: true}, {ID: "b", UserID: 1, Enabled: true},
	}}}
	filter := domain.ProxyFilter{UserID: 1}
	first, err := pool.Select(t.Context(), filter, "job")
	if err != nil {
		t.Fatal(err)
	}
	next, err := pool.SelectAvoid(t.Context(), filter, "job", first.ID)
	if err != nil || next.ID == first.ID {
		t.Fatalf("avoided proxy = %q, original %q, error %v", next.ID, first.ID, err)
	}
}

func TestFailedPinnedProxyIsAvoidedUntilAlternateIsSelected(t *testing.T) {
	store := &proxyStoreFake{proxies: []domain.Proxy{
		{ID: "a", UserID: 1, Enabled: true}, {ID: "b", UserID: 1, Enabled: true},
	}}
	pool := ProxyPool{Store: store}
	filter := domain.ProxyFilter{UserID: 1}
	if !pool.TryPin(filter, "job", "a") {
		t.Fatal("initial pin rejected")
	}
	if err := pool.MarkFailure(t.Context(), store.proxies[0]); err != nil {
		t.Fatal(err)
	}
	if pool.TryPin(filter, "job", "a") {
		t.Fatal("failed pin was reused")
	}
	alternate, err := pool.Select(t.Context(), filter, "job")
	if err != nil || alternate.ID != "b" {
		t.Fatalf("alternate proxy = %q, error = %v", alternate.ID, err)
	}
	if !pool.TryPin(filter, "", "a") {
		t.Fatal("untracked preview pin rejected")
	}
}

func TestProxyPoolDoesNotUseAnotherSiteOrChannel(t *testing.T) {
	store := &proxyStoreFake{proxies: []domain.Proxy{
		{ID: "site", UserID: 1, Site: "example.org", Enabled: true},
		{ID: "channel", UserID: 1, ChannelID: "channel-a", Enabled: true},
	}}
	pool := ProxyPool{Store: store}
	if _, err := pool.Select(t.Context(), domain.ProxyFilter{UserID: 1, Site: "youtube.com"}, "job"); !errors.Is(err, ErrNoHealthyProxy) {
		t.Fatalf("Select error = %v, want ErrNoHealthyProxy", err)
	}
}
