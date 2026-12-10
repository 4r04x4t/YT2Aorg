package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
)

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// fakeRelease is a fake GitHub release server. Handlers are keyed by path.
type fakeRelease struct {
	srv *httptest.Server

	mu       sync.Mutex
	handlers map[string]http.HandlerFunc
	requests []string
}

func newFakeRelease(t *testing.T) *fakeRelease {
	t.Helper()
	f := &fakeRelease{handlers: map[string]http.HandlerFunc{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.URL.Path)
		h, ok := f.handlers[r.URL.Path]
		f.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRelease) serve(path string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[path] = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }
}

func (f *fakeRelease) handle(path string, h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[path] = h
}

func (f *fakeRelease) requested() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

func (f *fakeRelease) manager(t *testing.T, opts ...Option) (*Manager, string) {
	t.Helper()
	dataDir := t.TempDir()
	base := []Option{
		WithHTTPClient(f.srv.Client()),
		WithYtDlpBaseURL(f.srv.URL + "/yt"),
		WithDenoBaseURL(f.srv.URL + "/deno"),
		WithMusl(false),
		WithLookPath(func(name string) (string, error) { return "/usr/bin/" + name, nil }),
	}
	return New(dataDir, append(base, opts...)...), dataDir
}

// ytdlpSums returns a SHA2-256SUMS file listing the given assets.
func ytdlpSums(assets map[string][]byte) []byte {
	names := make([]string, 0, len(assets))
	for n := range assets {
		names = append(names, n)
	}
	sort.Strings(names)
	var b bytes.Buffer
	for _, n := range names {
		fmt.Fprintf(&b, "%s  %s\n", sum(assets[n]), n)
	}
	return b.Bytes()
}

// binEntries lists the bin directory, so tests can assert that no temporary
// file was left behind.
func binEntries(t *testing.T, dataDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dataDir, "bin"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func assertExecutable(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path) //nolint:gosec // G304: test file in a temp dir
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s content = %q, want %q", path, got, want)
	}
	if runtime.GOOS == "windows" {
		return
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o755 {
		t.Fatalf("%s mode = %v, want 0755", path, st.Mode().Perm())
	}
}

func TestYtDlpAsset(t *testing.T) {
	tests := []struct {
		goos, goarch string
		musl         bool
		want         string
		wantErr      error
	}{
		{goos: "linux", goarch: "amd64", want: "yt-dlp_linux"},
		{goos: "linux", goarch: "arm64", want: "yt-dlp_linux_aarch64"},
		{goos: "linux", goarch: "amd64", musl: true, want: "yt-dlp_musllinux"},
		{goos: "linux", goarch: "arm64", musl: true, want: "yt-dlp_musllinux_aarch64"},
		{goos: "darwin", goarch: "amd64", want: "yt-dlp_macos"},
		{goos: "darwin", goarch: "arm64", want: "yt-dlp_macos"},
		{goos: "windows", goarch: "amd64", want: "yt-dlp.exe"},
		{goos: "windows", goarch: "arm64", want: "yt-dlp_arm64.exe"},
		{goos: "freebsd", goarch: "amd64", want: "yt-dlp"},
		{goos: "freebsd", goarch: "arm64", want: "yt-dlp"},
		{goos: "linux", goarch: "riscv64", wantErr: ErrUnsupportedPlatform},
		{goos: "windows", goarch: "386", wantErr: ErrUnsupportedPlatform},
		{goos: "plan9", goarch: "amd64", wantErr: ErrUnsupportedPlatform},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s-%s-musl=%v", tt.goos, tt.goarch, tt.musl), func(t *testing.T) {
			got, err := YtDlpAsset(tt.goos, tt.goarch, tt.musl)
			if !errors.Is(err, tt.wantErr) || got != tt.want {
				t.Fatalf("YtDlpAsset() = %q, %v; want %q, %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestDenoAsset(t *testing.T) {
	tests := []struct {
		goos, goarch string
		musl         bool
		want         string
		wantErr      error
		wantHint     string
	}{
		{goos: "linux", goarch: "amd64", want: "deno-x86_64-unknown-linux-gnu.zip"},
		{goos: "linux", goarch: "arm64", want: "deno-aarch64-unknown-linux-gnu.zip"},
		{goos: "darwin", goarch: "amd64", want: "deno-x86_64-apple-darwin.zip"},
		{goos: "darwin", goarch: "arm64", want: "deno-aarch64-apple-darwin.zip"},
		{goos: "windows", goarch: "amd64", want: "deno-x86_64-pc-windows-msvc.zip"},
		{goos: "windows", goarch: "arm64", want: "deno-aarch64-pc-windows-msvc.zip"},
		{goos: "freebsd", goarch: "amd64", wantErr: ErrUnsupportedPlatform, wantHint: "pkg install deno"},
		{goos: "linux", goarch: "amd64", musl: true, wantErr: ErrUnsupportedPlatform, wantHint: "apk add deno"},
		{goos: "linux", goarch: "386", wantErr: ErrUnsupportedPlatform},
		{goos: "openbsd", goarch: "amd64", wantErr: ErrUnsupportedPlatform},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s-%s-musl=%v", tt.goos, tt.goarch, tt.musl), func(t *testing.T) {
			got, err := DenoAsset(tt.goos, tt.goarch, tt.musl)
			if !errors.Is(err, tt.wantErr) || got != tt.want {
				t.Fatalf("DenoAsset() = %q, %v; want %q, %v", got, err, tt.want, tt.wantErr)
			}
			if tt.wantHint != "" && !strings.Contains(err.Error(), tt.wantHint) {
				t.Fatalf("DenoAsset() error = %q, want hint %q", err, tt.wantHint)
			}
		})
	}
}

func TestInstallYtDlp(t *testing.T) {
	tests := []struct {
		name     string
		goos     string
		goarch   string
		musl     bool
		asset    string
		wantFile string
	}{
		{name: "linux amd64", goos: "linux", goarch: "amd64", asset: "yt-dlp_linux", wantFile: "yt-dlp"},
		{name: "alpine arm64", goos: "linux", goarch: "arm64", musl: true, asset: "yt-dlp_musllinux_aarch64", wantFile: "yt-dlp"},
		{name: "macOS", goos: "darwin", goarch: "arm64", asset: "yt-dlp_macos", wantFile: "yt-dlp"},
		{name: "windows arm64", goos: "windows", goarch: "arm64", asset: "yt-dlp_arm64.exe", wantFile: "yt-dlp.exe"},
		{name: "freebsd zipapp", goos: "freebsd", goarch: "amd64", asset: "yt-dlp", wantFile: "yt-dlp"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeRelease(t)
			assets := map[string][]byte{
				"yt-dlp_linux":             []byte("linux binary"),
				"yt-dlp_musllinux_aarch64": []byte("musl arm binary"),
				"yt-dlp_macos":             []byte("mac binary"),
				"yt-dlp_arm64.exe":         []byte("windows arm binary"),
				"yt-dlp":                   []byte("#!/usr/bin/env python3\nzipapp"),
			}
			f.serve("/yt/SHA2-256SUMS", ytdlpSums(assets))
			f.serve("/yt/"+tt.asset, assets[tt.asset])
			m, dataDir := f.manager(t, WithMusl(tt.musl))
			// An older managed copy is replaced.
			writeExecutable(t, filepath.Join(dataDir, "bin", tt.wantFile))

			got, err := m.InstallYtDlp(context.Background(), tt.goos, tt.goarch)
			if err != nil {
				t.Fatalf("InstallYtDlp() error = %v", err)
			}
			want := filepath.Join(dataDir, "bin", tt.wantFile)
			if got != want {
				t.Fatalf("InstallYtDlp() = %q, want %q", got, want)
			}
			assertExecutable(t, got, assets[tt.asset])
			if entries := binEntries(t, dataDir); len(entries) != 1 {
				t.Fatalf("bin entries = %v, want only %s", entries, tt.wantFile)
			}
		})
	}
}

func TestInstallYtDlpFreeBSDNeedsPython(t *testing.T) {
	f := newFakeRelease(t)
	m, dataDir := f.manager(t, WithLookPath(noLookPath))
	_, err := m.InstallYtDlp(context.Background(), "freebsd", "amd64")
	if !errors.Is(err, ErrMissingDependency) || !strings.Contains(err.Error(), "python3") {
		t.Fatalf("InstallYtDlp() error = %v, want ErrMissingDependency naming python3", err)
	}
	if reqs := f.requested(); len(reqs) != 0 {
		t.Fatalf("requests = %v, want none", reqs)
	}
	if entries := binEntries(t, dataDir); len(entries) != 0 {
		t.Fatalf("bin entries = %v, want none", entries)
	}
}

func TestInstallYtDlpFailures(t *testing.T) {
	binary := []byte("real binary")
	goodSums := ytdlpSums(map[string][]byte{"yt-dlp_linux": binary})
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(binary)
	}))
	t.Cleanup(plain.Close)

	tests := []struct {
		name    string
		goos    string
		setup   func(f *fakeRelease)
		opts    []Option
		wantErr error
	}{
		{
			name:    "unsupported platform",
			goos:    "plan9",
			setup:   func(*fakeRelease) {},
			wantErr: ErrUnsupportedPlatform,
		},
		{
			name: "checksum mismatch",
			setup: func(f *fakeRelease) {
				f.serve("/yt/SHA2-256SUMS", goodSums)
				f.serve("/yt/yt-dlp_linux", []byte("tampered binary"))
			},
			wantErr: ErrChecksum,
		},
		{
			name: "asset missing from checksum file",
			setup: func(f *fakeRelease) {
				f.serve("/yt/SHA2-256SUMS", ytdlpSums(map[string][]byte{"yt-dlp_macos": binary}))
				f.serve("/yt/yt-dlp_linux", binary)
			},
			wantErr: ErrChecksum,
		},
		{
			name: "malformed checksum",
			setup: func(f *fakeRelease) {
				f.serve("/yt/SHA2-256SUMS", []byte("not-hex  yt-dlp_linux\n"))
				f.serve("/yt/yt-dlp_linux", binary)
			},
			wantErr: ErrChecksum,
		},
		{
			name:    "checksum file not found",
			setup:   func(f *fakeRelease) { f.serve("/yt/yt-dlp_linux", binary) },
			wantErr: ErrDownload,
		},
		{
			name:    "asset not found",
			setup:   func(f *fakeRelease) { f.serve("/yt/SHA2-256SUMS", goodSums) },
			wantErr: ErrDownload,
		},
		{
			name: "content length above limit",
			setup: func(f *fakeRelease) {
				f.serve("/yt/SHA2-256SUMS", goodSums)
				f.serve("/yt/yt-dlp_linux", binary)
			},
			opts:    []Option{WithMaxDownloadSize(4)},
			wantErr: ErrTooLarge,
		},
		{
			name: "streamed body above limit",
			setup: func(f *fakeRelease) {
				f.serve("/yt/SHA2-256SUMS", goodSums)
				f.handle("/yt/yt-dlp_linux", func(w http.ResponseWriter, _ *http.Request) {
					// Flushing first forces chunked encoding without a Content-Length.
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()
					_, _ = w.Write(binary)
				})
			},
			opts:    []Option{WithMaxDownloadSize(int64(len(binary)) - 1)},
			wantErr: ErrTooLarge,
		},
		{
			name: "partial download",
			setup: func(f *fakeRelease) {
				f.serve("/yt/SHA2-256SUMS", goodSums)
				f.handle("/yt/yt-dlp_linux", func(w http.ResponseWriter, _ *http.Request) {
					conn, buf, err := w.(http.Hijacker).Hijack()
					if err != nil {
						return
					}
					defer func() { _ = conn.Close() }()
					_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 1000\r\n\r\nreal bin")
					_ = buf.Flush()
				})
			},
			wantErr: ErrDownload,
		},
		{
			name:    "plain HTTP base URL",
			setup:   func(*fakeRelease) {},
			opts:    []Option{WithYtDlpBaseURL(plain.URL)},
			wantErr: ErrInsecureURL,
		},
		{
			name:    "unparsable base URL",
			setup:   func(*fakeRelease) {},
			opts:    []Option{WithYtDlpBaseURL("https://exa mple.com/%zz")},
			wantErr: ErrInsecureURL,
		},
		{
			name: "redirect to plain HTTP",
			setup: func(f *fakeRelease) {
				f.serve("/yt/SHA2-256SUMS", goodSums)
				f.handle("/yt/yt-dlp_linux", func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, plain.URL+"/yt-dlp_linux", http.StatusFound)
				})
			},
			wantErr: ErrInsecureURL,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeRelease(t)
			tt.setup(f)
			m, dataDir := f.manager(t, tt.opts...)
			goos := tt.goos
			if goos == "" {
				goos = "linux"
			}
			_, err := m.InstallYtDlp(context.Background(), goos, "amd64")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("InstallYtDlp() error = %v, want %v", err, tt.wantErr)
			}
			if entries := binEntries(t, dataDir); len(entries) != 0 {
				t.Fatalf("bin entries = %v, want none after a failed install", entries)
			}
		})
	}
}

func TestInstallYtDlpCanceled(t *testing.T) {
	f := newFakeRelease(t)
	m, _ := f.manager(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.InstallYtDlp(ctx, "linux", "amd64"); !errors.Is(err, context.Canceled) {
		t.Fatalf("InstallYtDlp() error = %v, want context.Canceled", err)
	}
}

func TestInstallYtDlpBinDirNotCreatable(t *testing.T) {
	f := newFakeRelease(t)
	dataDir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(dataDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m := New(dataDir, WithHTTPClient(f.srv.Client()), WithYtDlpBaseURL(f.srv.URL+"/yt"), WithMusl(false))
	if _, err := m.InstallYtDlp(context.Background(), "linux", "amd64"); err == nil {
		t.Fatal("InstallYtDlp() error = nil, want error when the data dir is a file")
	}
}

type zipEntry struct {
	name string
	body []byte
}

func makeZip(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, e := range entries {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// getFileHashSum renders a checksum file the way Deno's Windows releases
// ship it: PowerShell Get-FileHash list output with CRLF line endings and an
// uppercase hash, laid out like deno-x86_64-pc-windows-msvc.zip.sha256sum.
func getFileHashSum(hash, name string) []byte {
	return fmt.Appendf(nil, "\r\nAlgorithm : SHA256\r\nHash      : %s\r\nPath      : C:\\a\\deno\\deno\\target\\release\\%s\r\n\r\n",
		strings.ToUpper(hash), name)
}

// serveDeno serves a Deno zip and its .sha256sum file in the real format:
// sha256sum output on Linux and macOS, Get-FileHash output on Windows.
func serveDeno(f *fakeRelease, name string, zipBody []byte) {
	f.serve("/deno/"+name, zipBody)
	sumFile := fmt.Appendf(nil, "%s  %s\n", sum(zipBody), name)
	if strings.Contains(name, "windows") {
		sumFile = getFileHashSum(sum(zipBody), name)
	}
	f.serve("/deno/"+name+".sha256sum", sumFile)
}

func TestInstallDeno(t *testing.T) {
	tests := []struct {
		name     string
		goos     string
		goarch   string
		zipName  string
		entry    string
		wantFile string
	}{
		{name: "linux amd64", goos: "linux", goarch: "amd64", zipName: "deno-x86_64-unknown-linux-gnu.zip", entry: "deno", wantFile: "deno"},
		{name: "macOS arm64", goos: "darwin", goarch: "arm64", zipName: "deno-aarch64-apple-darwin.zip", entry: "deno", wantFile: "deno"},
		{name: "windows amd64", goos: "windows", goarch: "amd64", zipName: "deno-x86_64-pc-windows-msvc.zip", entry: "deno.exe", wantFile: "deno.exe"},
		{name: "windows arm64", goos: "windows", goarch: "arm64", zipName: "deno-aarch64-pc-windows-msvc.zip", entry: "deno.exe", wantFile: "deno.exe"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeRelease(t)
			binary := []byte("deno binary for " + tt.name)
			serveDeno(f, tt.zipName, makeZip(t, zipEntry{name: tt.entry, body: binary}))
			m, dataDir := f.manager(t)

			got, err := m.InstallDeno(context.Background(), tt.goos, tt.goarch)
			if err != nil {
				t.Fatalf("InstallDeno() error = %v", err)
			}
			if want := filepath.Join(dataDir, "bin", tt.wantFile); got != want {
				t.Fatalf("InstallDeno() = %q, want %q", got, want)
			}
			assertExecutable(t, got, binary)
			if entries := binEntries(t, dataDir); len(entries) != 1 {
				t.Fatalf("bin entries = %v, want only %s", entries, tt.wantFile)
			}
		})
	}
}

func TestInstallDenoAcceptsHashOnlyChecksumFile(t *testing.T) {
	f := newFakeRelease(t)
	const name = "deno-x86_64-unknown-linux-gnu.zip"
	body := makeZip(t, zipEntry{name: "deno", body: []byte("bin")})
	f.serve("/deno/"+name, body)
	f.serve("/deno/"+name+".sha256sum", []byte(strings.ToUpper(sum(body))+"\n"))
	m, _ := f.manager(t)
	if _, err := m.InstallDeno(context.Background(), "linux", "amd64"); err != nil {
		t.Fatalf("InstallDeno() error = %v", err)
	}
}

func TestInstallDenoFailures(t *testing.T) {
	const name = "deno-x86_64-unknown-linux-gnu.zip"
	tests := []struct {
		name    string
		goos    string
		musl    bool
		zip     func(t *testing.T) []byte
		sumFile func(zipBody []byte) []byte
		maxSize int64
		wantErr error
	}{
		{name: "freebsd", goos: "freebsd", wantErr: ErrUnsupportedPlatform},
		{name: "alpine", goos: "linux", musl: true, wantErr: ErrUnsupportedPlatform},
		{
			name: "path traversal",
			zip: func(t *testing.T) []byte {
				return makeZip(t, zipEntry{name: "../evil", body: []byte("x")})
			},
			wantErr: ErrUnsafeArchive,
		},
		{
			name: "absolute path",
			zip: func(t *testing.T) []byte {
				return makeZip(t, zipEntry{name: "/tmp/deno", body: []byte("x")})
			},
			wantErr: ErrUnsafeArchive,
		},
		{
			name: "backslash traversal",
			zip: func(t *testing.T) []byte {
				return makeZip(t, zipEntry{name: `..\deno`, body: []byte("x")})
			},
			wantErr: ErrUnsafeArchive,
		},
		{
			name: "extra entry",
			zip: func(t *testing.T) []byte {
				return makeZip(t, zipEntry{name: "deno", body: []byte("x")}, zipEntry{name: "README", body: []byte("y")})
			},
			wantErr: ErrUnsafeArchive,
		},
		{
			name: "wrong entry name",
			zip: func(t *testing.T) []byte {
				return makeZip(t, zipEntry{name: "denort", body: []byte("x")})
			},
			wantErr: ErrUnsafeArchive,
		},
		{
			name:    "not a zip",
			zip:     func(*testing.T) []byte { return []byte("this is not a zip archive") },
			wantErr: ErrUnsafeArchive,
		},
		{
			name: "entry above size limit",
			zip: func(t *testing.T) []byte {
				return makeZip(t, zipEntry{name: "deno", body: bytes.Repeat([]byte{0}, 64<<10)})
			},
			maxSize: 4 << 10,
			wantErr: ErrTooLarge,
		},
		{
			name: "checksum mismatch",
			zip: func(t *testing.T) []byte {
				return makeZip(t, zipEntry{name: "deno", body: []byte("x")})
			},
			sumFile: func([]byte) []byte { return fmt.Appendf(nil, "%s  %s\n", sum([]byte("other")), name) },
			wantErr: ErrChecksum,
		},
		{
			name: "checksum file names another asset",
			zip: func(t *testing.T) []byte {
				return makeZip(t, zipEntry{name: "deno", body: []byte("x")})
			},
			sumFile: func(b []byte) []byte { return fmt.Appendf(nil, "%s  denort.zip\n", sum(b)) },
			wantErr: ErrChecksum,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeRelease(t)
			if tt.zip != nil {
				body := tt.zip(t)
				serveDeno(f, name, body)
				if tt.sumFile != nil {
					f.serve("/deno/"+name+".sha256sum", tt.sumFile(body))
				}
			}
			opts := []Option{WithMusl(tt.musl)}
			if tt.maxSize > 0 {
				opts = append(opts, WithMaxDownloadSize(tt.maxSize))
			}
			m, dataDir := f.manager(t, opts...)
			goos := tt.goos
			if goos == "" {
				goos = "linux"
			}
			_, err := m.InstallDeno(context.Background(), goos, "amd64")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("InstallDeno() error = %v, want %v", err, tt.wantErr)
			}
			if entries := binEntries(t, dataDir); len(entries) != 0 {
				t.Fatalf("bin entries = %v, want none after a failed install", entries)
			}
			if _, err := os.Stat(filepath.Join(dataDir, "evil")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("path traversal wrote outside bin: %v", err)
			}
		})
	}
}

func TestParseChecksums(t *testing.T) {
	h := strings.Repeat("ab", 32)
	tests := []struct {
		name    string
		file    string
		asset   string
		want    string
		wantErr bool
	}{
		{name: "two spaces", file: h + "  yt-dlp\n", asset: "yt-dlp", want: h},
		{name: "binary marker", file: h + " *yt-dlp.exe\r\n", asset: "yt-dlp.exe", want: h},
		{name: "picks matching line", file: strings.Repeat("cd", 32) + "  yt-dlp_linux\n" + h + "  yt-dlp\n", asset: "yt-dlp", want: h},
		{name: "hash only", file: h + "\n", asset: "x.zip", want: h},
		{name: "blank lines ignored", file: "\n\n" + h + "  a\n", asset: "a", want: h},
		{name: "missing", file: h + "  other\n", asset: "a", wantErr: true},
		{name: "short hash", file: "abcd  a\n", asset: "a", wantErr: true},
		{name: "empty", file: "", asset: "a", wantErr: true},
		{name: "get-filehash", file: string(getFileHashSum(h, "deno-x86_64-pc-windows-msvc.zip")), asset: "deno-x86_64-pc-windows-msvc.zip", want: h},
		{name: "get-filehash slash path", file: "Algorithm : SHA256\nHash : " + strings.ToUpper(h) + "\nPath : /tmp/a.zip\n", asset: "a.zip", want: h},
		{name: "get-filehash without path", file: "Algorithm : SHA256\r\nHash      : " + h + "\r\n", asset: "a.zip", want: h},
		{name: "get-filehash other asset", file: string(getFileHashSum(h, "deno-aarch64-pc-windows-msvc.zip")), asset: "deno-x86_64-pc-windows-msvc.zip", wantErr: true},
		{name: "get-filehash other algorithm", file: "Algorithm : SHA1\r\nHash : " + h + "\r\nPath : C:\\a.zip\r\n", asset: "a.zip", wantErr: true},
		{name: "get-filehash short hash", file: "Algorithm : SHA256\r\nHash : ABCD\r\nPath : C:\\a.zip\r\n", asset: "a.zip", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseChecksums([]byte(tt.file), tt.asset)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Fatalf("parseChecksums() = %q, %v; want %q, err=%v", got, err, tt.want, tt.wantErr)
			}
			if err != nil && !errors.Is(err, ErrChecksum) {
				t.Fatalf("parseChecksums() error = %v, want ErrChecksum", err)
			}
		})
	}
}

func TestDetectMuslMatchesLoaderPresence(t *testing.T) {
	// The result depends on the host: true exactly when a musl loader exists.
	matches, err := filepath.Glob("/lib/ld-musl-*.so.1")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := detectMusl(), len(matches) > 0; got != want {
		t.Fatalf("detectMusl() = %v, want %v", got, want)
	}
}

func TestInstallYtDlpDestinationIsDirectory(t *testing.T) {
	f := newFakeRelease(t)
	binary := []byte("bin")
	f.serve("/yt/SHA2-256SUMS", ytdlpSums(map[string][]byte{"yt-dlp_linux": binary}))
	f.serve("/yt/yt-dlp_linux", binary)
	m, dataDir := f.manager(t)
	writeExecutable(t, filepath.Join(dataDir, "bin", "yt-dlp", "keep"))

	if _, err := m.InstallYtDlp(context.Background(), "linux", "amd64"); err == nil {
		t.Fatal("InstallYtDlp() error = nil, want error when the destination is a directory")
	}
	if entries := binEntries(t, dataDir); len(entries) != 1 {
		t.Fatalf("bin entries = %v, want only the yt-dlp directory", entries)
	}
}
