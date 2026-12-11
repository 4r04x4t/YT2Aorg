package sqlstore

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/secretbox"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestNewAccessSiteScopesAreNormalized(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte{4}, 32))
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.Context(), filepath.Join(t.TempDir(), "access.sqlite"), WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	proxy := domain.Proxy{ID: "proxy", Label: "proxy", Site: "WWW.MUSIC.YouTube.COM", UserID: 1, Enabled: true, URL: "http://proxy"}
	session := domain.CookieSession{ID: "session", Name: "session", Site: "YOUTU.BE", UserID: 1, Cookies: []byte("cookies")}
	if err := store.UpsertProxy(t.Context(), proxy); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertSession(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	proxies, err := store.ListProxies(t.Context(), domain.ProxyFilter{UserID: 1, Site: "youtube.com"})
	if err != nil || len(proxies) != 1 || proxies[0].Site != "youtube.com" {
		t.Fatalf("new proxy scope was not normalized: %v", err)
	}
	sessions, err := store.ListSessions(t.Context(), domain.SessionFilter{UserID: 1, Site: "youtube.com"})
	if err != nil || len(sessions) != 1 || sessions[0].Site != "youtube.com" {
		t.Fatalf("new session scope was not normalized: %v", err)
	}
	proxy.Site, session.Site = "https://youtube.com", "youtube.com:443"
	if err := store.UpsertProxy(t.Context(), proxy); err == nil {
		t.Fatal("proxy accepted an invalid site")
	}
	if err := store.UpsertSession(t.Context(), session); err == nil {
		t.Fatal("session accepted an invalid site")
	}
}

func TestAccessSiteMigrationPreservesOwnersAndEncryptedValues(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte{4}, 32))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "access.sqlite")
	store, err := Open(t.Context(), path, WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	for _, owner := range []int64{1, 2} {
		id := "one"
		if owner == 2 {
			id = "two"
		}
		if err := store.UpsertProxy(t.Context(), domain.Proxy{ID: id, Label: id, Site: "youtube.com", UserID: owner, Enabled: true, URL: "http://proxy-" + id}); err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertSession(t.Context(), domain.CookieSession{ID: id, Name: id, Site: "youtube.com", UserID: owner, ProxyID: id, Cookies: []byte("cookies-" + id)}); err != nil {
			t.Fatal(err)
		}
	}
	_, err = store.db.ExecContext(t.Context(), `
		DROP TABLE channel_backfill_state;
		DROP TABLE channel_pending_items;
		ALTER TABLE channels DROP COLUMN generation;
		ALTER TABLE channels DROP COLUMN policy_revision;
		UPDATE proxies SET site = CASE id WHEN 'one' THEN 'WWW.YouTube.COM' ELSE 'WWW.Example.org' END;
		UPDATE cookie_sessions SET site = CASE id WHEN 'one' THEN 'YOUTU.BE' ELSE 'YouTube.com.evil.test' END;
		PRAGMA user_version = 8;`)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(t.Context(), path, WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	assertMigratedSiteScopes(t, store)
}

func assertMigratedSiteScopes(t *testing.T, store *Store) {
	t.Helper()
	proxies, err := store.ListProxies(t.Context(), domain.ProxyFilter{UserID: 1, Site: "youtube.com"})
	if err != nil || len(proxies) != 1 || proxies[0].ID != "one" || proxies[0].URL != "http://proxy-one" {
		t.Fatalf("migrated proxy mismatch: %v", err)
	}
	sessions, err := store.ListSessions(t.Context(), domain.SessionFilter{UserID: 1, Site: "youtube.com"})
	if err != nil || len(sessions) != 1 || sessions[0].ID != "one" || sessions[0].ProxyID != "one" ||
		string(sessions[0].Cookies) != "cookies-one" {
		t.Fatalf("migrated session mismatch: %v", err)
	}
	assertMigratedOtherScopes(t, store)
}

func assertMigratedOtherScopes(t *testing.T, store *Store) {
	t.Helper()
	proxies, err := store.ListProxies(t.Context(), domain.ProxyFilter{UserID: 2, Site: "example.org"})
	if err != nil || len(proxies) != 1 || proxies[0].ID != "two" {
		t.Fatalf("non-YouTube proxy scope mismatch: %v", err)
	}
	sessions, err := store.ListSessions(t.Context(), domain.SessionFilter{UserID: 2, Site: "youtube.com"})
	if err != nil || len(sessions) != 0 {
		t.Fatalf("similar domain matched YouTube scope: %v", err)
	}
	sessions, err = store.ListSessions(t.Context(), domain.SessionFilter{UserID: 2, Site: "youtube.com.evil.test"})
	if err != nil || len(sessions) != 1 || sessions[0].ID != "two" {
		t.Fatalf("similar domain scope was not preserved: %v", err)
	}
}

func TestSessionCooldownSurvivesReopening(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	box, err := secretbox.New(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "access.sqlite")
	store, err := Open(t.Context(), path, WithSecretBox(box), WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	session := domain.CookieSession{ID: "session", Name: "session", Site: "youtube.com", UserID: 1, Cookies: []byte("cookies")}
	if err := store.UpsertSession(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSessionHealth(t.Context(), session.ID, 2, now.Add(time.Minute)); !errors.Is(err, domain.ErrAccessNotFound) {
		t.Fatalf("other owner changed session health: %v", err)
	}
	pool := access.SessionPool{Store: store, Now: func() time.Time { return now }, Cooldown: time.Minute}
	if err := pool.MarkFailure(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(t.Context(), path, WithSecretBox(box), WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	pool = access.SessionPool{Store: store, Now: func() time.Time { return now }}
	filter := domain.SessionFilter{UserID: 1, Site: session.Site}
	if _, err := pool.Select(t.Context(), filter, access.SessionRequirements{}, "other-job"); !errors.Is(err, access.ErrNoHealthySession) {
		t.Fatalf("cooling session was selected after restart: %v", err)
	}
	now = now.Add(time.Minute)
	got, err := pool.Select(t.Context(), filter, access.SessionRequirements{}, "other-job")
	if err != nil || got.ID != session.ID || !bytes.Equal(got.Cookies, session.Cookies) {
		t.Fatalf("session did not recover after cooldown: %v", err)
	}
}

func TestLocalAccessRecordsAreIsolatedFromTelegramUserOne(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte{6}, 32))
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.Context(), filepath.Join(t.TempDir(), "access.sqlite"), WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, owner := range []int64{domain.LocalAccessOwner, 1} {
		id := "local"
		if owner == 1 {
			id = "telegram"
		}
		if err := store.UpsertProxy(t.Context(), domain.Proxy{ID: id, Label: id, URL: "http://example.test", UserID: owner, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertSession(t.Context(), domain.CookieSession{ID: id, Name: id, Site: "youtube.com", UserID: owner, Cookies: []byte(id)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, owner := range []int64{domain.LocalAccessOwner, 1} {
		assertAccessOwnerIsolation(t, store, owner)
	}
}

func assertAccessOwnerIsolation(t *testing.T, store *Store, owner int64) {
	t.Helper()
	want := "local"
	other := "telegram"
	if owner == 1 {
		want, other = other, want
	}
	proxies, err := store.ListProxies(t.Context(), domain.ProxyFilter{UserID: owner})
	if err != nil || len(proxies) != 1 || proxies[0].ID != want {
		t.Fatalf("owner %d proxies = %+v, %v", owner, proxies, err)
	}
	sessions, err := store.ListSessions(t.Context(), domain.SessionFilter{UserID: owner})
	if err != nil || len(sessions) != 1 || sessions[0].ID != want {
		t.Fatalf("owner %d sessions = %+v, %v", owner, sessions, err)
	}
	if !errors.Is(store.DeleteProxy(t.Context(), other, owner), domain.ErrAccessNotFound) ||
		!errors.Is(store.DeleteSession(t.Context(), other, owner), domain.ErrAccessNotFound) {
		t.Fatalf("owner %d deleted another owner's credentials", owner)
	}
	if err := store.SetProxyHealth(t.Context(), want, owner, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationQuarantinesAmbiguousOwnerOneRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.sqlite")
	box, err := secretbox.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.Context(), path, WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProxy(t.Context(), domain.Proxy{ID: "legacy", Label: "legacy", URL: "http://example.test", UserID: 1}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertSession(t.Context(), domain.CookieSession{ID: "legacy", Name: "legacy", Site: "youtube.com", UserID: 1, Cookies: []byte("secret")}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `DROP TABLE channel_backfill_state; DROP TABLE channel_pending_items; ALTER TABLE channels DROP COLUMN generation; ALTER TABLE channels DROP COLUMN policy_revision; ALTER TABLE cookie_sessions DROP COLUMN cooldown_until; PRAGMA user_version = 6`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(t.Context(), path, WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	assertQuarantinedAccess(t, store)
	assertRecoverLegacyAccess(t, store)
}

func assertQuarantinedAccess(t *testing.T, store *Store) {
	t.Helper()
	for _, owner := range []int64{domain.LocalAccessOwner, 1, 0} {
		proxies, err := store.ListProxies(t.Context(), domain.ProxyFilter{UserID: owner})
		if err != nil || len(proxies) != 0 {
			t.Fatalf("owner %d sees ambiguous proxies: %d, %v", owner, len(proxies), err)
		}
		sessions, err := store.ListSessions(t.Context(), domain.SessionFilter{UserID: owner})
		if err != nil || len(sessions) != 0 {
			t.Fatalf("owner %d sees ambiguous sessions: %d, %v", owner, len(sessions), err)
		}
	}
	proxies, err := store.ListProxies(t.Context(), domain.ProxyFilter{UserID: domain.LegacyAccessOwner})
	if err != nil || len(proxies) != 1 || proxies[0].URL != "http://example.test" {
		t.Fatalf("quarantined proxy not preserved: %v", err)
	}
	sessions, err := store.ListSessions(t.Context(), domain.SessionFilter{UserID: domain.LegacyAccessOwner})
	if err != nil || len(sessions) != 1 || string(sessions[0].Cookies) != "secret" {
		t.Fatalf("quarantined session not preserved: %v", err)
	}
}

func assertRecoverLegacyAccess(t *testing.T, store *Store) {
	t.Helper()
	if err := store.RecoverLegacyAccess(t.Context(), "proxy", "legacy", domain.LocalAccessOwner); err != nil {
		t.Fatal(err)
	}
	if err := store.RecoverLegacyAccess(t.Context(), "session", "legacy", 1); err != nil {
		t.Fatal(err)
	}
	if err := store.RecoverLegacyAccess(t.Context(), "proxy", "legacy", 1); !errors.Is(err, domain.ErrAccessNotFound) {
		t.Fatalf("claimed proxy was reassigned: %v", err)
	}
	if err := store.RecoverLegacyAccess(t.Context(), "session", "legacy", 42); err == nil {
		t.Fatal("allowed recovery to a user who could not own the original record")
	}
	proxies, err := store.ListProxies(t.Context(), domain.ProxyFilter{UserID: domain.LocalAccessOwner})
	if err != nil || len(proxies) != 1 {
		t.Fatalf("recovered proxy unavailable: %v", err)
	}
	sessions, err := store.ListSessions(t.Context(), domain.SessionFilter{UserID: 1})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("recovered session unavailable: %v", err)
	}
}

func TestAccessSecretsAreEncryptedAndOwned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.sqlite")
	box, err := secretbox.New(bytes.Repeat([]byte{4}, 32))
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.Context(), path, WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	proxyURL := "socks5://owner:never-store-this@proxy.example:1080"
	cookies := []byte("# Netscape HTTP Cookie File\n.example.test\tTRUE\t/\tTRUE\t2000000000\tSID\tcookie-secret-marker\n")
	proxy := domain.Proxy{
		ID: "proxy-one", Label: "home", URL: proxyURL, Site: "youtube.com", UserID: 42, Enabled: true,
	}
	session := domain.CookieSession{
		ID: "session-one", Name: "personal", Site: "youtube.com", UserID: 42, Cookies: cookies,
		AgeVerified: true, ProxyID: proxy.ID,
	}
	if err := store.UpsertProxy(t.Context(), proxy); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertSession(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	gotProxy, err := store.GetProxy(t.Context(), proxy.ID)
	if err != nil || gotProxy.URL != proxyURL {
		t.Fatalf("proxy = %+v, %v", gotProxy, err)
	}
	gotSession, err := store.GetSession(t.Context(), session.ID)
	if err != nil || !bytes.Equal(gotSession.Cookies, cookies) || !gotSession.AgeVerified {
		t.Fatalf("session = %+v, %v", gotSession, err)
	}
	visible, err := store.ListProxies(t.Context(), domain.ProxyFilter{UserID: 42})
	if err != nil || len(visible) != 1 {
		t.Fatalf("proxy list = %d, %v", len(visible), err)
	}
	if err := store.DeleteProxy(t.Context(), proxy.ID, 99); err == nil {
		t.Fatal("proxy was deleted by another user")
	}
	if err := store.DeleteSession(t.Context(), session.ID, 99); err == nil {
		t.Fatal("session was deleted by another user")
	}
	assertAccessDatabaseHasNoPlaintext(t, store, path)
}

func assertAccessDatabaseHasNoPlaintext(t *testing.T, store *Store, path string) {
	t.Helper()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- path is created within t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	for _, plaintext := range [][]byte{
		[]byte("never-store-this"), []byte("owner:never-store-this"),
		[]byte("cookie-secret-marker"), []byte("SID"),
	} {
		if bytes.Contains(raw, plaintext) {
			t.Errorf("database contains plaintext secret %q", plaintext)
		}
	}
}

func TestAccessStoreRequiresSecretBox(t *testing.T) {
	store, err := Open(t.Context(), filepath.Join(t.TempDir(), "access.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	err = store.UpsertProxy(t.Context(), domain.Proxy{ID: "proxy", URL: "http://secret@proxy"})
	if err == nil {
		t.Fatal("proxy was persisted without an encryption box")
	}
}

func TestEmptyAccessListsDoNotRequireEncryptionKey(t *testing.T) {
	store, err := Open(t.Context(), filepath.Join(t.TempDir(), "jobs.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sessions, err := store.ListSessions(t.Context(), domain.SessionFilter{UserID: 42})
	if err != nil || len(sessions) != 0 {
		t.Fatalf("empty session list: %d, %v", len(sessions), err)
	}
	proxies, err := store.ListProxies(t.Context(), domain.ProxyFilter{UserID: 42})
	if err != nil || len(proxies) != 0 {
		t.Fatalf("empty proxy list: %d, %v", len(proxies), err)
	}
}

func TestAccessListsStillRequireKeyForStoredSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.sqlite")
	box, err := secretbox.New(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.Context(), path, WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertProxy(t.Context(), domain.Proxy{ID: "p", Label: "p", UserID: 42, URL: "http://example.test"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertSession(t.Context(), domain.CookieSession{
		ID: "s", Name: "s", Site: "youtube.com", UserID: 42, Cookies: []byte("secret"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.ListSessions(t.Context(), domain.SessionFilter{UserID: 42}); err == nil {
		t.Fatal("listed encrypted sessions without a key")
	}
	if _, err := store.ListProxies(t.Context(), domain.ProxyFilter{UserID: 42}); err == nil {
		t.Fatal("listed encrypted proxies without a key")
	}
}

func TestAccessStoreFiltersAndNotFound(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte{5}, 32))
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.Context(), filepath.Join(t.TempDir(), "access.sqlite"), WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now().UTC()
	for _, proxy := range []domain.Proxy{
		{ID: "one", Label: "one", URL: "http://one.example", Site: "youtube.com", UserID: 1, CreatedAt: now},
		{ID: "two", Label: "two", URL: "http://two.example", Site: "twitch.tv", UserID: 2, CreatedAt: now},
	} {
		if err := store.UpsertProxy(t.Context(), proxy); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.ListProxies(t.Context(), domain.ProxyFilter{UserID: 1, Site: "youtube.com"})
	if err != nil || len(got) != 1 || got[0].ID != "one" {
		t.Fatalf("filtered proxies = %+v, %v", got, err)
	}
	if err := store.DeleteProxy(t.Context(), "one", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetProxy(t.Context(), "one"); err == nil {
		t.Fatal("deleted proxy still exists")
	}
	if err := store.DeleteProxy(t.Context(), "missing", 1); err == nil {
		t.Fatal("deleting a missing proxy succeeded")
	}
	if err := store.DeleteSession(t.Context(), "missing", 1); err == nil {
		t.Fatal("deleting a missing session succeeded")
	}
}

func TestAccessStoreSessionFiltersAndProxyHealth(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.Context(), filepath.Join(t.TempDir(), "access.sqlite"), WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	proxy := domain.Proxy{ID: "proxy", Label: "test", URL: "https://proxy.example", UserID: 8, Enabled: true}
	assertProxyHealthTracked(t, store, proxy, now)
	session := domain.CookieSession{
		ID: "session", Name: "primary", Site: "youtube.com", ChannelID: "channel",
		UserID: 8, Cookies: []byte("cookie"), AgeVerified: true, Member: true,
		ExpiresAt: now.Add(time.Hour),
	}
	if err := store.UpsertSession(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	sessions, err := store.ListSessions(t.Context(), domain.SessionFilter{UserID: 8, Site: "youtube.com"})
	if err != nil || len(sessions) != 1 || sessions[0].Name != session.Name || !sessions[0].Member {
		t.Fatalf("filtered sessions = %+v, %v", sessions, err)
	}
	sessions, err = store.ListSessions(t.Context(), domain.SessionFilter{UserID: 9})
	if err != nil || len(sessions) != 0 {
		t.Fatalf("other user's sessions = %+v, %v", sessions, err)
	}
	assertSessionCannotBeTakenByOtherUser(t, store, session)
}

func TestSessionFilterIncludesGlobalAndMatchingChannel(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.Context(), filepath.Join(t.TempDir(), "access.sqlite"), WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, channel := range []string{"", "matching", "other"} {
		session := domain.CookieSession{
			ID: "id-" + channel, Name: "session", Site: "youtube.com", ChannelID: channel,
			UserID: 42, Cookies: []byte("cookie"),
		}
		if err := store.UpsertSession(t.Context(), session); err != nil {
			t.Fatal(err)
		}
	}
	sessions, err := store.ListSessions(t.Context(), domain.SessionFilter{
		UserID: 42, Site: "youtube.com", ChannelID: "matching",
	})
	if err != nil || len(sessions) != 2 {
		t.Fatalf("channel session count = %d, want 2; error = %v", len(sessions), err)
	}
	for _, session := range sessions {
		if session.ChannelID != "" && session.ChannelID != "matching" {
			t.Fatal("session for another channel was selected")
		}
	}
}

func assertProxyHealthTracked(t *testing.T, store *Store, proxy domain.Proxy, now time.Time) {
	t.Helper()
	if err := store.UpsertProxy(t.Context(), proxy); err != nil {
		t.Fatal(err)
	}
	if err := store.SetProxyHealth(t.Context(), proxy.ID, proxy.UserID, now); err != nil {
		t.Fatal(err)
	}
	gotProxy, err := store.GetProxy(t.Context(), proxy.ID)
	if err != nil || gotProxy.Failures != 1 || !gotProxy.CooldownUntil.Equal(now) {
		t.Fatalf("proxy health = %+v, %v", gotProxy, err)
	}
	if err := store.SetProxyHealth(t.Context(), "missing", proxy.UserID, now); err == nil {
		t.Fatal("health update for missing proxy succeeded")
	}
}

func assertSessionCannotBeTakenByOtherUser(t *testing.T, store *Store, session domain.CookieSession) {
	t.Helper()
	if err := store.UpsertSession(t.Context(), domain.CookieSession{
		ID: session.ID, Name: "stolen", Site: session.Site, UserID: 9, Cookies: []byte("other"),
	}); err == nil {
		t.Fatal("session was replaced by another user")
	}
}

func TestAccessStoreValidatesInputsAndEncryptionForReads(t *testing.T) {
	store, err := Open(t.Context(), filepath.Join(t.TempDir(), "access.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.GetProxy(t.Context(), "proxy"); err == nil {
		t.Fatal("GetProxy succeeded without a secret box")
	}
	if _, err := store.GetSession(t.Context(), "session"); err == nil {
		t.Fatal("GetSession succeeded without a secret box")
	}
	if err := store.UpsertSession(t.Context(), domain.CookieSession{ID: "invalid"}); err == nil {
		t.Fatal("invalid session was accepted")
	}
	if err := store.SetProxyHealth(t.Context(), "", 1, time.Now()); err == nil {
		t.Fatal("invalid proxy health update was accepted")
	}
}
