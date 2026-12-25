package access

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// DefaultSessionName is the name of a session that got none.
	DefaultSessionName = "main"

	maxOwnSessions     = 50
	maxSessionName     = 60
	maxSessionChannels = 100
	// soonExpired is how long before its end a login is reported.
	soonExpired = 7 * 24 * time.Hour
)

// ErrSecretKey reports that the server has no key for the stored logins, or
// another one than they were encrypted with.
var ErrSecretKey = errors.New("the saved logins cannot be opened with the secret key of this server")

// InputError says which input is not usable.
type InputError struct {
	// Code is "owner", "site", "name", "channel" or "too_many". The messages are
	// access.input.<code>.
	Code string
	// Value is what the user wrote.
	Value string
}

// Error implements error.
func (e *InputError) Error() string {
	return fmt.Sprintf("login session: %s %q cannot be used", e.Code, e.Value)
}

// Sessions manages the login sessions of the users. Every call concerns one
// owner; nobody, not even an administrator, sees or uses those of another user.
type Sessions struct {
	Store ports.SessionStore
	Box   ports.SecretBox
	// Waiters, when set, is told about new sessions, so that waiting jobs go on.
	Waiters ports.SessionWaiters
	// CleanUp, when set, deletes what killed processes have left of a login on the
	// disk. It is called when a session is removed.
	CleanUp func()
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
}

// NewSession is a cookies file and what the user says about it.
type NewSession struct {
	Site, Name          string
	AgeVerified, Member bool
	Channels            []string
	// Cookies is the content of the exported cookies.txt.
	Cookies []byte
}

// Added describes a stored session.
type Added struct {
	Session domain.Session
	// Replaced means that the file renewed an existing session.
	Replaced bool
	// Foreign counts the cookies of other websites in the file, which were not
	// stored.
	Foreign int
	// Kept describes what the user had said about the replaced session and not repeated
	// now. It holds for the new cookies as well.
	Kept domain.Session
	// Woken is the number of jobs that waited for such a session and go on now.
	Woken int
}

// Add checks a cookies file and stores the cookies of its site, encrypted. A
// session with the same name for the same site is renewed and keeps its marks: one job
// asks for an age-verified account and another one for a member, and following one
// advice must not undo the other.
func (s *Sessions) Add(ctx context.Context, owner domain.Owner, input NewSession) (Added, error) {
	session, err := describeSession(owner, input)
	if err != nil {
		return Added{}, err
	}
	now := s.now()
	cookies, err := ReadCookies(input.Cookies, session.Site, now)
	if err != nil {
		return Added{}, err
	}
	kept, err := s.renewed(ctx, &session)
	if err != nil {
		return Added{}, err
	}
	if s.Box == nil {
		return Added{}, ErrSecretKey
	}
	secret, err := s.Box.Seal(cookies.File)
	if err != nil {
		return Added{}, fmt.Errorf("encrypt login session: %w", err)
	}
	imported, err := randomID()
	if err != nil {
		return Added{}, err
	}
	session.ExpiresAt, session.CreatedAt, session.UpdatedAt = cookies.ExpiresAt, now, now
	stored, replaced, err := s.Store.PutSession(ctx, domain.SealedSession{Session: session, Secret: secret, Import: imported})
	if err != nil {
		return Added{}, fmt.Errorf("store login session: %w", err)
	}
	added := Added{Session: stored, Replaced: replaced, Kept: kept, Foreign: cookies.Foreign}
	if s.Waiters != nil {
		if added.Woken, err = s.Waiters.WakeSessionJobs(ctx, stored); err != nil {
			return added, fmt.Errorf("the login session is stored, but the jobs that wait for it still wait: %w", err)
		}
	}
	return added, nil
}

func describeSession(owner domain.Owner, input NewSession) (domain.Session, error) {
	if _, known := owner.ID(); !known {
		return domain.Session{}, &InputError{Code: "owner"}
	}
	site, err := domain.NormalizeSite(input.Site)
	if err != nil {
		return domain.Session{}, &InputError{Code: "site", Value: input.Site}
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = DefaultSessionName
	}
	if utf8.RuneCountInString(name) > maxSessionName ||
		strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return domain.Session{}, &InputError{Code: "name", Value: name}
	}
	channels, err := channelIDs(site, input.Channels)
	if err != nil {
		return domain.Session{}, err
	}
	return domain.Session{
		Owner: owner, Site: site, Name: name, AgeVerified: input.AgeVerified, Member: input.Member, Channels: channels,
	}, nil
}

// channelIDs accepts channel IDs and links that contain one. A handle does not
// name a channel for good, and finding its ID would need a request. On Twitch the
// name in the address is all that yt-dlp reports, see channelOf.
func channelIDs(site string, raw []string) ([]string, error) {
	var ids []string
	for _, text := range raw {
		id := strings.TrimSpace(text)
		if site == twitchSite {
			id = strings.ToLower(id)
			if target, err := ParseTarget(id); err == nil && target.Site == twitchSite {
				id = target.Channel
			}
		}
		if target, err := links.Parse(id); err == nil && target.ChannelID != "" {
			id = target.ChannelID
		}
		if !validChannelID(id) {
			return nil, &InputError{Code: "channel", Value: text}
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) > maxSessionChannels {
		return nil, &InputError{Code: "channel", Value: fmt.Sprint(len(ids))}
	}
	return ids, nil
}

func validChannelID(id string) bool {
	return id != "" && len(id) <= 100 && !strings.ContainsFunc(id, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' && r != '.'
	})
}

// renewed gives session the marks of the one that it replaces, and returns those which
// were not repeated. It refuses more sessions than anybody needs.
func (s *Sessions) renewed(ctx context.Context, session *domain.Session) (kept domain.Session, err error) {
	existing, err := s.Store.ListSessions(ctx, session.Owner)
	if err != nil {
		return kept, fmt.Errorf("list login sessions: %w", err)
	}
	at := slices.IndexFunc(existing, func(e domain.Session) bool {
		return e.Site == session.Site && e.Name == session.Name
	})
	switch {
	case at < 0 && len(existing) >= maxOwnSessions:
		return kept, &InputError{Code: "too_many", Value: fmt.Sprint(maxOwnSessions)}
	case at < 0:
		return kept, nil
	}
	old := existing[at]
	kept.AgeVerified = old.AgeVerified && !session.AgeVerified
	kept.Member = old.Member && !session.Member
	if len(session.Channels) == 0 {
		kept.Channels = old.Channels
		session.Channels = old.Channels
	}
	session.AgeVerified, session.Member = session.AgeVerified || old.AgeVerified, session.Member || old.Member
	return kept, nil
}

// List returns the sessions of one owner.
func (s *Sessions) List(ctx context.Context, owner domain.Owner) ([]domain.Session, error) {
	if _, known := owner.ID(); !known {
		return nil, nil
	}
	sessions, err := s.Store.ListSessions(ctx, owner)
	if err != nil {
		return nil, fmt.Errorf("list login sessions: %w", err)
	}
	return sessions, nil
}

// Find returns the session with this ID, or with this name when only one site
// has it.
func (s *Sessions) Find(ctx context.Context, owner domain.Owner, key string) (domain.Session, error) {
	sessions, err := s.List(ctx, owner)
	if err != nil {
		return domain.Session{}, err
	}
	var named []domain.Session
	for _, session := range sessions {
		switch key {
		case session.ID:
			return session, nil
		case session.Name:
			named = append(named, session)
		}
	}
	if len(named) != 1 {
		return domain.Session{}, domain.ErrSessionNotFound
	}
	return named[0], nil
}

// Remove deletes a session and its cookies. key is an ID or a name.
func (s *Sessions) Remove(ctx context.Context, owner domain.Owner, key string) (domain.Session, error) {
	session, err := s.Find(ctx, owner, key)
	if err != nil {
		return domain.Session{}, err
	}
	if err := s.Store.DeleteSession(ctx, session.Ref()); err != nil {
		return domain.Session{}, fmt.Errorf("remove login session: %w", err)
	}
	if s.CleanUp != nil {
		s.CleanUp()
	}
	return session, nil
}

// Check opens the stored cookies and returns the state of the session. It asks
// no website, so it cannot tell whether the site has ended the login since.
func (s *Sessions) Check(ctx context.Context, owner domain.Owner, key string) (domain.Session, string, error) {
	session, err := s.Find(ctx, owner, key)
	if err != nil {
		return domain.Session{}, "", err
	}
	if _, err := (&Vault{Sessions: s.Store, Box: s.Box, Now: s.Now}).Lend(ctx, session.Ref()); err != nil {
		return session, "", err
	}
	return session, StateOf(session, s.now()), nil
}

// StateOf returns a code for the state of a session: "ok", "expires_soon",
// "expired", or one of the problems in the domain package. The messages are
// access.state.<code>.
func StateOf(session domain.Session, now time.Time) string {
	resting := session.Health.Problem == domain.SessionRests && session.Health.Usable(now)
	switch {
	case session.Expired(now):
		return "expired"
	case session.Health.Problem != "" && !resting:
		return session.Health.Problem
	case !session.ExpiresAt.IsZero() && session.ExpiresAt.Before(now.Add(soonExpired)):
		return "expires_soon"
	default:
		return "ok"
	}
}

func (s *Sessions) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func randomID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate ID: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}
