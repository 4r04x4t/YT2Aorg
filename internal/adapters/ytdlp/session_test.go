package ytdlp

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	secretProxy    = "http://user:s3cretPassw0rd@proxy.example:8080" //nolint:gosec // G101: fake credentials under test
	secretPassword = "s3cretPassw0rd"
)

// withCfgPlaceholder replaces the random config file path after
// --config-locations with "<cfg>".
func withCfgPlaceholder(args []string) []string {
	out := slices.Clone(args)
	for i, a := range out {
		if a == "--" {
			break
		}
		if a == "--config-locations" && i+1 < len(out) {
			out[i+1] = "<cfg>"
		}
	}
	return out
}

func assertNoEntries(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("temporary config files left behind: %v", entries)
	}
}

// TestProxyNeverInArgv checks that a proxy URL, which may hold a password, is
// handed to yt-dlp in a private config file and never on the command line,
// where other local users can read it.
func TestProxyNeverInArgv(t *testing.T) {
	opts := domain.FetchOptions{Proxy: secretProxy}
	calls := map[string]func(*Runner) error{
		"entries": func(r *Runner) error {
			_, err := r.Entries(context.Background(), "https://www.youtube.com/@jawed", opts)
			return err
		},
		"probe": func(r *Runner) error {
			_, err := r.Probe(context.Background(), videoURL, opts)
			return err
		},
		"download": func(r *Runner) error {
			_, err := r.Download(context.Background(), videoURL, t.TempDir(), opts)
			return err
		},
	}
	resp := fakeResponse{
		Stdout: tinyInfo,
		Files:  map[string]string{"jNQXAC9IVRw.info.json": tinyInfo, "jNQXAC9IVRw.webm": "media"},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			tmp := t.TempDir()
			r, f := newFake(t, fakeConfig{Default: resp}, Options{TempDir: tmp})
			if err := call(r); err != nil {
				t.Fatal(err)
			}
			args := f.calls()
			if len(args) != 1 {
				t.Fatalf("calls = %q", args)
			}
			for _, a := range args[0] {
				if strings.Contains(a, secretPassword) {
					t.Errorf("argv element %q contains the proxy password", a)
				}
			}
			cfgs := f.configs()
			if len(cfgs) != 1 {
				t.Fatalf("config files = %+v, want one", cfgs)
			}
			if got, want := cfgs[0].Content, "--proxy '"+secretProxy+"'\n"; got != want {
				t.Errorf("config = %q, want %q", got, want)
			}
			if !filepath.IsAbs(cfgs[0].Path) || filepath.Dir(cfgs[0].Path) != tmp {
				t.Errorf("config path = %q, want an absolute path in %q", cfgs[0].Path, tmp)
			}
			if runtime.GOOS != "windows" && cfgs[0].Mode != 0o600 {
				t.Errorf("config mode = %v, want 0600", cfgs[0].Mode)
			}
			assertNoEntries(t, tmp)
		})
	}
}

func TestProxyConfigRemovedOnFailure(t *testing.T) {
	tmp := t.TempDir()
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Stderr: "ERROR: boom\n", Exit: 1}}, Options{TempDir: tmp})
	if _, err := r.Probe(context.Background(), videoURL, domain.FetchOptions{Proxy: secretProxy}); err == nil {
		t.Fatal("Probe succeeded, want error")
	}
	if len(f.configs()) != 1 {
		t.Errorf("config files = %+v, want one", f.configs())
	}
	assertNoEntries(t, tmp)
}

func TestProxyCleanupFailurePreservesProcessError(t *testing.T) {
	for _, tc := range []struct {
		name string
		exit int
	}{
		{name: "successful process"},
		{name: "failed process", exit: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			r, _ := newFake(t, fakeConfig{Default: fakeResponse{
				Stdout: tinyInfo, Stderr: "ERROR: process-marker", Exit: tc.exit,
				BreakConfigCleanup: true,
			}}, Options{TempDir: tmp})
			_, err := r.Probe(context.Background(), videoURL, domain.FetchOptions{Proxy: secretProxy})
			if err == nil || !strings.Contains(err.Error(), "remove private yt-dlp config") {
				t.Fatalf("cleanup error = %v", err)
			}
			if strings.Contains(err.Error(), tmp) || strings.Contains(err.Error(), secretPassword) {
				t.Fatalf("cleanup error leaks a path or secret: %v", err)
			}
			if tc.exit != 0 && !strings.Contains(err.Error(), "process-marker") {
				t.Fatalf("process error lost: %v", err)
			}
		})
	}
}

func TestDownloaderErrorsRedactCookiePathAndProxyHost(t *testing.T) {
	cookiePath := filepath.Join(t.TempDir(), "cookies.txt")
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{
		Exit: 1, Stderr: "ERROR: proxy.example:8080\n", StderrArg: "--cookies",
	}}, Options{})
	_, err := r.Probe(t.Context(), videoURL, domain.FetchOptions{
		CookiesFile: cookiePath, Proxy: "http://proxy.example:8080",
	})
	if err == nil || strings.Contains(err.Error(), cookiePath) || strings.Contains(err.Error(), "proxy.example") {
		t.Fatalf("downloader error exposed private data: %v", err)
	}
}

func TestCookieDataIsPrivateRuntimeOnlyAndCleaned(t *testing.T) {
	tmp := t.TempDir()
	cookies := []byte("# Netscape HTTP Cookie File\nexample.test\tTRUE\t/\tTRUE\t0\tSID\tcookie-secret\n")
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}}, Options{TempDir: tmp})
	if _, err := r.Probe(context.Background(), videoURL, domain.FetchOptions{CookieData: cookies}); err != nil {
		t.Fatal(err)
	}
	args := f.calls()[0]
	cookiePath := ""
	for i, arg := range args {
		if strings.Contains(arg, "cookie-secret") {
			t.Fatalf("cookie content appeared in argv: %q", args)
		}
		if arg == "--cookies" && i+1 < len(args) {
			cookiePath = args[i+1]
		}
	}
	if cookiePath == "" || !filepath.IsAbs(cookiePath) {
		t.Fatalf("cookie argument path = %q", cookiePath)
	}
	if _, err := os.Stat(cookiePath); !os.IsNotExist(err) {
		t.Fatalf("temporary cookie file remains after yt-dlp call: %v", err)
	}
	assertNoEntries(t, tmp)
}

func TestCookieDataIsRedactedFromDownloaderErrors(t *testing.T) {
	tmp := t.TempDir()
	const secret = "cookie-value-marker"
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stderr: "ERROR: " + secret, Exit: 1}}, Options{TempDir: tmp})
	_, err := r.Probe(context.Background(), videoURL, domain.FetchOptions{
		CookieData: []byte("example.test\tTRUE\t/\tTRUE\t0\tSID\t" + secret + "\n"),
	})
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("Probe error = %v, want redacted cookie value", err)
	}
	assertNoEntries(t, tmp)
}

func TestProxyConfigCreateError(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}}, Options{TempDir: missing})
	_, err := r.Probe(context.Background(), videoURL, domain.FetchOptions{Proxy: secretProxy})
	if err == nil {
		t.Fatal("Probe succeeded, want error")
	}
	if strings.Contains(err.Error(), secretPassword) {
		t.Errorf("error leaks the proxy password: %v", err)
	}
	if len(f.calls()) != 0 {
		t.Errorf("yt-dlp ran without its config: %q", f.calls())
	}
}

func TestNoConfigWithoutProxy(t *testing.T) {
	tmp := t.TempDir()
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}}, Options{TempDir: tmp})
	if _, err := r.Probe(context.Background(), videoURL, domain.FetchOptions{}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(f.calls()[0], "--config-locations") {
		t.Errorf("args = %q, want no --config-locations", f.calls()[0])
	}
}

func TestPerJobSleepRequestsOverridesGlobalRate(t *testing.T) {
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}},
		Options{ExtraArgs: []string{"--sleep-requests", "1"}})
	_, err := r.Probe(context.Background(), videoURL, domain.FetchOptions{SleepRequests: 2500 * time.Millisecond})
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	args := f.calls()[0]
	const want = "--sleep-requests"
	first, last := -1, -1
	for i, arg := range args {
		if arg == want {
			if first == -1 {
				first = i
			}
			last = i
		}
	}
	if first == -1 || last == first || args[last+1] != "2.5" {
		t.Fatalf("per-job sleep did not override global args: %q", args)
	}
}

func TestConfigQuote(t *testing.T) {
	tests := []struct{ in, want string }{
		{"", "''"},
		{"http://p:8080", "'http://p:8080'"},
		{"socks5://u:p'w#d x@h:1", `'socks5://u:p'"'"'w#d x@h:1'`},
		{`a\b"c`, `'a\b"c'`},
	}
	for _, tt := range tests {
		if got := configQuote(tt.in); got != tt.want {
			t.Errorf("configQuote(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
