package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// JobNeedsSession is the state of a job that waits until its user adds a login
// session. It takes no worker and no attempt while it waits.
const JobNeedsSession JobState = "needs_session"

var (
	// ErrSessionNeeded reports a video that only a login session can reach.
	ErrSessionNeeded = errors.New("a login session is needed")
	// ErrLoginRequired reports a video that the site shows only after a login.
	ErrLoginRequired = errors.New("the site asks for a login")
	// ErrAccountsOnly reports a video that the site refuses to visitors without a
	// login, and nothing says that any account is enough. It may be for members,
	// for buyers or for friends, so it is treated like a members-only video.
	ErrAccountsOnly = fmt.Errorf("the site shows the video only to certain accounts (%w)", ErrMembersOnly)
	// ErrPrivateContent reports a video that its creator has set to private.
	ErrPrivateContent = fmt.Errorf("%w: the video is private", ErrUnavailable)
	// ErrKeptPrivate reports a video that was stored on the server and, on
	// purpose, not uploaded.
	ErrKeptPrivate = errors.New("kept in the private folder on the server, not uploaded")
	// ErrSessionNotFound hides whether a session belongs to somebody else.
	ErrSessionNotFound = errors.New("login session not found")
	// ErrSessionChanged reports cookies that were replaced since they were read.
	ErrSessionChanged = errors.New("login session changed meanwhile")
	// ErrAccessUnclear reports a video that the site shows with a login without
	// saying who may see it, while a request without one brought no clear answer.
	ErrAccessUnclear = errors.New("the site shows the video with the login, but not whether everybody may see it")
	// ErrLoginExposed reports a video that yt-dlp can only download with a program
	// that gets the cookies of the login as an argument. Every user of the server
	// can read the arguments of a running program.
	ErrLoginExposed = errors.New("the download was stopped, because it would show the login to other users of this server")
	// ErrConfirmationNotFound reports a confirmation that does not exist or was
	// withdrawn before.
	ErrConfirmationNotFound = errors.New("confirmation not found")
	// ErrKeptItemDamaged reports a kept file that is not what was stored.
	ErrKeptItemDamaged = errors.New("a file in the private folder has changed since it was stored")
	// ErrKeptItemNotFound reports an unknown item of the private folder.
	ErrKeptItemNotFound = errors.New("item not found in the private folder")
)

// Owner says whose sessions may be used. The zero value stands for nobody, so
// that a forgotten owner never reaches the sessions of the administrator, whose
// user ID is 0.
type Owner struct {
	id    int64
	known bool
}

// OwnerOf returns the owner for the user ID of a job or a channel. ID 0 is the
// local administrator of the server.
func OwnerOf(userID int64) Owner { return Owner{id: userID, known: userID >= 0} }

// ID returns the user ID. ok is false for nobody.
func (o Owner) ID() (id int64, ok bool) { return o.id, o.known }

// String never fails, because it is meant for logs.
func (o Owner) String() string {
	if !o.known {
		return "nobody"
	}
	return fmt.Sprintf("user %d", o.id)
}

// SessionRef names one login session of one user. It holds no secret.
type SessionRef struct {
	ID    string
	Owner Owner
}

// IsZero reports that no session is meant.
func (r SessionRef) IsZero() bool { return r.ID == "" }

// Problems of a session.
const (
	// SessionRests marks a session that met a bot check and is spared for a
	// while.
	SessionRests = "bot_check"
	// SessionRefused marks a session that the site did not accept for what its
	// flags promise, such as a membership that has ended. It is tried again after
	// a while, because only one video may have been special.
	SessionRefused = "not_accepted"
	// SessionLoggedOut marks a session that the site has ended. Only a new import
	// helps.
	SessionLoggedOut = "logged_out"
	// SessionPinned marks a session of an earlier version that was meant for one
	// proxy only. Using it from another address could end it.
	SessionPinned = "pinned_proxy"
)

// SessionHealth is what the last uses of a session have shown.
type SessionHealth struct {
	// Problem is empty while the session works.
	Problem string
	// Failures counts bot checks and refusals in a row.
	Failures int
	// RestUntil is when a resting or refused session may be used again.
	RestUntil time.Time
}

// Usable reports whether the session may be used at that time.
func (h SessionHealth) Usable(now time.Time) bool {
	switch h.Problem {
	case "":
		return true
	case SessionRests, SessionRefused:
		return !h.RestUntil.After(now)
	default:
		return false
	}
}

// Session describes a user's own login for one site, without the cookies.
type Session struct {
	ID    string
	Owner Owner
	// Name is chosen by the user and unique for the owner and the site.
	Name string
	// Site is the host the session is for, such as "youtube.com".
	Site string
	// AgeVerified says that the account may watch age-restricted videos.
	AgeVerified bool
	// Member says that the account was given access to videos that are not for
	// everybody: as a member, as a subscriber, or by the creator.
	Member bool
	// Channels limits the session to the videos of these channel IDs. Empty means
	// every channel of the site.
	Channels []string
	// ExpiresAt is when the login ends at the latest; zero when nobody can tell.
	ExpiresAt time.Time
	Health    SessionHealth
	CreatedAt time.Time
	UpdatedAt time.Time
	// UsedAt is the last successful use.
	UsedAt time.Time
}

// Ref returns the name under which the session can be used.
func (s Session) Ref() SessionRef { return SessionRef{ID: s.ID, Owner: s.Owner} }

// Expired reports whether the login has ended.
func (s Session) Expired(now time.Time) bool {
	return !s.ExpiresAt.IsZero() && !s.ExpiresAt.After(now)
}

// SealedSession is a session with its encrypted cookies.
type SealedSession struct {
	Session
	// Secret is the encrypted cookie file.
	Secret string
	// Import identifies the file the user supplied. Cookies that the site
	// renewed belong to one import and never touch another one.
	Import string
	// Revision grows with every change of the cookies.
	Revision int64
}

// CookieChange replaces the cookies of a session with a renewed set.
type CookieChange struct {
	// Import and Revision are those of the cookies the change is based on.
	Import    string
	Revision  int64
	Secret    string
	ExpiresAt time.Time
}

// SessionNeed says what a session must be able to do.
type SessionNeed struct {
	// AgeVerified asks for an account that may watch age-restricted videos.
	AgeVerified bool
	// Member asks for an account with access to videos that are not for
	// everybody.
	Member bool
	// Channel is the channel of the video, "" while it is unknown.
	Channel string
}

// Kind is a short code for messages: "member", "age" or "login".
func (n SessionNeed) Kind() string {
	switch {
	case n.Member:
		return "member"
	case n.AgeVerified:
		return "age"
	default:
		return "login"
	}
}

// SessionNeededError reports which session a video waits for.
type SessionNeededError struct {
	Site string
	Need SessionNeed
	// Cause is what the site said, for example ErrAgeRestricted.
	Cause error
	// Login is the name of a session that fits and may be used again at
	// RestsUntil. Both are empty when there is none.
	Login      string
	RestsUntil time.Time
	// Unreadable says that a saved session could not be opened, because the
	// secret key of the server is missing or was replaced.
	Unreadable bool
}

// Kind is a short code for messages: "rests", "unreadable", or what is needed.
func (e *SessionNeededError) Kind() string {
	switch {
	case !e.RestsUntil.IsZero():
		return "rests"
	case e.Unreadable:
		return "unreadable"
	default:
		return e.Need.Kind()
	}
}

// Error implements error.
func (e *SessionNeededError) Error() string {
	text := fmt.Sprintf("%v for %s (%s)", ErrSessionNeeded, e.Site, e.Need.Kind())
	switch e.Kind() {
	case "rests":
		text += fmt.Sprintf("; %q can be used again at %s", e.Login, e.RestsUntil.UTC().Format(time.RFC3339))
	case "unreadable":
		text += "; the saved one cannot be opened with the secret key of this server"
	}
	if e.Cause != nil {
		text += ": " + e.Cause.Error()
	}
	return text
}

// Unwrap makes the error match ErrSessionNeeded and its cause.
func (e *SessionNeededError) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrSessionNeeded}
	}
	return []error{ErrSessionNeeded, e.Cause}
}

// MembersMode is what happens with videos that are not for everybody.
type MembersMode string

// Modes for members-only, premium and private videos.
const (
	// MembersSkip leaves them alone. It is the default.
	MembersSkip MembersMode = "skip"
	// MembersKeepPrivate stores them on the server and never uploads them.
	MembersKeepPrivate MembersMode = "keep-private"
	// MembersPublish uploads them. It needs a recorded confirmation.
	MembersPublish MembersMode = "publish"
)

// ParseMembersMode reads a mode as the user writes it.
func ParseMembersMode(raw string) (MembersMode, error) {
	mode := MembersMode(strings.ToLower(strings.TrimSpace(raw)))
	if slices.Contains([]MembersMode{MembersSkip, MembersKeepPrivate, MembersPublish}, mode) {
		return mode, nil
	}
	return "", fmt.Errorf("unknown mode %q (use skip, keep-private or publish)", raw)
}

// MembersRule is the choice for one channel, or, without a channel, for all
// channels that have none of their own.
type MembersRule struct {
	// Site is the host of the channel; "" for the general choice.
	Site string
	// Channel is the ID that the site gives the channel, or the ID of a watched
	// source; "" for the general choice.
	Channel string
	Mode    MembersMode
	// Confirmation is the ID of the confirmation that MembersPublish rests on.
	Confirmation string
	ChangedBy    int64
	ChangedAt    time.Time
}

// ConfirmationScope says what a confirmation covers.
type ConfirmationScope string

// Scopes of a confirmation.
const (
	ConfirmChannel ConfirmationScope = "channel"
	ConfirmVideo   ConfirmationScope = "video"
)

// Confirmation records that an administrator declared to own the content, or to
// have the creator's permission. It is never changed; it can only be withdrawn.
type Confirmation struct {
	ID    string
	Scope ConfirmationScope
	Site  string
	// Target is the channel ID or the video ID.
	Target string
	// Statement is the exact text the administrator agreed to, and Language the
	// language it was shown in.
	Statement string
	Language  string
	// UserID, UserName and Interface say who agreed and where.
	UserID      int64
	UserName    string
	Interface   string
	ConfirmedAt time.Time
	WithdrawnAt time.Time
}

// Covers reports whether the confirmation is complete, still stands and is about
// exactly this channel or video.
func (c Confirmation) Covers(scope ConfirmationScope, site, target string) bool {
	return c.ID != "" && c.Statement != "" && c.UserName != "" && !c.ConfirmedAt.IsZero() && c.WithdrawnAt.IsZero() &&
		site != "" && target != "" && c.Scope == scope && c.Site == site && c.Target == target
}

// MembersRules are all choices and all confirmations.
type MembersRules struct {
	Rules         []MembersRule
	Confirmations []Confirmation
}

// KeptItem is an item in the private folder. It is complete: the same files and
// metadata as an item on archive.org would have.
type KeptItem struct {
	Item
	Title string
	// URL, Site, VideoID and ChannelID say what the item is a copy of.
	URL       string
	Site      string
	VideoID   string
	Extractor string
	ChannelID string
	Channel   string
	// Availability is what the site said when the video was captured.
	Availability string
	AgeLimit     int
	// OwnerID is the user whose job captured it.
	OwnerID    int64
	CapturedAt time.Time
	// PublishingSince is set before the first byte goes to archive.org.
	PublishingSince time.Time
}

// Size returns the bytes of all files.
func (k KeptItem) Size() int64 {
	var total int64
	for _, file := range k.Files {
		total += file.Size
	}
	return total
}

// NormalizeSite returns the host a session is for. It accepts a host name or a
// link and drops "www." and similar prefixes of the same site.
func NormalizeSite(raw string) (string, error) {
	host := strings.ToLower(strings.TrimSpace(raw))
	if _, rest, found := strings.Cut(host, "://"); found {
		host = rest
	}
	host, _, _ = strings.Cut(host, "/")
	host = strings.TrimSuffix(host, ".")
	switch host = strings.TrimPrefix(host, "www."); host {
	case "youtu.be", "m.youtube.com", "music.youtube.com":
		return "youtube.com", nil
	}
	if !validHost(host) {
		return "", fmt.Errorf("%q is not a website such as youtube.com", raw)
	}
	return host, nil
}

// validHost accepts a name with at least two labels that is more than a shared
// suffix such as co.uk, because a session for that would cover many websites.
func validHost(host string) bool {
	labels := strings.Split(host, ".")
	if len(host) > 253 || len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if label == "" || len(label) > 63 || strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" ||
			strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
	}
	last := labels[len(labels)-1]
	if strings.Trim(last, "0123456789") == "" {
		return false // an IP address
	}
	shared := []string{"co", "com", "org", "net", "gov", "ac", "edu", "or", "ne", "go"}
	return len(labels) > 2 || len(last) != 2 || !slices.Contains(shared, labels[0])
}

// SiteCovers reports whether host belongs to the site.
func SiteCovers(site, host string) bool {
	return site != "" && (host == site || strings.HasSuffix(host, "."+site))
}
