package web

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestLoginLinksWorkOnce(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	token := f.link(userID)
	first := f.nobody().do("POST", "/api/v1/login", map[string]string{"token": token})
	if first.StatusCode != http.StatusNoContent {
		t.Fatalf("login = %d", first.StatusCode)
	}
	cookie := first.Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" || cookie.Secure ||
		cookie.MaxAge != 30*24*60*60 || cookie.Domain != "" || !strings.HasPrefix(cookie.Name, "yt2aorg_") {
		t.Errorf("cookie = %+v", cookie)
	}

	expired := f.link(userID)
	f.advance(11 * time.Minute)
	for name, bad := range map[string]string{
		"used": token, "expired": expired, "unknown": strings.Repeat("A", 43), "malformed": "../../sessions",
		"empty": "", "padding": strings.Repeat("A", 42) + "=",
	} {
		b := f.nobody()
		b.refused("POST", "/api/v1/login", map[string]string{"token": bad}, http.StatusUnauthorized, "login_link_invalid")
		if response := b.do("POST", "/api/v1/login", map[string]string{"token": bad}); len(response.Cookies()) != 0 {
			t.Errorf("%s: a failed login sets a cookie", name)
		}
	}
	for _, secret := range []string{token, expired, cookie.Value} {
		if strings.Contains(f.logs.String(), secret) {
			t.Error("a token is in the log")
		}
	}
}

func TestLoginEndsTheOldSessionOnlyAfterSuccess(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	b := f.login(userID)
	old := *b
	b.refused("POST", "/api/v1/login", map[string]string{"token": strings.Repeat("A", 43)}, http.StatusUnauthorized, "login_link_invalid")
	b.get("/api/v1/session", nil)
	b.keep(b.do("POST", "/api/v1/login", map[string]string{"token": f.link(userID)}))
	old.refused("GET", "/api/v1/session", nil, http.StatusUnauthorized, "login_required")
}

func TestWrongLinksNeverLockTheOwnerOut(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	wrong := map[string]string{"token": strings.Repeat("A", 43)}
	limited := 0
	for range 1000 {
		if f.nobody().do("POST", "/api/v1/login", wrong).StatusCode == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited < 900 {
		t.Errorf("only %d of 1000 wrong logins were limited", limited)
	}
	f.login(userID) // fails the test when it does not work
}

func TestSessionsEnd(t *testing.T) {
	t.Parallel()

	t.Run("logout", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		b, second := f.login(userID), f.login(userID)
		response := b.do("DELETE", "/api/v1/session", nil)
		if response.StatusCode != http.StatusNoContent || len(response.Cookies()) != 1 || response.Cookies()[0].MaxAge >= 0 {
			t.Fatalf("logout = %d %v", response.StatusCode, response.Cookies())
		}
		b.refused("GET", "/api/v1/session", nil, http.StatusUnauthorized, "login_required")
		second.get("/api/v1/session", nil)
	})
	t.Run("logout everywhere", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		b, second, other := f.login(userID), f.login(userID), f.login(otherID)
		b.call("DELETE", "/api/v1/sessions", nil, http.StatusNoContent, nil)
		b.refused("GET", "/api/v1/session", nil, http.StatusUnauthorized, "login_required")
		second.refused("GET", "/api/v1/session", nil, http.StatusUnauthorized, "login_required")
		other.get("/api/v1/session", nil)
	})
	t.Run("removed from the allowlist", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		b := f.login(userID)
		f.mu.Lock()
		delete(f.users, userID)
		f.mu.Unlock()
		b.refused("GET", "/api/v1/session", nil, http.StatusUnauthorized, "login_required")
	})
	t.Run("role changed", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		b := f.login(adminID)
		b.get("/api/v1/settings", nil)
		f.mu.Lock()
		f.users[adminID] = false
		f.mu.Unlock()
		b.refused("GET", "/api/v1/settings", nil, http.StatusForbidden, "admin_only")
	})
	t.Run("idle", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		b := f.login(userID)
		f.advance(6 * 24 * time.Hour)
		b.get("/api/v1/session", nil)
		f.advance(7*24*time.Hour + time.Second)
		b.refused("GET", "/api/v1/session", nil, http.StatusUnauthorized, "login_required")
	})
}

func TestSessionTellsWhatThePageNeeds(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	b := f.login(0)
	var session sessionView
	b.get("/api/v1/session", &session)
	if !session.User.Local || session.User.Role != "admin" || session.Language != nil || session.Sessions != 1 ||
		session.Limits.ChannelIntervalSeconds != 0 || len(session.Build) != 16 || *session.RetentionDays != 30 {
		t.Errorf("session = %+v", session)
	}
	b.call("PUT", "/api/v1/session/language", map[string]string{"language": "hu"}, http.StatusNoContent, nil)
	b.refused("PUT", "/api/v1/session/language", map[string]string{"language": "de"}, http.StatusBadRequest, "bad_request")
	f.login(0).get("/api/v1/session", &session)
	if session.Language == nil || *session.Language != "hu" || session.Sessions != 2 {
		t.Errorf("a new login forgot the language: %+v", session)
	}
	f.login(userID).get("/api/v1/session", &session)
	if session.User.Role != "user" || session.User.Local || session.Limits.ChannelIntervalSeconds != 300 {
		t.Errorf("user session = %+v", session)
	}
}
