package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// memoryAccess is a WebAccessStore that can fail.
type memoryAccess struct {
	mu       sync.Mutex
	logins   map[string]domain.WebLogin
	sessions domain.WebSessions
	saveErr  error
	dropErr  error
	saves    int
}

func (m *memoryAccess) SaveLogin(_ context.Context, hash string, login domain.WebLogin) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.logins == nil {
		m.logins = make(map[string]domain.WebLogin)
	}
	m.logins[hash] = login
	return m.saveErr
}

func (m *memoryAccess) TakeLogin(_ context.Context, hash string) (domain.WebLogin, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	login, ok := m.logins[hash]
	if !ok {
		return login, domain.ErrWebLoginInvalid
	}
	delete(m.logins, hash)
	return login, nil
}

func (m *memoryAccess) DropLogins(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.logins)
	return m.saveErr
}

func (m *memoryAccess) LoadSessions(context.Context) (domain.WebSessions, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	loaded := m.sessions
	loaded.Sessions, loaded.Languages = maps.Clone(loaded.Sessions), maps.Clone(loaded.Languages)
	return loaded, nil
}

func (m *memoryAccess) SaveSessions(_ context.Context, sessions domain.WebSessions) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saves++
	if m.saveErr != nil {
		return m.saveErr
	}
	m.sessions = sessions
	return nil
}

func (m *memoryAccess) DropSessions(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dropErr == nil {
		m.sessions = domain.WebSessions{}
	}
	return m.dropErr
}

type accessClock struct{ at atomic.Int64 }

func (c *accessClock) now() time.Time           { return time.Unix(0, c.at.Load()) }
func (c *accessClock) advance(by time.Duration) { c.at.Add(int64(by)) }

func newAccess(t *testing.T) (*WebAccess, *memoryAccess, *accessClock) {
	t.Helper()
	store, clock := &memoryAccess{}, &accessClock{}
	clock.at.Store(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC).UnixNano())
	access := &WebAccess{Store: store, Now: clock.now, Role: func(id int64) (bool, bool) { return id == 1, id == 1 || id == 2 }}
	if err := access.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	return access, store, clock
}

func signIn(t *testing.T, access *WebAccess, actor Actor) SessionToken {
	t.Helper()
	token, _, err := access.IssueLink(t.Context(), actor)
	if err != nil {
		t.Fatal(err)
	}
	session, err := access.Redeem(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func TestLinkBecomesOneSession(t *testing.T) {
	t.Parallel()

	access, store, clock := newAccess(t)
	user, _ := NewActor(2, false)
	token, until, err := access.IssueLink(t.Context(), user)
	if err != nil || len(token) != 43 || !until.Equal(clock.now().Add(10*time.Minute)) {
		t.Fatalf("link = %d characters until %v, %v", len(token), until, err)
	}
	for hash := range store.logins {
		if strings.Contains(hash, token) || len(hash) != 64 {
			t.Error("the store knows the token")
		}
	}
	var winners atomic.Int32
	var group sync.WaitGroup
	for range 50 {
		group.Go(func() {
			if _, err := access.Redeem(t.Context(), token); err == nil {
				winners.Add(1)
			} else if !errors.Is(err, domain.ErrWebLoginInvalid) {
				t.Errorf("err = %v", err)
			}
		})
	}
	group.Wait()
	if winners.Load() != 1 {
		t.Errorf("%d browsers were logged in with one link", winners.Load())
	}

	expired, _, _ := access.IssueLink(t.Context(), user)
	removed, _, _ := access.IssueLink(t.Context(), Actor{userID: 9, valid: true})
	clock.advance(9 * time.Minute)
	wantErr(t, "user outside the allowlist", second(access.Redeem(t.Context(), removed)), domain.ErrWebLoginInvalid)
	clock.advance(time.Minute)
	for _, bad := range []string{expired, token, "", strings.Repeat("A", 43), strings.Repeat("*", 43), token + "A"} {
		if _, err := access.Redeem(t.Context(), bad); !errors.Is(err, domain.ErrWebLoginInvalid) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	wantErr(t, "a link for nobody", third(access.IssueLink(t.Context(), Actor{})), ErrNoActor)
}

func TestSessionLife(t *testing.T) {
	t.Parallel()

	access, _, clock := newAccess(t)
	session := signIn(t, access, LocalAdmin())
	user, err := access.Authenticate(t.Context(), session)
	if err != nil || !user.Actor.Local() || !user.Actor.Admin() || user.Sessions != 1 {
		t.Fatalf("user = %+v %v", user, err)
	}
	// A session that is used every few days still ends after 30 days.
	for range 5 {
		clock.advance(6 * 24 * time.Hour)
		_, err = access.Authenticate(t.Context(), session)
	}
	if !errors.Is(err, ErrLoggedOut) {
		t.Errorf("after 30 days: %v", err)
	}
	session = signIn(t, access, LocalAdmin())
	clock.advance(7 * 24 * time.Hour)
	wantErr(t, "after 7 idle days", second(access.Authenticate(t.Context(), session)), ErrLoggedOut)
	for _, token := range []SessionToken{"", "x", SessionToken(strings.Repeat("A", 43))} {
		wantErr(t, "unknown session", second(access.Authenticate(t.Context(), token)), ErrLoggedOut)
	}
	wantErr(t, "language of nobody", access.SetLanguage(t.Context(), Actor{}, "hu"), ErrNoActor)
	wantErr(t, "logout of nobody", access.LogoutAll(t.Context(), Actor{}), ErrNoActor)
}

func TestSessionLimits(t *testing.T) {
	t.Parallel()

	access, store, clock := newAccess(t)
	first := signIn(t, access, LocalAdmin())
	for range maxUserSessions {
		clock.advance(time.Second)
		signIn(t, access, LocalAdmin())
	}
	wantErr(t, "the oldest session is still there", second(access.Authenticate(t.Context(), first)), ErrLoggedOut)
	if count := len(store.sessions.Sessions); count != maxUserSessions {
		t.Errorf("%d sessions of one user", count)
	}
	access.Role = func(int64) (bool, bool) { return false, true }
	for id := range int64(maxSessions + 5) {
		clock.advance(time.Second)
		actor, _ := NewActor(id+10, false)
		signIn(t, access, actor)
	}
	if count := len(store.sessions.Sessions); count != maxSessions {
		t.Errorf("%d sessions in total", count)
	}
}

func TestRestartKeepsSessionsAndEndsLinks(t *testing.T) {
	t.Parallel()

	access, store, clock := newAccess(t)
	session, instance := signIn(t, access, LocalAdmin()), access.Instance()
	if err := access.SetLanguage(t.Context(), LocalAdmin(), "hu"); err != nil {
		t.Fatal(err)
	}
	unused, _, _ := access.IssueLink(t.Context(), LocalAdmin())
	next := &WebAccess{Store: store, Now: clock.now}
	if err := next.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	user, err := next.Authenticate(t.Context(), session)
	if err != nil || user.Language != "hu" || next.Instance() != instance || len(instance) != 8 {
		t.Errorf("after the restart: %+v %v, instance %q", user, err, next.Instance())
	}
	wantErr(t, "an unused link survived", second(next.Redeem(t.Context(), unused)), domain.ErrWebLoginInvalid)
	// Without a role function only the local administrator exists.
	if _, known := next.role(5); known {
		t.Error("an unknown user has a role")
	}
}

func TestWatchedSessions(t *testing.T) {
	t.Parallel()

	access, _, _ := newAccess(t)
	session := signIn(t, access, LocalAdmin())
	user, err := access.Authenticate(t.Context(), session)
	if err != nil {
		t.Fatal(err)
	}
	ended, stop := access.Watch(user.Session)
	other, stopOther := access.Watch(user.Session)
	stopOther()
	select {
	case <-ended:
		t.Fatal("the session ended")
	default:
	}
	if !access.Alive(user.Session) {
		t.Error("the session is not alive")
	}
	access.Logout(t.Context(), session)
	<-ended
	select {
	case <-other:
		t.Error("a watcher that stopped was told")
	default:
	}
	stop()
	if len(access.watcher) != 0 || access.Alive(user.Session) {
		t.Error("a watcher or the session is left")
	}
	late, _ := access.Watch(user.Session)
	<-late
	access.Logout(t.Context(), session) // a second logout changes nothing
}

func TestFailingStoreDoesNotLogAnybodyOut(t *testing.T) {
	t.Parallel()

	access, store, clock := newAccess(t)
	var reported error
	access.OnError = func(err error) { reported = err }
	session := signIn(t, access, LocalAdmin())
	token, _, _ := access.IssueLink(t.Context(), LocalAdmin())
	store.saveErr = errors.New("disk full")
	clock.advance(time.Minute)
	saves := store.saves
	if _, err := access.Authenticate(t.Context(), session); err != nil || store.saves != saves {
		t.Errorf("every request is written down: %v", err)
	}
	clock.advance(seenEvery)
	if _, err := access.Authenticate(t.Context(), session); err != nil || !errors.Is(reported, store.saveErr) {
		t.Errorf("err = %v, reported %v", err, reported)
	}
	if _, err := access.Redeem(t.Context(), token[:42]+"A"); err == nil {
		t.Error("a wrong link works")
	}
	wantErr(t, "link", third(access.IssueLink(t.Context(), LocalAdmin())), store.saveErr)
	wantErr(t, "start", access.Start(t.Context()), store.saveErr)
}

// Somebody whose cookie was stolen relies on this. A deletion that only happened
// in memory would let the thief in again after the next restart.
func TestLogoutEverywhereLasts(t *testing.T) {
	t.Parallel()

	access, store, _ := newAccess(t)
	reports := 0
	access.OnError = func(error) { reports++ }
	stolen, own := signIn(t, access, LocalAdmin()), signIn(t, access, LocalAdmin())
	other := signIn(t, access, testUser(t, 2, false))
	restarted := func(session SessionToken) error {
		t.Helper()
		again := &WebAccess{Store: store, Now: access.Now, Role: access.Role}
		if err := again.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		return second(again.Authenticate(t.Context(), session))
	}
	works := func(session SessionToken) error { return second(access.Authenticate(t.Context(), session)) }

	store.saveErr, store.dropErr = errors.New("disk full"), errors.New("read-only")
	wantErr(t, "nothing can be written", access.LogoutAll(t.Context(), LocalAdmin()), store.saveErr)
	wantErr(t, "nothing can be deleted", access.LogoutAll(t.Context(), LocalAdmin()), store.dropErr)
	wantErr(t, "own session after a failure", works(own), nil)
	wantErr(t, "stolen session after a failure", works(stolen), nil)

	store.dropErr = nil
	wantErr(t, "on a full disk", access.LogoutAll(t.Context(), LocalAdmin()), nil)
	wantEqual(t, "reports", reports, 1)
	store.saveErr = nil
	for name, session := range map[string]SessionToken{"stolen": stolen, "own": own} {
		wantErr(t, name+" session", works(session), ErrLoggedOut)
		wantErr(t, name+" session after a restart", restarted(session), ErrLoggedOut)
	}
	wantErr(t, "session of somebody else", works(other), nil)
	wantErr(t, "note", access.SetLanguage(t.Context(), LocalAdmin(), "hu"), nil)
	wantErr(t, "session of somebody else after a restart", restarted(other), nil)

	// The browser that logs out forgets its cookie in any case.
	store.saveErr, store.dropErr = errors.New("disk full"), errors.New("read-only")
	access.Logout(t.Context(), other)
	wantErr(t, "after a logout", works(other), ErrLoggedOut)
}

// The page is where the owner learns that the disk is full.
func TestLoginOnAFullDisk(t *testing.T) {
	t.Parallel()

	access, store, _ := newAccess(t)
	reports := 0
	access.OnError = func(error) { reports++ }
	token, _, err := access.IssueLink(t.Context(), LocalAdmin())
	wantErr(t, "link", err, nil)
	store.saveErr = errors.New("disk full")
	session, err := access.Redeem(t.Context(), token)
	wantErr(t, "login", err, nil)
	wantErr(t, "session", second(access.Authenticate(t.Context(), session)), nil)
	wantEqual(t, "reports", reports, 1)
	wantErr(t, "the link works once", second(access.Redeem(t.Context(), token)), domain.ErrWebLoginInvalid)
}

func TestSessionTokenHidesItself(t *testing.T) {
	t.Parallel()

	token := SessionToken("MARKER")
	if text := fmt.Sprintf("%v %s %#v %+v", token, token, token, token) + token.LogValue().String(); strings.Contains(text, "MARKER") {
		t.Errorf("token = %s", text)
	}
}
