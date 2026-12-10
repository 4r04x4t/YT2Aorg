package tools

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// checksumFileLimit bounds a checksum file download.
const checksumFileLimit = 1 << 20

// YtDlpAsset returns the name of yt-dlp's standalone release asset for a
// platform. FreeBSD gets the platform-independent zipapp, which needs python3.
func YtDlpAsset(goos, goarch string, musl bool) (string, error) {
	linux := map[string]string{"amd64": "yt-dlp_linux", "arm64": "yt-dlp_linux_aarch64"}
	if musl {
		linux = map[string]string{"amd64": "yt-dlp_musllinux", "arm64": "yt-dlp_musllinux_aarch64"}
	}
	assets := map[string]map[string]string{
		"linux":   linux,
		"darwin":  {"amd64": "yt-dlp_macos", "arm64": "yt-dlp_macos"},
		"windows": {"amd64": "yt-dlp.exe", "arm64": "yt-dlp_arm64.exe"},
		"freebsd": {"amd64": "yt-dlp", "arm64": "yt-dlp"},
	}
	if a, ok := assets[goos][goarch]; ok {
		return a, nil
	}
	return "", fmt.Errorf("tools: yt-dlp for %s/%s: %w", goos, goarch, ErrUnsupportedPlatform)
}

// DenoAsset returns the name of Deno's release zip for a platform. FreeBSD
// and musl-based Linux have no official build; the error says which package
// to install instead.
func DenoAsset(goos, goarch string, musl bool) (string, error) {
	switch {
	case goos == "freebsd":
		return "", fmt.Errorf("tools: deno for freebsd: %w; install it with `pkg install deno` or from ports (www/deno)", ErrUnsupportedPlatform)
	case goos == "linux" && musl:
		return "", fmt.Errorf("tools: deno for musl-based Linux: %w; install it with `apk add deno`", ErrUnsupportedPlatform)
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[goarch]
	vendor := map[string]string{
		"linux":   "unknown-linux-gnu",
		"darwin":  "apple-darwin",
		"windows": "pc-windows-msvc",
	}[goos]
	if arch == "" || vendor == "" {
		return "", fmt.Errorf("tools: deno for %s/%s: %w", goos, goarch, ErrUnsupportedPlatform)
	}
	return "deno-" + arch + "-" + vendor + ".zip", nil
}

// InstallYtDlp downloads yt-dlp's standalone build for goos/goarch into
// <data>/bin, verifies it against the release's SHA2-256SUMS, makes it
// executable and renames it into place. It returns the installed path.
func (m *Manager) InstallYtDlp(ctx context.Context, goos, goarch string) (string, error) {
	asset, err := YtDlpAsset(goos, goarch, goos == "linux" && m.musl())
	if err != nil {
		return "", err
	}
	if goos == "freebsd" {
		if _, err := m.lookPath("python3"); err != nil {
			return "", fmt.Errorf("tools: yt-dlp on freebsd runs as a Python zipapp: %w: python3 (install it with `pkg install python3`)", ErrMissingDependency)
		}
	}
	if err := m.makeBinDir(); err != nil {
		return "", err
	}
	want, err := m.checksum(ctx, m.ytdlpBase, "SHA2-256SUMS", asset)
	if err != nil {
		return "", err
	}
	tmp, err := m.download(ctx, m.ytdlpBase, asset, want)
	if err != nil {
		return "", err
	}
	return m.place(tmp, exeName(YtDlp, goos))
}

// InstallDeno downloads Deno's release zip for goos/goarch, verifies it
// against its .sha256sum file, extracts the single binary into <data>/bin and
// renames it into place. It returns the installed path.
func (m *Manager) InstallDeno(ctx context.Context, goos, goarch string) (string, error) {
	asset, err := DenoAsset(goos, goarch, goos == "linux" && m.musl())
	if err != nil {
		return "", err
	}
	if err := m.makeBinDir(); err != nil {
		return "", err
	}
	want, err := m.checksum(ctx, m.denoBase, asset+".sha256sum", asset)
	if err != nil {
		return "", err
	}
	zipPath, err := m.download(ctx, m.denoBase, asset, want)
	if err != nil {
		return "", err
	}
	defer removeQuietly(zipPath)
	name := exeName(Deno, goos)
	tmp, err := m.extractSingle(zipPath, name)
	if err != nil {
		return "", err
	}
	return m.place(tmp, name)
}

func (m *Manager) makeBinDir() error {
	if err := os.MkdirAll(m.BinDir(), 0o750); err != nil {
		return fmt.Errorf("tools: create %s: %w", m.BinDir(), err)
	}
	return nil
}

// place makes tmp executable and atomically renames it to <bin>/name.
func (m *Manager) place(tmp, name string) (string, error) {
	dest := filepath.Join(m.BinDir(), name)
	//nolint:gosec // G302: an installed tool must be executable by the service user.
	if err := os.Chmod(tmp, 0o755); err != nil {
		removeQuietly(tmp)
		return "", fmt.Errorf("tools: chmod %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		removeQuietly(tmp)
		return "", fmt.Errorf("tools: install %s: %w", dest, err)
	}
	return dest, nil
}

// assetURL joins an HTTPS base URL and an asset name.
func assetURL(base, asset string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("tools: %w: %v", ErrInsecureURL, err)
	}
	if u.Scheme != "https" {
		return "", fmt.Errorf("tools: %w: %s", ErrInsecureURL, u.Redacted())
	}
	// Asset names come from this package's tables and are single path
	// segments without special characters.
	u.Path = strings.TrimSuffix(u.Path, "/") + "/" + asset
	u.RawPath = ""
	return u.String(), nil
}

func removeQuietly(path string) {
	_ = os.Remove(path)
}
