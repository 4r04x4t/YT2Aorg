//go:build integration

package ytdlp

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/secretbox"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sessionfile"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// renewingSite shows its page only after a login and renews the login with every
// answer.
type renewingSite struct {
	mu     sync.Mutex
	valid  string
	visits []string // the logins that were sent for the page
}

func (s *renewingSite) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sent, err := req.Cookie("sid")
	if err != nil || sent.Value != s.valid {
		http.Error(w, "please log in", http.StatusForbidden)
		return
	}
	if filepath.Ext(req.URL.Path) == ".mp4" {
		w.Header().Set("Content-Type", "video/mp4")
		return
	}
	s.visits = append(s.visits, sent.Value)
	s.valid += "+"
	http.SetCookie(w, &http.Cookie{Name: "sid", Value: s.valid, Path: "/", MaxAge: 86400, HttpOnly: true}) // #nosec G124 -- plain HTTP on loopback
	_, _ = w.Write([]byte(`<html><title>Only with a login</title><video><source src="/v.mp4" type="video/mp4"></video></html>`))
}

// storedLogin opens a job database in dir and stores the login in it.
func storedLogin(t *testing.T, dir, value string) (*access.Vault, domain.SessionRef) {
	t.Helper()
	store, err := sqlstore.Open(t.Context(), filepath.Join(dir, "jobs.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	box := &secretbox.KeyFile{Path: filepath.Join(dir, "secret.key")}
	sealed, err := box.Seal([]byte("# Netscape HTTP Cookie File\n127.0.0.1\tFALSE\t/\tFALSE\t1893456000\tsid\t" + value + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := store.PutSession(t.Context(), domain.SealedSession{
		Session: domain.Session{Name: "main", Site: "127.0.0.1", Owner: domain.OwnerOf(7)}, Secret: sealed, Import: "i",
	})
	if err != nil {
		t.Fatal(err)
	}
	return &access.Vault{Sessions: store, Box: box}, session.Ref()
}

// TestIntegrationLoopbackStoredSession takes a login from the database to the
// real yt-dlp and back: the site shows its page only after a login and renews
// the login with every answer. It needs no network.
func TestIntegrationLoopbackStoredSession(t *testing.T) {
	program, err := exec.LookPath("yt-dlp")
	if err != nil {
		t.Skip("yt-dlp is not installed")
	}
	pages := &renewingSite{valid: "first-login-value"}
	site := httptest.NewServer(pages)
	defer site.Close()

	dir := t.TempDir()
	database := filepath.Join(dir, "jobs.sqlite")
	vault, session := storedLogin(t, dir, "first-login-value")
	work := filepath.Join(dir, "work")
	runner := New(Options{
		Binary: program, TempDir: t.TempDir(), Sessions: sessionfile.New(vault, work, func(err error) { t.Error(err) }),
	})

	page := site.URL + "/watch"
	if _, err := runner.Probe(t.Context(), page, domain.FetchOptions{}); err == nil {
		t.Fatal("the page is shown without a login")
	}
	for range 2 { // the second call only works with the login that the first one brought back
		info, err := runner.Probe(t.Context(), page, domain.FetchOptions{Session: session})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(info.Title, "Only with a login") {
			t.Errorf("title = %q", info.Title)
		}
	}
	if visits := pages.visits; len(visits) != 2 || visits[1] == visits[0] {
		t.Errorf("logins sent: %q", visits)
	}
	loan, err := vault.Lend(t.Context(), session)
	if err != nil || !strings.Contains(string(loan.Cookies), "first-login-value++") {
		t.Errorf("the renewed login was not stored: %v", err)
	}
	assertNoEntries(t, work)
	for _, path := range []string{database, database + "-wal"} {
		if raw, err := os.ReadFile(path); err == nil && strings.Contains(string(raw), "login-value") { //nolint:gosec // test file
			t.Errorf("%s holds the login in the clear", path)
		}
	}
}

// encryptedStream is a finished HLS video that needs a login, encrypted with method.
func encryptedStream(method, login string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if sent, err := req.Cookie("sid"); err != nil || sent.Value != login {
			http.Error(w, "please log in", http.StatusForbidden)
			return
		}
		switch filepath.Ext(req.URL.Path) {
		case ".m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = fmt.Fprintf(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:2\n#EXT-X-KEY:METHOD=%s,URI=\"/k.key\"\n#EXTINF:2,\n/s0.ts\n#EXT-X-ENDLIST\n", method)
		case ".key":
			_, _ = w.Write([]byte("0123456789abcdef"))
		default:
			_, _ = w.Write(make([]byte, 1504))
		}
	})
}

// TestIntegrationLoopbackLoginNotInArguments downloads finished HLS videos that
// yt-dlp would hand to ffmpeg, together with the cookies.
func TestIntegrationLoopbackLoginNotInArguments(t *testing.T) {
	program, err := exec.LookPath("yt-dlp")
	if err != nil {
		t.Skip("yt-dlp is not installed")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("needs ffmpeg and a shell")
	}
	const secret = "s3cr3t-login-value"
	for _, tt := range []struct {
		method string
		want   error
	}{{"AES-128", nil}, {"SAMPLE-AES", domain.ErrLoginExposed}} {
		t.Run(tt.method, func(t *testing.T) {
			site := httptest.NewServer(encryptedStream(tt.method, secret))
			defer site.Close()
			dir := t.TempDir()
			cookies, log, bin := filepath.Join(dir, "cookies.txt"), filepath.Join(dir, "arguments"), filepath.Join(dir, "bin")
			if err := os.WriteFile(cookies, []byte("# Netscape HTTP Cookie File\n127.0.0.1\tFALSE\t/\tFALSE\t1893456000\tsid\t"+secret+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\necho \"$*\" >> '" + log + "'\nexec '" + ffmpeg + "' \"$@\"\n"
			if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: a program
				t.Fatal(err)
			}
			runner := New(Options{Binary: program, TempDir: filepath.Join(dir, "private"), Env: []string{"PATH=" + bin + ":" + os.Getenv("PATH")}})
			_, err := runner.Download(t.Context(), site.URL+"/v.m3u8", filepath.Join(dir, "video"), domain.FetchOptions{CookiesFile: cookies})
			raw, _ := os.ReadFile(log) // #nosec G304 -- a file of this test
			seen := strings.Contains(string(raw), secret)
			if tt.want != nil {
				// yt-dlp is stopped when it announces ffmpeg. Whether ffmpeg has
				// begun by then is a matter of milliseconds.
				t.Logf("%v; ffmpeg had begun: %t", err, seen)
				if !errors.Is(err, tt.want) {
					t.Errorf("err = %v, want %v", err, tt.want)
				}
				return
			}
			if seen || errors.Is(err, domain.ErrLoginExposed) {
				t.Errorf("the login is an argument of ffmpeg: %t, %v", seen, err)
			}
		})
	}
}
