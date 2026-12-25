package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	minKeyLength, maxKeyLength = 8, 128
	// maxKeyChecks new keys per keyCheckWindow are sent to archive.org.
	maxKeyChecks   = 10
	keyCheckWindow = 10 * time.Minute
	// keySyncEvery is how often the stored keys are read again while they matter.
	keySyncEvery = 15 * time.Second
)

// States of the archive.org keys.
const (
	KeysMissing  = "missing"
	KeysAccepted = "accepted"
	// KeysUnknown means that archive.org did not say yet.
	KeysUnknown  = "unknown"
	KeysRejected = "rejected"
)

var (
	// ErrKeysEnvironment reports keys that come from environment variables, which
	// win over the file.
	ErrKeysEnvironment = errors.New("the archive.org keys are set in the environment of the server")
	// ErrKeysRequired reports a missing key.
	ErrKeysRequired = errors.New("both archive.org keys are required")
	// ErrKeysFormat reports a text that cannot be a key.
	ErrKeysFormat = errors.New("this cannot be an archive.org key")
)

// KeyFieldError names the key that is missing or cannot be right: "access" or
// "secret". It never contains the value.
type KeyFieldError struct {
	Field string
	Err   error
}

// Error implements error.
func (e *KeyFieldError) Error() string { return e.Field + ": " + e.Err.Error() }

// Unwrap returns the reason.
func (e *KeyFieldError) Unwrap() error { return e.Err }

// KeysNotSavedError reports accepted keys that could not be stored at Path.
type KeysNotSavedError struct {
	Path string
	Err  error
}

// Error implements error.
func (e *KeysNotSavedError) Error() string {
	return fmt.Sprintf("save the keys to %s: %v", e.Path, e.Err)
}

// Unwrap returns the cause.
func (e *KeysNotSavedError) Unwrap() error { return e.Err }

// TooOftenError reports an action that is allowed again after Wait.
type TooOftenError struct{ Wait time.Duration }

// Error implements error.
func (e *TooOftenError) Error() string { return "too many attempts, try again in " + e.Wait.String() }

// KeysState tells about the archive.org keys without telling them.
type KeysState struct {
	State string
	// Environment reports keys from environment variables.
	Environment bool
	// Path is the file where the keys are or would be; empty for keys from the
	// environment.
	Path string
}

// QueueHoldControl is what ends or reports a queue that waits for a repair of
// the server.
type QueueHoldControl interface {
	// Lift opens the queue again.
	Lift()
	// State is ProblemArchiveKeys, ProblemCookiesFile, ProblemDiskFull or empty.
	State() string
}

// KeysDesk checks, stores and uses new archive.org keys. Keys go in and never
// come out.
type KeysDesk struct {
	Vault ports.KeyVault
	// Hold is lifted for new keys; nil means that the queue is never on hold.
	Hold QueueHoldControl
	// Answer, when set, is what archive.org said to the uploads with the keys in
	// use: KeysAccepted, KeysRejected or empty. It must not ask archive.org.
	Answer func() string
	// OnChange, when set, is called after new keys are in use.
	OnChange func(context.Context)
	// Every is the pause between two looks at the stored keys while they matter.
	Every time.Duration
	Now   func() time.Time

	setting sync.Mutex // one change at a time

	mu     sync.Mutex
	last   string // what archive.org said about the keys in use
	checks []time.Time
}

// State tells where the keys are and what archive.org said about them. It asks
// nobody.
func (k *KeysDesk) State(_ context.Context, actor Actor) (KeysState, error) {
	if err := actor.checkAdmin(); err != nil {
		return KeysState{}, err
	}
	return k.state(), nil
}

func (k *KeysDesk) state() KeysState {
	place := k.Vault.Place()
	state := KeysState{State: KeysUnknown, Environment: place.Environment, Path: place.Path}
	k.mu.Lock()
	last := k.last
	k.mu.Unlock()
	if k.Answer != nil {
		if answer := k.Answer(); answer != "" {
			last = answer // newer than the check when the keys were entered
		}
	}
	switch {
	case !place.Present:
		state.State = KeysMissing
	case k.held():
		state.State = KeysRejected
	case last != "":
		state.State = last
	}
	return state
}

func (k *KeysDesk) held() bool { return k.Hold != nil && k.Hold.State() == ProblemArchiveKeys }

// Set stores new keys and uses them at once. Keys that archive.org rejects are
// not stored; when it does not answer they are, because an outage says nothing
// about them.
func (k *KeysDesk) Set(ctx context.Context, actor Actor, access, secret string) (KeysState, error) {
	if err := actor.checkAdmin(); err != nil {
		return KeysState{}, err
	}
	access, secret = strings.TrimSpace(access), strings.TrimSpace(secret)
	for _, key := range []struct{ field, value string }{{"access", access}, {"secret", secret}} {
		if err := checkKeyForm(key.value); err != nil {
			return KeysState{}, &KeyFieldError{Field: key.field, Err: err}
		}
	}
	k.setting.Lock()
	defer k.setting.Unlock()
	if k.Vault.Place().Environment {
		return KeysState{}, ErrKeysEnvironment
	}
	if err := k.countCheck(); err != nil {
		return KeysState{}, err
	}
	answer := KeysAccepted
	if err := k.Vault.Check(ctx, access, secret); errors.Is(err, domain.ErrArchiveKeys) {
		return KeysState{}, err
	} else if err != nil {
		answer = KeysUnknown
	}
	// Keys that are saved but not used would be the worst result, so the rest
	// happens even when the browser has gone.
	ctx = context.WithoutCancel(ctx)
	if path, err := k.Vault.Save(ctx, access, secret); err != nil {
		return KeysState{}, &KeysNotSavedError{Path: path, Err: err}
	}
	k.use(ctx, answer)
	return k.state(), nil
}

// use tells everybody about keys that the vault has just put into use.
func (k *KeysDesk) use(ctx context.Context, answer string) {
	k.mu.Lock()
	k.last = answer
	k.mu.Unlock()
	if k.held() {
		k.Hold.Lift()
	}
	if k.OnChange != nil {
		k.OnChange(ctx)
	}
}

// Sync uses keys that somebody stored outside of this process, for example with
// `yt2aorg setup`.
func (k *KeysDesk) Sync(ctx context.Context) error {
	k.setting.Lock()
	defer k.setting.Unlock()
	changed, err := k.Vault.Reload(ctx)
	if changed {
		k.use(ctx, "")
	}
	return err
}

// Run keeps calling Sync while the keys matter: until the setup is complete,
// and while the queue is on hold for rejected keys.
func (k *KeysDesk) Run(ctx context.Context, waiting func() bool) error {
	for {
		if err := sleep(ctx, positiveOr(k.Every, keySyncEvery)); err != nil {
			return nil
		}
		if waiting() || k.held() {
			_ = k.Sync(ctx) // the setup page shows keys that cannot be read
		}
	}
}

// countCheck allows a limited number of questions to archive.org.
func (k *KeysDesk) countCheck() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	now := time.Now()
	if k.Now != nil {
		now = k.Now()
	}
	for len(k.checks) > 0 && now.Sub(k.checks[0]) >= keyCheckWindow {
		k.checks = k.checks[1:]
	}
	if len(k.checks) >= maxKeyChecks {
		return &TooOftenError{Wait: keyCheckWindow - now.Sub(k.checks[0])}
	}
	k.checks = append(k.checks, now)
	return nil
}

// checkKeyForm is a security rule, too: a line break in a key would write
// further lines into the file.
func checkKeyForm(key string) error {
	if key == "" {
		return ErrKeysRequired
	}
	if len(key) < minKeyLength || len(key) > maxKeyLength {
		return ErrKeysFormat
	}
	for _, r := range key {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		if !letter && !strings.ContainsRune("._~+/=-", r) {
			return ErrKeysFormat
		}
	}
	return nil
}
