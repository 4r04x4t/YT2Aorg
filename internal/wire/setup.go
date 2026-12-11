package wire

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/secretbox"
	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// EnsureSecretKey implements cli.Setup.
func (w *wiring) EnsureSecretKey(_ context.Context, paths config.Paths) error {
	getenv := w.sys.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	if getenv("YT2AORG_SECRET_KEY") != "" {
		_, err := secretbox.LoadKey(getenv, "")
		return err
	}
	if paths.Config == "" {
		return errors.New("configuration directory is empty")
	}
	if err := os.MkdirAll(paths.Config, 0o700); err != nil {
		return fmt.Errorf("create configuration directory: %w", err)
	}
	path := paths.SecretKeyFile()
	if _, err := os.Lstat(path); err == nil {
		_, err = secretbox.LoadKey(getenv, path)
		return err
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect secret key file: %w", err)
	}
	if err := secretbox.CreateKeyFile(path); err != nil {
		if errors.Is(err, os.ErrExist) {
			_, loadErr := secretbox.LoadKey(getenv, path)
			return loadErr
		}
		return err
	}
	return nil
}

// InstallTools implements cli.Setup: yt-dlp is required; Deno is reported but
// not fatal where no official build exists (FreeBSD).
func (w *wiring) InstallTools(ctx context.Context, paths config.Paths, progress func(string)) error {
	m := w.tools(paths)
	progress("installing yt-dlp (checksum-verified)…")
	p, err := m.InstallYtDlp(ctx, w.sys.GOOS, w.sys.GOARCH)
	if err != nil {
		return err
	}
	progress("yt-dlp installed: " + p)
	progress("installing Deno (checksum-verified)…")
	p, err = m.InstallDeno(ctx, w.sys.GOOS, w.sys.GOARCH)
	if err != nil {
		progress("Deno not installed: " + err.Error())
		return nil
	}
	progress("Deno installed: " + p)
	return nil
}

// HasCredentials implements cli.Setup.
func (w *wiring) HasCredentials() bool {
	_, err := w.credentials()
	return err == nil
}

// SaveCredentials implements cli.Setup. It writes the first standard ia.ini
// location (IA_CONFIG_FILE or ~/.config/internetarchive/ia.ini).
func (w *wiring) SaveCredentials(_ context.Context, access, secret string) (string, error) {
	home, err := w.sys.Home()
	if err != nil {
		return "", err
	}
	candidates := iarchive.DefaultConfigPaths(w.sys.Getenv, home)
	if len(candidates) == 0 {
		return "", errors.New("no location for ia.ini (set IA_CONFIG_FILE)")
	}
	path := filepath.Clean(candidates[0])
	return path, writeS3Keys(path, access, secret)
}
