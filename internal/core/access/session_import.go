package access

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type sessionWriter interface {
	UpsertSession(context.Context, domain.CookieSession) error
}

// SessionImporter validates Netscape cookies before they are stored encrypted.
type SessionImporter struct {
	Store sessionWriter
	Now   func() time.Time
}

// Import validates and persists a user's private cookies, assigning an ID
// when the session is new and deriving expiry from the cookie file.
func (i SessionImporter) Import(
	ctx context.Context,
	session domain.CookieSession,
	data []byte,
) (domain.CookieSession, error) {
	if i.Store == nil {
		return domain.CookieSession{}, errors.New("cookie session store is unavailable")
	}
	if !domain.ValidAccessOwner(session.UserID) || session.Name == "" || session.Site == "" {
		return domain.CookieSession{}, errors.New("cookie session requires an owner, name and site")
	}
	site, err := domain.NormalizeAccessSite(session.Site)
	if err != nil {
		return domain.CookieSession{}, err
	}
	session.Site = site
	now := time.Now().UTC()
	if i.Now != nil {
		now = i.Now().UTC()
	}
	parsed, err := ParseNetscapeCookies(data, now)
	if err != nil {
		return domain.CookieSession{}, err
	}
	if session.ID == "" {
		session.ID, err = newSessionID()
		if err != nil {
			return domain.CookieSession{}, err
		}
	}
	session.Cookies = parsed.Cookies
	session.ExpiresAt = parsed.ExpiresAt
	if session.CreatedAt.IsZero() {
		session.CreatedAt = now
	}
	if err := i.Store.UpsertSession(ctx, session); err != nil {
		return domain.CookieSession{}, fmt.Errorf("store cookie session: %w", err)
	}
	return session, nil
}

func newSessionID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate cookie session ID: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}
