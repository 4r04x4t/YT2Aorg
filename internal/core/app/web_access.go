package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	defaultLoginTTL   = 10 * time.Minute
	defaultSessionTTL = 30 * 24 * time.Hour
	// sessionIdle ends a session that nobody used.
	sessionIdle = 7 * 24 * time.Hour
	// seenEvery limits how often the use of a session is written down.
	seenEvery = 10 * time.Minute
	// maxUserSessions and maxSessions bound the logged-in browsers; the ones that
	// were not used for the longest time go first.
	maxUserSessions = 10
	maxSessions     = 100
	// tokenBytes is the length of a login or session token before encoding.
	tokenBytes = 32
)

// ErrLoggedOut reports a session that does not exist or has ended.
var ErrLoggedOut = errors.New("nobody is logged in with this session")

// SessionToken is the secret in the cookie of a logged-in browser. It prints as
// "****".
type SessionToken string

// String hides the token.
func (SessionToken) String() string { return "****" }

// GoString hides the token.
func (SessionToken) GoString() string { return "****" }

// LogValue hides the token.
func (SessionToken) LogValue() slog.Value { return slog.StringValue("****") }

// WebUser is who a session belongs to, with the role of this moment.
type WebUser struct {
	Actor Actor
	// Session identifies the session; it is no secret.
	Session string
	// Language is empty until the user chose one.
	Language  string
	ExpiresAt time.Time
	// Sessions counts the logged-in browsers of this user.
	Sessions int
}

// WebAccess lets people into the web interface: it issues login links that work
// once, turns them into sessions and ends these.
type WebAccess struct {
	Store ports.WebAccessStore
	// Role returns whether a configured user is an administrator; known is false
	// when the user is not, or no longer, in the allowlist.
	Role                 func(userID int64) (admin, known bool)
	LoginTTL, SessionTTL time.Duration
	Now                  func() time.Time
	// OnError is told about a session list that could not be saved.
	OnError func(error)

	mu      sync.Mutex
	state   domain.WebSessions
	watcher map[string]map[chan struct{}]bool
}

// Start loads the sessions of earlier runs and ends all links that were not
// used: while the server was down, somebody else may have listened on its port.
func (w *WebAccess) Start(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.Store.DropLogins(ctx); err != nil {
		return fmt.Errorf("end old login links: %w", err)
	}
	state, err := w.Store.LoadSessions(ctx)
	if err != nil {
		return fmt.Errorf("load web sessions: %w", err)
	}
	if state.Sessions == nil {
		state.Sessions = make(map[string]domain.WebSession)
	}
	if state.Languages == nil {
		state.Languages = make(map[int64]string)
	}
	w.state = state
	if state.Instance != "" {
		return nil
	}
	if w.state.Instance, err = randomToken(4); err != nil {
		return err
	}
	return w.saveLocked(ctx)
}

// Instance names this installation, see domain.WebSessions.
func (w *WebAccess) Instance() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state.Instance
}

// SessionLife is how long a login lasts at most.
func (w *WebAccess) SessionLife() time.Duration { return positiveOr(w.SessionTTL, defaultSessionTTL) }

// IssueLink creates the secret part of a login link for actor.
func (w *WebAccess) IssueLink(ctx context.Context, actor Actor) (token string, until time.Time, err error) {
	if err := actor.check(); err != nil {
		return "", time.Time{}, err
	}
	token, err = secretToken()
	if err != nil {
		return "", time.Time{}, err
	}
	now := w.now()
	until = now.Add(positiveOr(w.LoginTTL, defaultLoginTTL))
	login := domain.WebLogin{UserID: actor.UserID(), CreatedAt: now, ExpiresAt: until}
	if err := w.Store.SaveLogin(ctx, tokenHash(token), login); err != nil {
		return "", time.Time{}, fmt.Errorf("save the login link: %w", err)
	}
	return token, until, nil
}

// Redeem turns a login link into a session. A link works once; every other one
// gives domain.ErrWebLoginInvalid. After any other error the link still works.
func (w *WebAccess) Redeem(ctx context.Context, token string) (SessionToken, error) {
	if !validToken(token) {
		return "", domain.ErrWebLoginInvalid
	}
	session, err := secretToken()
	if err != nil {
		return "", err
	}
	login, err := w.Store.TakeLogin(ctx, tokenHash(token))
	if err != nil {
		return "", err
	}
	now := w.now()
	if _, known := w.role(login.UserID); !known || !now.Before(login.ExpiresAt) {
		return "", domain.ErrWebLoginInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pruneLocked(now)
	w.makeRoomLocked(login.UserID)
	w.state.Sessions[tokenHash(session)] = domain.WebSession{
		UserID: login.UserID, CreatedAt: now, LastSeen: now, ExpiresAt: now.Add(w.SessionLife()),
	}
	// A full disk is what somebody wants to log in for. Without the note, the
	// login only ends with the server.
	w.noteLocked(ctx)
	return SessionToken(session), nil
}

// Authenticate returns who a session belongs to. The role is the one of now, so
// a user who was removed from the allowlist is out at once.
func (w *WebAccess) Authenticate(ctx context.Context, token SessionToken) (WebUser, error) {
	if !validToken(string(token)) {
		return WebUser{}, ErrLoggedOut
	}
	id, now := tokenHash(string(token)), w.now()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pruneLocked(now)
	session, ok := w.state.Sessions[id]
	if !ok {
		return WebUser{}, ErrLoggedOut
	}
	admin, _ := w.role(session.UserID)
	actor := LocalAdmin()
	if session.UserID != 0 {
		var err error
		if actor, err = NewActor(session.UserID, admin); err != nil {
			return WebUser{}, ErrLoggedOut
		}
	}
	if now.Sub(session.LastSeen) >= seenEvery {
		session.LastSeen = now
		w.state.Sessions[id] = session
		// The request goes on without the note; a login must not depend on it.
		w.noteLocked(ctx)
	}
	return WebUser{
		Actor: actor, Session: id, Language: w.state.Languages[session.UserID],
		ExpiresAt: session.ExpiresAt, Sessions: w.countLocked(session.UserID),
	}, nil
}

// SetLanguage remembers the language of a user.
func (w *WebAccess) SetLanguage(ctx context.Context, actor Actor, language string) error {
	if err := actor.check(); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.state.Languages[actor.UserID()] = language
	return w.saveLocked(ctx)
}

// Logout ends one session. The browser forgets its cookie, so this also counts
// when it cannot be saved.
func (w *WebAccess) Logout(ctx context.Context, token SessionToken) {
	w.mu.Lock()
	defer w.mu.Unlock()
	id := tokenHash(string(token))
	if _, ok := w.state.Sessions[id]; !ok {
		return
	}
	if err := w.endForGoodLocked(ctx, func(session string, _ domain.WebSession) bool { return session == id }); err != nil {
		w.endLocked(id)
		w.report(err)
	}
}

// LogoutAll ends every session of a user. After an error none has ended.
func (w *WebAccess) LogoutAll(ctx context.Context, actor Actor) error {
	if err := actor.check(); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.endForGoodLocked(ctx, func(_ string, session domain.WebSession) bool {
		return session.UserID == actor.UserID()
	})
}

// endForGoodLocked ends the sessions that match and makes sure that they do not
// come back with the next start of the server. Whoever ends all logins after a
// theft must be able to rely on it, so without a lasting result nothing changes.
func (w *WebAccess) endForGoodLocked(ctx context.Context, match func(id string, session domain.WebSession) bool) error {
	left := w.state
	left.Sessions = maps.Clone(w.state.Sessions)
	maps.DeleteFunc(left.Sessions, match)
	if err := w.save(ctx, left); err != nil {
		// Deleting works on a full disk, too. The others only have to log in again
		// if the server stops before the next note.
		if dropErr := w.Store.DropSessions(ctx); dropErr != nil {
			return errors.Join(err, fmt.Errorf("delete web sessions: %w", dropErr))
		}
		w.report(err)
	}
	for id := range w.state.Sessions {
		if _, stays := left.Sessions[id]; !stays {
			w.endLocked(id)
		}
	}
	return nil
}

// Watch returns a channel that closes when the session ends. stop must be
// called when nobody listens any more.
func (w *WebAccess) Watch(session string) (ended <-chan struct{}, stop func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	channel := make(chan struct{})
	if _, ok := w.state.Sessions[session]; !ok {
		close(channel)
		return channel, func() {}
	}
	if w.watcher == nil {
		w.watcher = make(map[string]map[chan struct{}]bool)
	}
	if w.watcher[session] == nil {
		w.watcher[session] = make(map[chan struct{}]bool)
	}
	w.watcher[session][channel] = true
	return channel, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.watcher[session], channel)
		if len(w.watcher[session]) == 0 {
			delete(w.watcher, session)
		}
	}
}

// Alive reports whether a session still exists, without counting as its use.
func (w *WebAccess) Alive(session string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pruneLocked(w.now())
	_, ok := w.state.Sessions[session]
	return ok
}

func (w *WebAccess) endLocked(id string) {
	delete(w.state.Sessions, id)
	for channel := range w.watcher[id] {
		close(channel)
	}
	delete(w.watcher, id)
}

func (w *WebAccess) pruneLocked(now time.Time) {
	for id, session := range w.state.Sessions {
		_, known := w.role(session.UserID)
		if !known || !now.Before(session.ExpiresAt) || !now.Before(session.LastSeen.Add(sessionIdle)) {
			w.endLocked(id)
		}
	}
}

// makeRoomLocked ends the sessions that were not used for the longest time when
// a new one would exceed a limit.
func (w *WebAccess) makeRoomLocked(userID int64) {
	for w.countLocked(userID) >= maxUserSessions {
		w.endOldestLocked(func(session domain.WebSession) bool { return session.UserID == userID })
	}
	for len(w.state.Sessions) >= maxSessions {
		w.endOldestLocked(func(domain.WebSession) bool { return true })
	}
}

func (w *WebAccess) endOldestLocked(match func(domain.WebSession) bool) {
	oldest := ""
	for id, session := range w.state.Sessions {
		if match(session) && (oldest == "" || session.LastSeen.Before(w.state.Sessions[oldest].LastSeen)) {
			oldest = id
		}
	}
	w.endLocked(oldest)
}

func (w *WebAccess) countLocked(userID int64) int {
	count := 0
	for _, session := range w.state.Sessions {
		if session.UserID == userID {
			count++
		}
	}
	return count
}

func (w *WebAccess) saveLocked(ctx context.Context) error {
	saved := w.state
	saved.Sessions = maps.Clone(w.state.Sessions)
	return w.save(ctx, saved)
}

// save writes state down. The store may keep the maps.
func (w *WebAccess) save(ctx context.Context, state domain.WebSessions) error {
	state.Languages = maps.Clone(state.Languages)
	if err := w.Store.SaveSessions(ctx, state); err != nil {
		return fmt.Errorf("save web sessions: %w", err)
	}
	return nil
}

// noteLocked saves what may get lost when that fails.
func (w *WebAccess) noteLocked(ctx context.Context) {
	if err := w.saveLocked(ctx); err != nil {
		w.report(err)
	}
}

func (w *WebAccess) report(err error) {
	if w.OnError != nil {
		w.OnError(err)
	}
}

// role is the present role of a user; the local administrator always has one.
func (w *WebAccess) role(userID int64) (admin, known bool) {
	switch {
	case userID == 0:
		return true, true
	case w.Role == nil:
		return false, false
	default:
		return w.Role(userID)
	}
}

func (w *WebAccess) now() time.Time {
	if w.Now != nil {
		return w.Now().UTC()
	}
	return time.Now().UTC()
}

func secretToken() (string, error) {
	random := make([]byte, tokenBytes)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("generate a random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(random), nil
}

func validToken(token string) bool {
	if len(token) != base64.RawURLEncoding.EncodedLen(tokenBytes) {
		return false
	}
	_, err := base64.RawURLEncoding.Strict().DecodeString(token)
	return err == nil
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
