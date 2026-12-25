package ytdlp

import (
	"context"
	"errors"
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

// withCfgPlaceholder replaces the random file paths after --config-locations
// and --cookies with "<cfg>" and "<cookies>".
func withCfgPlaceholder(args []string) []string {
	out := slices.Clone(args)
	for i, a := range out {
		if a == "--" {
			break
		}
		if a == "--config-locations" && i+1 < len(out) {
			out[i+1] = "<cfg>"
		}
		if a == "--cookies" && i+1 < len(out) {
			out[i+1] = "<cookies>"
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

// sessionResponse is a successful answer to the call named name.
func sessionResponse(name string) fakeResponse {
	if name == "download" {
		return downloadedVideo()
	}
	return fakeResponse{Stdout: tinyInfo}
}

const testCookies = "# Netscape HTTP Cookie File\n.example.com\tTRUE\t/\tTRUE\t0\tSID\tmarker\n"

// writeCookies creates a cookies.txt and returns its path.
func writeCookies(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cookies.txt")
	if err := os.WriteFile(path, []byte(testCookies), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// fakeUseCookies records the file named by --cookies and then overwrites it,
// as yt-dlp does with its cookie jar when it exits.
func fakeUseCookies(log, path string) error {
	if log == "" || path == "" {
		return nil
	}
	content, err := os.ReadFile(path) //nolint:gosec // test helper reads the file it was given
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	mode := os.FileMode(0)
	if st, err := os.Stat(path); err == nil { //nolint:gosec // test helper stats the file it was given
		mode = st.Mode().Perm()
	}
	if err := os.WriteFile(path, []byte("# saved by yt-dlp\n"), 0o600); err != nil { //nolint:gosec // test helper writes the file it was given
		return err
	}
	return fakeLog(log+".cookies", []string{path, string(content), mode.String()})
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
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			tmp := t.TempDir()
			r, f := newFake(t, fakeConfig{Default: sessionResponse(name)}, Options{TempDir: tmp})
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

func TestProxyConfigCreateError(t *testing.T) {
	blocked := belowFile(t)
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}}, Options{TempDir: blocked})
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

// belowFile returns a directory path that nobody can create.
func belowFile(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(file, "work")
}

// TestPrivateFilesCreateTheirDirectory: the first command on a new machine may
// be one that only lists links, before anything has made the work directory.
func TestPrivateFilesCreateTheirDirectory(t *testing.T) {
	for name, opts := range map[string]domain.FetchOptions{
		"cookies": {CookiesFile: writeCookies(t)},
		"proxy":   {Proxy: secretProxy},
	} {
		t.Run(name, func(t *testing.T) {
			work := filepath.Join(t.TempDir(), "new", "work")
			r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}}, Options{TempDir: work})
			if _, err := r.Entries(t.Context(), videoURL, opts); err != nil {
				t.Fatal(err)
			}
			st, err := os.Stat(work)
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
				t.Errorf("mode = %v, want 0700", st.Mode().Perm())
			}
			assertNoEntries(t, work)
		})
	}
}

// TestLeftoverPrivateFilesAreRemoved: a killed process cannot delete its copy
// of the session, so a later call does. A recent file may belong to a call
// that another process is just starting.
func TestLeftoverPrivateFilesAreRemoved(t *testing.T) {
	tmp := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	for name, modified := range map[string]time.Time{
		"yt2aorg-cookies-1.txt": old, "yt2aorg-ytdlp-1.conf": old,
		"yt2aorg-cookies-2.txt": time.Now(), "cookies.txt": old, "yt2aorg-video": old,
	} {
		path := filepath.Join(tmp, name)
		if err := os.WriteFile(path, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(tmp, "yt2aorg-cookies-dir.txt"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(tmp, "yt2aorg-cookies-dir.txt"), old, old); err != nil {
		t.Fatal(err)
	}
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}}, Options{TempDir: tmp})
	// The user may have removed the cookies from the configuration since.
	if _, err := r.Probe(t.Context(), videoURL, domain.FetchOptions{}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	want := []string{"cookies.txt", "yt2aorg-cookies-2.txt", "yt2aorg-cookies-dir.txt", "yt2aorg-video"}
	if !slices.Equal(names, want) {
		t.Errorf("files = %q, want %q", names, want)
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

// TestCookiesFileIsNeverHandedOut checks that yt-dlp, which rewrites the file
// given with --cookies, only ever sees a private copy that is gone afterwards.
func TestCookiesFileIsNeverHandedOut(t *testing.T) {
	calls := map[string]func(*Runner, domain.FetchOptions) error{
		"entries": func(r *Runner, opts domain.FetchOptions) error {
			_, err := r.Entries(t.Context(), videoURL, opts)
			return err
		},
		"probe": func(r *Runner, opts domain.FetchOptions) error {
			_, err := r.Probe(t.Context(), videoURL, opts)
			return err
		},
		"download": func(r *Runner, opts domain.FetchOptions) error {
			_, err := r.Download(t.Context(), videoURL, t.TempDir(), opts)
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			cookies, tmp := writeCookies(t), t.TempDir()
			if err := os.Chmod(cookies, 0o400); err != nil { //nolint:gosec // G302: read-only on purpose
				t.Fatal(err)
			}
			r, f := newFake(t, fakeConfig{Default: sessionResponse(name)}, Options{TempDir: tmp})
			if err := call(r, domain.FetchOptions{CookiesFile: cookies, Proxy: secretProxy}); err != nil {
				t.Fatal(err)
			}
			seen := f.readLog(f.log + ".cookies")
			if len(seen) != 1 {
				t.Fatalf("cookie files = %q, want one", seen)
			}
			if seen[0][0] == cookies || filepath.Dir(seen[0][0]) != tmp || !filepath.IsAbs(seen[0][0]) {
				t.Errorf("yt-dlp got %q, want an absolute path in %q", seen[0][0], tmp)
			}
			if seen[0][1] != testCookies {
				t.Errorf("copied cookies = %q, want %q", seen[0][1], testCookies)
			}
			if want := os.FileMode(0o600).String(); runtime.GOOS != "windows" && seen[0][2] != want {
				t.Errorf("copy mode = %s, want %s", seen[0][2], want)
			}
			if got, err := os.ReadFile(cookies); err != nil || string(got) != testCookies { //nolint:gosec // test file
				t.Errorf("user's cookies = %q, %v; want them unchanged", got, err)
			}
			assertNoEntries(t, tmp)
		})
	}
}

func TestCookiesCopyRemovedOnFailure(t *testing.T) {
	for name, resp := range map[string]fakeResponse{
		"yt-dlp fails": {Stderr: "ERROR: boom\n", Exit: 1},
		"cancelled":    {Sleep: "30s"},
	} {
		t.Run(name, func(t *testing.T) {
			tmp := t.TempDir()
			r, _ := newFake(t, fakeConfig{Default: resp}, Options{TempDir: tmp})
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			if _, err := r.Probe(ctx, videoURL, domain.FetchOptions{CookiesFile: writeCookies(t)}); err == nil {
				t.Fatal("Probe succeeded, want error")
			}
			assertNoEntries(t, tmp)
		})
	}
}

func TestCookiesFileProblems(t *testing.T) {
	dir := t.TempDir()
	large := filepath.Join(dir, "large.txt")
	if err := os.WriteFile(large, make([]byte, maxCookiesFile+1), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, path, tempDir, want string
	}{
		{"missing", filepath.Join(dir, "missing.txt"), "", "cookies file"},
		{"directory", dir, "", "not a regular file"},
		{"too large", large, "", "larger than"},
		{"no place for the copy", writeCookies(t), belowFile(t), "private file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			opts := Options{TempDir: tmp}
			if tt.tempDir != "" {
				opts.TempDir = tt.tempDir
			}
			r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: tinyInfo}}, opts)
			_, err := r.Probe(t.Context(), videoURL, domain.FetchOptions{CookiesFile: tt.path})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want text %q", err, tt.want)
			}
			// Only a problem of the user's file waits for the user to repair it.
			if usersFile := tt.tempDir == ""; errors.Is(err, domain.ErrCookiesFile) != usersFile {
				t.Errorf("err = %v, want ErrCookiesFile: %t", err, usersFile)
			}
			if len(f.calls()) != 0 {
				t.Error("yt-dlp ran without the cookies the user asked for")
			}
			assertNoEntries(t, tmp)
		})
	}
}
