package ports

import (
	"context"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// WebAccessStore keeps the login links and sessions of the web interface.
// Hashes are hexadecimal; nothing in the store lets anybody log in.
type WebAccessStore interface {
	// SaveLogin stores a link. It also forgets expired links and, of the same
	// user, all but the newest few.
	SaveLogin(ctx context.Context, hash string, login domain.WebLogin) error
	// TakeLogin returns and deletes a link. Of several calls for one link only
	// one succeeds; the others get domain.ErrWebLoginInvalid.
	TakeLogin(ctx context.Context, hash string) (domain.WebLogin, error)
	// DropLogins forgets every link. A starting server calls it.
	DropLogins(ctx context.Context) error
	// LoadSessions returns the saved sessions, or none.
	LoadSessions(ctx context.Context) (domain.WebSessions, error)
	// SaveSessions replaces the saved sessions.
	SaveSessions(ctx context.Context, sessions domain.WebSessions) error
	// DropSessions deletes the saved sessions. Unlike SaveSessions, it needs no
	// space on the disk.
	DropSessions(ctx context.Context) error
}
