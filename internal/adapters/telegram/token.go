package telegram

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrTokenNotFound reports that neither the environment nor token file
// contains a bot token.
var ErrTokenNotFound = errors.New("telegram bot token not found")

const maxTokenFileBytes = 4 << 10

// LoadToken returns YT2AORG_TELEGRAM_TOKEN when set, otherwise reads path.
// Token-file contents and the token itself are never included in errors.
func LoadToken(getenv func(string) string, path string) (string, error) {
	if getenv != nil {
		if token := strings.TrimSpace(getenv("YT2AORG_TELEGRAM_TOKEN")); token != "" {
			return token, nil
		}
	}
	if path == "" {
		return "", ErrTokenNotFound
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrTokenNotFound
	}
	if err != nil {
		return "", fmt.Errorf("stat Telegram token file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("telegram token path is not a regular file")
	}
	if info.Size() > maxTokenFileBytes {
		return "", errors.New("telegram token file is too large")
	}
	if runtime.GOOS != "windows" {
		if info.Mode().Perm()&0o077 != 0 {
			return "", errors.New("telegram token file must have mode 0600")
		}
		parent, err := os.Stat(filepath.Dir(path))
		if err != nil {
			return "", fmt.Errorf("stat Telegram token directory: %w", err)
		}
		if parent.Mode().Perm()&0o077 != 0 {
			return "", errors.New("telegram token directory must have mode 0700")
		}
	}
	data, err := os.ReadFile(path) // #nosec G304 -- the path comes from operator configuration
	if err != nil {
		return "", fmt.Errorf("read Telegram token file: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if token == "" {
		return "", ErrTokenNotFound
	}
	return token, nil
}

// WebhookSecret derives the Telegram webhook secret-token from the bot token.
// The result is printable ASCII and does not expose the token.
func WebhookSecret(token string) string {
	sum := sha256.Sum256([]byte("yt2aorg-telegram-webhook\x00" + token))
	return hex.EncodeToString(sum[:])
}
