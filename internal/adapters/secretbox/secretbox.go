// Package secretbox encrypts small application secrets at rest.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
)

const (
	keyBytes       = 32
	keyEnvironment = "YT2AORG_SECRET_KEY"
	envelopePrefix = "v1:"
)

// Box encrypts and authenticates secret values with AES-256-GCM.
type Box struct {
	aead cipher.AEAD
}

// New constructs a box from a 32-byte AES-256 key.
func New(key []byte) (*Box, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secret key must be %d bytes: %w", keyBytes, err)
	}
	if len(key) != keyBytes {
		return nil, fmt.Errorf("secret key must be %d bytes", keyBytes)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create secret authenticator: %w", err)
	}
	return &Box{aead: aead}, nil
}

// Seal returns a versioned, URL-safe authenticated ciphertext.
func (b *Box) Seal(plaintext []byte) (string, error) {
	return b.seal(rand.Reader, plaintext)
}

func (b *Box) seal(random io.Reader, plaintext []byte) (string, error) {
	if b == nil || b.aead == nil {
		return "", errors.New("secret box is not initialized")
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := io.ReadFull(random, nonce); err != nil {
		return "", fmt.Errorf("generate secret nonce: %w", err)
	}
	sealed := b.aead.Seal(nonce, nonce, plaintext, []byte(envelopePrefix))
	return envelopePrefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// Open authenticates and decrypts one envelope.
func (b *Box) Open(envelope string) ([]byte, error) {
	if b == nil || b.aead == nil {
		return nil, errors.New("secret box is not initialized")
	}
	if len(envelope) <= len(envelopePrefix) || envelope[:len(envelopePrefix)] != envelopePrefix {
		return nil, errors.New("unsupported secret envelope")
	}
	sealed, err := base64.RawURLEncoding.DecodeString(envelope[len(envelopePrefix):])
	if err != nil {
		return nil, errors.New("invalid secret envelope")
	}
	if len(sealed) < b.aead.NonceSize()+b.aead.Overhead() {
		return nil, errors.New("invalid secret envelope")
	}
	nonce := sealed[:b.aead.NonceSize()]
	plaintext, err := b.aead.Open(nil, nonce, sealed[b.aead.NonceSize():], []byte(envelopePrefix))
	if err != nil {
		return nil, errors.New("secret authentication failed")
	}
	return plaintext, nil
}

// CreateKeyFile creates a random owner-only master-key file without replacing
// an existing path.
func CreateKeyFile(path string) error {
	if path == "" {
		return errors.New("secret key path is empty")
	}
	key := make([]byte, keyBytes)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return fmt.Errorf("generate secret key: %w", err)
	}
	return createKeyFile(path, key, func(path string) (keyFile, error) {
		return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- caller selects the explicit master-key path
	})
}

type keyFile interface {
	io.Writer
	Sync() error
	Close() error
}

func createKeyFile(path string, key []byte, open func(string) (keyFile, error)) error {
	file, err := open(path)
	if err != nil {
		return fmt.Errorf("create secret key file: %w", err)
	}
	if _, err := file.Write(key); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return fmt.Errorf("write secret key file: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return fmt.Errorf("sync secret key file: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("close secret key file: %w", err)
	}
	return nil
}

// LoadKey reads a 32-byte key from YT2AORG_SECRET_KEY or a private file.
// The environment value is unpadded standard base64 and takes precedence.
func LoadKey(getenv func(string) string, path string) ([]byte, error) {
	if getenv != nil {
		if value := getenv(keyEnvironment); value != "" {
			key, err := base64.RawStdEncoding.DecodeString(value)
			if err != nil || len(key) != keyBytes {
				return nil, errors.New("YT2AORG_SECRET_KEY must be base64 for exactly 32 bytes")
			}
			return key, nil
		}
	}
	if path == "" {
		return nil, errors.New("secret key path is empty")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect secret key file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("secret key path must be a regular file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("secret key file must not be accessible by other users")
	}
	file, err := os.Open(path) // #nosec G304 -- path was Lstat-checked and must be a regular non-symlink file
	if err != nil {
		return nil, fmt.Errorf("open secret key file: %w", err)
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect opened secret key file: %w", err)
	}
	if !os.SameFile(info, opened) {
		return nil, errors.New("secret key file changed while opening")
	}
	key, err := io.ReadAll(io.LimitReader(file, keyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read secret key file: %w", err)
	}
	if len(key) != keyBytes {
		return nil, fmt.Errorf("secret key file must contain exactly %d bytes", keyBytes)
	}
	return key, nil
}
