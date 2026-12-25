package app

import (
	"errors"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// errKeysReplaced is a refusal that says nothing about the keys in use now. It
// is not a domain.ErrArchiveKeys, so the job is simply tried again.
var errKeysReplaced = errors.New("the archive.org keys were replaced during this upload, which still used the old ones")

// ForgetKeyCheck drops what the archive said about the access keys, because
// there are new ones. Otherwise the refusal of the old keys would last as long
// as the archive does not answer, and their acceptance would let a video be
// downloaded for keys that cannot upload it.
func (a *Archiver) ForgetKeyCheck() {
	a.keys.mu.Lock()
	defer a.keys.mu.Unlock()
	a.keys.accepted, a.keys.rejected, a.keys.refusals = false, nil, 0
	a.keys.changes++
}

// keyChanges tells one set of keys from the next.
func (a *Archiver) keyChanges() int {
	a.keys.mu.Lock()
	defer a.keys.mu.Unlock()
	return a.keys.changes
}

// refusedOldKeys reports an upload that was refused for its keys although there
// have been new ones since. before is keyChanges at the start of the upload.
func (a *Archiver) refusedOldKeys(before int, err error) bool {
	return errors.Is(err, domain.ErrArchiveKeys) && a.keyChanges() != before
}

// KeyAnswer is what the archive said last about the access keys: KeysAccepted,
// KeysRejected, or empty when it was not asked yet or is being asked right now.
func (a *Archiver) KeyAnswer() string {
	k := &a.keys
	if !k.mu.TryLock() {
		return ""
	}
	defer k.mu.Unlock()
	switch {
	case k.accepted:
		return KeysAccepted
	case k.rejected != nil:
		return KeysRejected
	default:
		return ""
	}
}
