package ports

import (
	"context"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// SecretBox encrypts and authenticates a value before it is stored.
type SecretBox interface {
	Seal(plaintext []byte) (string, error)
	Open(sealed string) ([]byte, error)
}

// SessionStore keeps login sessions. It only ever sees encrypted cookies. Every
// call names an owner, and a session of somebody else is
// domain.ErrSessionNotFound.
type SessionStore interface {
	// PutSession stores a session. One with the same owner, site and name keeps
	// its ID and gets the new cookies, flags and a clean health; replaced tells.
	PutSession(ctx context.Context, session domain.SealedSession) (stored domain.Session, replaced bool, err error)
	// ListSessions returns the sessions of one owner, by site and name.
	ListSessions(ctx context.Context, owner domain.Owner) ([]domain.Session, error)
	// LoadSession returns a session with its encrypted cookies.
	LoadSession(ctx context.Context, ref domain.SessionRef) (domain.SealedSession, error)
	// ChangeCookies stores renewed cookies. It fails with
	// domain.ErrSessionChanged unless they are based on the stored ones.
	ChangeCookies(ctx context.Context, ref domain.SessionRef, change domain.CookieChange) error
	// SetSessionHealth records what a use has shown. A non-zero usedAt also
	// records a successful use.
	SetSessionHealth(ctx context.Context, ref domain.SessionRef, health domain.SessionHealth, usedAt time.Time) error
	// DeleteSession removes a session and its cookies.
	DeleteSession(ctx context.Context, ref domain.SessionRef) error
}

// SessionWaiters is the queue's side of the login sessions.
type SessionWaiters interface {
	// WakeSessionJobs queues the jobs of owner again that wait for a session of
	// this site, also those that wait until one has rested, and returns how many
	// there were. A job whose link somebody else's job is archiving goes on
	// waiting.
	WakeSessionJobs(ctx context.Context, session domain.Session) (int, error)
}

// MembersRuleStore keeps the choices for videos that are not for everybody, and
// the confirmations.
type MembersRuleStore interface {
	// MembersRules returns every choice and every confirmation, also those that
	// were withdrawn.
	MembersRules(ctx context.Context) (domain.MembersRules, error)
	// SetMembersRule stores a choice. In the same step it stores proof, which
	// domain.MembersPublish requires, or withdraws the channel's confirmations.
	SetMembersRule(ctx context.Context, rule domain.MembersRule, proof *domain.Confirmation) error
	// ConfirmVideo stores the confirmation for one video.
	ConfirmVideo(ctx context.Context, proof domain.Confirmation) error
	// WithdrawConfirmation ends a confirmation that stands and returns it. An
	// unknown or withdrawn one is domain.ErrConfirmationNotFound.
	WithdrawConfirmation(ctx context.Context, id string, at time.Time) (domain.Confirmation, error)
}

// PrivateStore is the folder for items that are kept on the server.
type PrivateStore interface {
	// Has reports whether a complete item is there.
	Has(ctx context.Context, identifier string) (bool, error)
	// Keep stores a complete item. The files stay where they are, and the item
	// appears only when all of them are stored. Keeping the same item again
	// succeeds; other content under the same identifier is
	// domain.ErrRemoteFileDiffers.
	Keep(ctx context.Context, item domain.KeptItem) error
	// Kept returns an item with the paths of its files.
	Kept(ctx context.Context, identifier string) (domain.KeptItem, error)
	// KeptItems returns all complete items, newest first. An item that cannot be
	// read does not hide the others: they are returned together with the error.
	KeptItems(ctx context.Context) ([]domain.KeptItem, error)
	// Verify reads every file of an item. One that is missing or has other content
	// than Keep stored is domain.ErrKeptItemDamaged.
	Verify(ctx context.Context, identifier string) error
	// NotePublishing records that the upload of an item begins.
	NotePublishing(ctx context.Context, identifier string, at time.Time) error
	// Forget deletes an item.
	Forget(ctx context.Context, identifier string) error
	// Recording returns the folder as the destination of a live recording, which
	// grows segment by segment. about describes the stream.
	Recording(about domain.KeptItem) PrivateRecording
}

// PrivateRecording is one item of the private folder while a stream is recorded
// into it. Until Finish it does not count as complete.
type PrivateRecording interface {
	Archive
	// Begin notes that the stream is kept, before anything of it is recorded.
	Begin(ctx context.Context) error
	// Begun reports whether Begin was called for the item in an earlier run, or
	// anything of it was stored.
	Begun(ctx context.Context) (bool, error)
	Finish(ctx context.Context) error
}

// SessionFiles hands the cookies of a stored login session to a program that
// reads them from a file.
type SessionFiles interface {
	// Open writes a private file for one call. done must be called once the
	// program has ended: it stores what the program changed and deletes the file.
	Open(ctx context.Context, ref domain.SessionRef) (path string, done func(), err error)
}
