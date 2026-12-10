package tools

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// get performs an HTTPS GET and returns the response of a 200 reply. The
// final URL after redirects must still be HTTPS.
func (m *Manager) get(ctx context.Context, base, asset string) (*http.Response, error) {
	u, err := assetURL(base, asset)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("tools: %w: %w", ErrDownload, err)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("tools: %w: %s: %w", ErrDownload, asset, err)
	}
	if resp.Request.URL.Scheme != "https" {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("tools: %s redirected to %w", asset, ErrInsecureURL)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("tools: %w: %s: HTTP %s", ErrDownload, asset, resp.Status)
	}
	return resp, nil
}

// checksum downloads a checksum file and returns the SHA-256 listed for asset.
func (m *Manager) checksum(ctx context.Context, base, sumsFile, asset string) (string, error) {
	resp, err := m.get(ctx, base, sumsFile)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, checksumFileLimit))
	if err != nil {
		return "", fmt.Errorf("tools: %w: %s: %w", ErrDownload, sumsFile, err)
	}
	return parseChecksums(body, asset)
}

// parseChecksums finds asset in a sha256sum-style file ("<hex>  <name>" or
// "<hex> *<name>" per line). A line with only a hash matches any asset, as
// in single-file .sha256sum files. It also reads PowerShell Get-FileHash
// list output ("Algorithm : SHA256", "Hash : <HEX>", "Path : <file>"),
// which is what Deno's Windows releases ship as their .sha256sum files.
func parseChecksums(file []byte, asset string) (string, error) {
	if fields, ok := getFileHashFields(file); ok {
		return parseGetFileHash(fields, asset)
	}
	for line := range strings.Lines(string(file)) {
		fields := strings.Fields(line)
		if len(fields) == 0 || (len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") != asset) {
			continue
		}
		h := strings.ToLower(fields[0])
		if b, err := hex.DecodeString(h); err != nil || len(b) != sha256.Size {
			return "", fmt.Errorf("tools: %w: malformed SHA-256 for %s", ErrChecksum, asset)
		}
		return h, nil
	}
	return "", fmt.Errorf("tools: %w: no SHA-256 listed for %s", ErrChecksum, asset)
}

// getFileHashFields reads "Key : Value" lines of Get-FileHash list output.
// It reports false when the file has no "Hash" field, so that sha256sum
// files are parsed as such.
func getFileHashFields(file []byte) (map[string]string, bool) {
	fields := map[string]string{}
	for line := range strings.Lines(string(file)) {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if _, seen := fields[key]; !seen {
			fields[key] = strings.TrimSpace(value)
		}
	}
	_, ok := fields["Hash"]
	return fields, ok
}

// parseGetFileHash returns the SHA-256 of Get-FileHash output for asset. The
// algorithm must be SHA256 and, when a Path is listed, its base name must be
// asset; Path uses Windows or Unix separators.
func parseGetFileHash(fields map[string]string, asset string) (string, error) {
	if alg, ok := fields["Algorithm"]; ok && !strings.EqualFold(alg, "SHA256") {
		return "", fmt.Errorf("tools: %w: %s lists a %s hash, want SHA256", ErrChecksum, asset, alg)
	}
	if p, ok := fields["Path"]; ok {
		if base := p[strings.LastIndexAny(p, `\/`)+1:]; base != asset {
			return "", fmt.Errorf("tools: %w: no SHA-256 listed for %s (file lists %s)", ErrChecksum, asset, base)
		}
	}
	h := strings.ToLower(fields["Hash"])
	if b, err := hex.DecodeString(h); err != nil || len(b) != sha256.Size {
		return "", fmt.Errorf("tools: %w: malformed SHA-256 for %s", ErrChecksum, asset)
	}
	return h, nil
}

// download streams asset into a temporary file in the bin directory, bounded
// by the size limit, and verifies its SHA-256. It returns the temporary path;
// on error nothing is left behind.
func (m *Manager) download(ctx context.Context, base, asset, wantSum string) (path string, err error) {
	resp, err := m.get(ctx, base, asset)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.ContentLength > m.maxSize {
		return "", fmt.Errorf("tools: %w: %s is %d bytes, limit %d", ErrTooLarge, asset, resp.ContentLength, m.maxSize)
	}
	h := sha256.New()
	n, path, err := m.writeTemp(io.TeeReader(resp.Body, h))
	if err != nil {
		return "", fmt.Errorf("tools: %s: %w", asset, err)
	}
	defer func() {
		if err != nil {
			removeQuietly(path)
		}
	}()
	if resp.ContentLength >= 0 && n != resp.ContentLength {
		return path, fmt.Errorf("tools: %w: %s truncated at %d of %d bytes", ErrDownload, asset, n, resp.ContentLength)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != wantSum {
		return path, fmt.Errorf("tools: %w: %s has SHA-256 %s, release lists %s", ErrChecksum, asset, got, wantSum)
	}
	return path, nil
}

// writeTemp copies r into a new temporary file in the bin directory, at most
// the size limit. It returns the bytes written and the path; on error the file
// is removed.
func (m *Manager) writeTemp(r io.Reader) (n int64, path string, err error) {
	f, err := os.CreateTemp(m.BinDir(), ".download-*.tmp")
	if err != nil {
		return 0, "", fmt.Errorf("create temporary file: %w", err)
	}
	path = f.Name()
	n, err = io.Copy(f, io.LimitReader(r, m.maxSize+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		err = fmt.Errorf("%w: %w", ErrDownload, err)
	case n > m.maxSize:
		err = fmt.Errorf("%w: more than %d bytes", ErrTooLarge, m.maxSize)
	}
	if err != nil {
		removeQuietly(path)
		return 0, "", err
	}
	return n, path, nil
}

// extractSingle extracts the only entry of a zip, which must be named name,
// into a temporary file in the bin directory and returns its path.
func (m *Manager) extractSingle(zipPath, name string) (string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", fmt.Errorf("tools: %w: %w", ErrUnsafeArchive, err)
	}
	defer func() { _ = zr.Close() }()
	for _, f := range zr.File {
		if !safeEntryName(f.Name) {
			return "", fmt.Errorf("tools: %w: entry %q escapes the target directory", ErrUnsafeArchive, f.Name)
		}
	}
	if len(zr.File) != 1 || zr.File[0].Name != name {
		return "", fmt.Errorf("tools: %w: want a single entry %q", ErrUnsafeArchive, name)
	}
	entry := zr.File[0]
	if entry.UncompressedSize64 > uint64(m.maxSize) { //nolint:gosec // G115: maxSize is positive
		return "", fmt.Errorf("tools: %w: %s is %d bytes, limit %d", ErrTooLarge, name, entry.UncompressedSize64, m.maxSize)
	}
	rc, err := entry.Open()
	if err != nil {
		return "", fmt.Errorf("tools: %w: %w", ErrUnsafeArchive, err)
	}
	defer func() { _ = rc.Close() }()
	_, path, err := m.writeTemp(rc)
	if err != nil {
		return "", fmt.Errorf("tools: extract %s: %w", name, err)
	}
	return path, nil
}

// safeEntryName rejects absolute paths, parent-directory references and
// backslashes (which Windows treats as separators).
func safeEntryName(name string) bool {
	return !strings.Contains(name, `\`) && filepath.IsLocal(filepath.FromSlash(name))
}
