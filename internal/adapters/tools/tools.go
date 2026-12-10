package tools

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/childenv"
)

// Names of the tools this package knows.
const (
	// YtDlp is the video downloader.
	YtDlp = "yt-dlp"
	// Deno is the JavaScript runtime yt-dlp uses for YouTube.
	Deno = "deno"
	// FFmpeg muxes video and audio streams without transcoding.
	FFmpeg = "ffmpeg"
)

// Default release locations. The "latest/download" URLs redirect to the
// newest release's assets.
const (
	DefaultYtDlpBaseURL = "https://github.com/yt-dlp/yt-dlp/releases/latest/download"
	DefaultDenoBaseURL  = "https://github.com/denoland/deno/releases/latest/download"
)

// DefaultMaxDownloadSize bounds every download and every extracted file.
// yt-dlp's standalone binaries are about 35 MB, Deno's zip about 45 MB and
// the Deno binary about 130 MB.
const DefaultMaxDownloadSize int64 = 512 << 20

// versionTimeout bounds a tool's version command.
const versionTimeout = 30 * time.Second

// versionWaitDelay bounds how long a version command's output is still read
// after the command was killed, in case a process it started holds stdout
// open (yt-dlp's PyInstaller builds run the program in a child process).
const versionWaitDelay = 2 * time.Second

// Errors returned by this package. They are wrapped with details.
var (
	// ErrUnknownTool reports a tool name this package does not handle.
	ErrUnknownTool = errors.New("unknown tool")
	// ErrNotFound reports a tool that is neither in <data>/bin nor on the PATH.
	ErrNotFound = errors.New("tool not found")
	// ErrNoVersion reports a tool whose version command printed nothing.
	ErrNoVersion = errors.New("tool printed no version")
	// ErrUnsupportedPlatform reports an OS/architecture without an official build.
	ErrUnsupportedPlatform = errors.New("no official build for this platform")
	// ErrMissingDependency reports a runtime the downloaded tool needs, such as python3.
	ErrMissingDependency = errors.New("missing dependency")
	// ErrChecksum reports a download whose SHA-256 is missing from or differs
	// from the release's checksum file.
	ErrChecksum = errors.New("checksum verification failed")
	// ErrTooLarge reports a download or archive entry above the size limit.
	ErrTooLarge = errors.New("download exceeds size limit")
	// ErrDownload reports an HTTP failure or a truncated download.
	ErrDownload = errors.New("download failed")
	// ErrInsecureURL reports a download URL that is not HTTPS.
	ErrInsecureURL = errors.New("download URL is not HTTPS")
	// ErrUnsafeArchive reports a zip with unexpected entries or path traversal.
	ErrUnsafeArchive = errors.New("unsafe or unexpected archive content")
)

// Runner executes path with args and returns its standard output.
type Runner func(ctx context.Context, path string, args ...string) ([]byte, error)

// Manager detects and installs tools for one data directory.
type Manager struct {
	dataDir   string
	client    *http.Client
	ytdlpBase string
	denoBase  string
	maxSize   int64
	lookPath  func(string) (string, error)
	run       Runner
	musl      func() bool
	envKeys   []string
}

// Option configures a Manager.
type Option func(*Manager)

// WithHTTPClient sets the HTTP client used for downloads.
func WithHTTPClient(c *http.Client) Option {
	return func(m *Manager) { m.client = c }
}

// WithYtDlpBaseURL sets the URL that holds yt-dlp's release assets and
// SHA2-256SUMS. It must be HTTPS.
func WithYtDlpBaseURL(u string) Option {
	return func(m *Manager) { m.ytdlpBase = u }
}

// WithDenoBaseURL sets the URL that holds Deno's release assets and their
// .sha256sum files. It must be HTTPS.
func WithDenoBaseURL(u string) Option {
	return func(m *Manager) { m.denoBase = u }
}

// WithMaxDownloadSize bounds each download and extracted file in bytes.
func WithMaxDownloadSize(n int64) Option {
	return func(m *Manager) { m.maxSize = n }
}

// WithLookPath replaces exec.LookPath for searching the PATH.
func WithLookPath(f func(string) (string, error)) Option {
	return func(m *Manager) { m.lookPath = f }
}

// WithRunner replaces process execution, primarily for isolated tool tests.
func WithRunner(run Runner) Option {
	return func(m *Manager) { m.run = run }
}

// WithMusl overrides the detection of a musl-based Linux (Alpine), which
// needs yt-dlp's musllinux build and has no official Deno build.
func WithMusl(musl bool) Option {
	return func(m *Manager) { m.musl = func() bool { return musl } }
}

// New returns a Manager whose managed tools live in <dataDir>/bin.
func New(dataDir string, opts ...Option) *Manager {
	m := &Manager{
		dataDir:   dataDir,
		client:    &http.Client{Timeout: 30 * time.Minute},
		ytdlpBase: DefaultYtDlpBaseURL,
		denoBase:  DefaultDenoBaseURL,
		maxSize:   DefaultMaxDownloadSize,
		lookPath:  exec.LookPath,
		musl:      detectMusl,
	}
	for _, o := range opts {
		o(m)
	}
	if m.run == nil {
		m.run = func(ctx context.Context, path string, args ...string) ([]byte, error) {
			return runCommand(ctx, path, m.envKeys, args...)
		}
	}
	return m
}

// BinDir returns the directory that holds managed tools.
func (m *Manager) BinDir() string {
	return filepath.Join(m.dataDir, "bin")
}

// exeName returns the file name of a tool's executable on goos.
func exeName(name, goos string) string {
	if goos == "windows" {
		return name + ".exe"
	}
	return name
}

// goosRuntime returns the OS this binary runs on.
func goosRuntime() string {
	return runtime.GOOS
}

// detectMusl reports whether this is a musl-based Linux by looking for the
// musl dynamic loader.
func detectMusl() bool {
	matches, err := filepath.Glob("/lib/ld-musl-*.so.1")
	return err == nil && len(matches) > 0
}

// runCommand is the default Runner. The path comes from <data>/bin or a PATH
// lookup of a fixed tool name, never from user input, and no shell is used.
// On timeout or cancellation the tool (and, on Unix, its process group) is
// killed and the call returns within versionWaitDelay, even when a process
// the tool started still holds stdout open.
func runCommand(ctx context.Context, path string, envKeys []string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // G204: fixed tool path, no shell
	extra := make([]string, 0, len(envKeys))
	for _, key := range envKeys {
		if value, ok := os.LookupEnv(key); ok {
			extra = append(extra, key+"="+value)
		}
	}
	cmd.Env = childenv.Environment(extra)
	cmd.WaitDelay = versionWaitDelay
	killProcessGroupOnCancel(cmd)
	return cmd.Output()
}
