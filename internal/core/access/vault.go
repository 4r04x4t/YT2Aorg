package access

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// maxGiveBacks is how often a renewed cookie file is stored again after another
// call was faster.
const maxGiveBacks = 20

// Vault opens the stored cookies for single yt-dlp calls. It is the only place
// where they are decrypted.
type Vault struct {
	Sessions ports.SessionStore
	Box      ports.SecretBox
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
}

// Loan is the cookies file for one call.
type Loan struct {
	// Cookies is secret. It must not appear in a log, an error or an argument.
	Cookies []byte

	ref      domain.SessionRef
	imported string
}

// Lend returns the cookies of a session. An earlier version stored the logins of
// all websites that were in the file; they are left out here, and deleted.
func (v *Vault) Lend(ctx context.Context, ref domain.SessionRef) (Loan, error) {
	stored, cookies, err := v.open(ctx, ref)
	if err != nil {
		return Loan{}, fmt.Errorf("open login session: %w", err)
	}
	if own, foreign := onlySite(stored.Site, cookies); foreign {
		if err := v.replace(ctx, ref, stored, own); err != nil && !errors.Is(err, domain.ErrSessionChanged) {
			return Loan{}, fmt.Errorf("remove the logins of other websites: %w", err)
		}
		cookies = own
	}
	return Loan{Cookies: cookies, ref: ref, imported: stored.Import}, nil
}

// replace stores another cookies file for a session.
func (v *Vault) replace(ctx context.Context, ref domain.SessionRef, stored domain.SealedSession, file []byte) error {
	change := domain.CookieChange{Import: stored.Import, Revision: stored.Revision, ExpiresAt: stored.ExpiresAt}
	kept, _ := parseCookies(file)
	if ends := loginEnds(stored.Site, kept); !ends.IsZero() {
		change.ExpiresAt = ends
	}
	var err error
	if change.Secret, err = v.Box.Seal(file); err != nil {
		return fmt.Errorf("encrypt: %w", err)
	}
	return v.Sessions.ChangeCookies(ctx, ref, change)
}

// GiveBack stores what a call has changed in its cookies file. Changes to a
// session that was removed or renewed by its user meanwhile are dropped. When
// the site has ended the login, the session is marked instead.
func (v *Vault) GiveBack(ctx context.Context, loan Loan, returned []byte) error {
	for range maxGiveBacks {
		stored, cookies, err := v.open(ctx, loan.ref)
		if errors.Is(err, domain.ErrSessionNotFound) || err == nil && stored.Import != loan.imported {
			return nil
		}
		if err != nil {
			return fmt.Errorf("renew login session: %w", err)
		}
		now := v.now()
		renewed := renewCookies(stored.Site, cookies, loan.Cookies, returned, now)
		if renewed.loggedOut {
			err = v.Sessions.SetSessionHealth(ctx, loan.ref, domain.SessionHealth{Problem: domain.SessionLoggedOut}, time.Time{})
			return ignoreGone(err)
		}
		if !renewed.changed {
			return nil
		}
		if err = v.replace(ctx, loan.ref, stored, renewed.file); !errors.Is(err, domain.ErrSessionChanged) {
			return ignoreGone(err)
		}
	}
	return fmt.Errorf("renew login session: %w", domain.ErrSessionChanged)
}

func (v *Vault) open(ctx context.Context, ref domain.SessionRef) (domain.SealedSession, []byte, error) {
	if v.Box == nil {
		return domain.SealedSession{}, nil, ErrSecretKey
	}
	stored, err := v.Sessions.LoadSession(ctx, ref)
	if err != nil {
		return domain.SealedSession{}, nil, err
	}
	cookies, err := v.Box.Open(stored.Secret)
	if err != nil {
		return domain.SealedSession{}, nil, ErrSecretKey
	}
	return stored, cookies, nil
}

func ignoreGone(err error) error {
	if err == nil || errors.Is(err, domain.ErrSessionNotFound) {
		return nil
	}
	return fmt.Errorf("renew login session: %w", err)
}

func (v *Vault) now() time.Time {
	if v.Now != nil {
		return v.Now().UTC()
	}
	return time.Now().UTC()
}
