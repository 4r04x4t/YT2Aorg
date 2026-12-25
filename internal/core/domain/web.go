package domain

import (
	"errors"
	"time"
)

// ErrWebLoginInvalid reports a login link that is unknown, expired or used. The
// cases are not told apart, because the difference would help only somebody who
// guesses.
var ErrWebLoginInvalid = errors.New("the login link is not valid")

// WebLogin is a login link that nobody used yet. The link itself is not part of
// it; a store knows only its hash.
type WebLogin struct {
	// UserID is the configured user, or 0 for the local administrator.
	UserID    int64     `json:"user_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// WebSession is one browser that is logged in.
type WebSession struct {
	UserID    int64     `json:"user_id"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen"`
	ExpiresAt time.Time `json:"expires_at"`
}

// WebSessions is everything the web interface remembers about logins.
type WebSessions struct {
	// Instance names this installation in the cookie, because a browser keeps the
	// cookies of two servers on one address apart only by their names.
	Instance string `json:"instance"`
	// Sessions are stored by the hash of their token.
	Sessions map[string]WebSession `json:"sessions,omitempty"`
	// Languages holds the language each user chose.
	Languages map[int64]string `json:"languages,omitempty"`
}
