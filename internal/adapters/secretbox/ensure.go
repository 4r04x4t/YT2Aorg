package secretbox

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// EnsureKey returns the key of this server and creates it on first use. Several
// processes may do that at the same time; all get the same key. A key that is
// there but cannot be read is an error and is never replaced, because everything
// that was encrypted with it would be lost.
func EnsureKey(getenv func(string) string, path string) ([]byte, error) {
	key, err := LoadKey(getenv, path)
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create directory for the secret key: %w", err)
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return nil, fmt.Errorf("name the secret key file: %w", err)
	}
	// The complete file appears under its name in one step.
	draft := path + "." + hex.EncodeToString(suffix[:])
	if err := CreateKeyFile(draft); err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(draft) }()
	if err := os.Link(draft, path); err != nil && !errors.Is(err, os.ErrExist) {
		// Some file systems have no hard links. Then the file is created directly.
		if err := CreateKeyFile(path); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	return LoadKey(getenv, path)
}

// KeyFile is a box that reads its key when it is needed first. It creates a key
// only to encrypt something: when there is something to decrypt but no key, the
// key was lost, and a new one would not help.
type KeyFile struct {
	// Getenv reads the environment; nil means that it has no key.
	Getenv func(string) string
	Path   string

	mu  sync.Mutex
	box *Box
}

// Seal implements ports.SecretBox.
func (k *KeyFile) Seal(plaintext []byte) (string, error) {
	box, err := k.open(EnsureKey)
	if err != nil {
		return "", err
	}
	return box.Seal(plaintext)
}

// Open implements ports.SecretBox.
func (k *KeyFile) Open(sealed string) ([]byte, error) {
	box, err := k.open(LoadKey)
	if err != nil {
		return nil, err
	}
	return box.Open(sealed)
}

func (k *KeyFile) open(read func(func(string) string, string) ([]byte, error)) (*Box, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.box != nil {
		return k.box, nil
	}
	key, err := read(k.Getenv, k.Path)
	if err != nil {
		return nil, err
	}
	k.box, err = New(key)
	return k.box, err
}
