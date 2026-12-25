package twitchchat

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// inventedToken stands for the login of nobody.
const inventedToken = "inventedtoken0123456789abcdefg"

func cookiesFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cookies.txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const loginFile = "# Netscape HTTP Cookie File\n" +
	".example.com\tTRUE\t/\tTRUE\t0\tauth-token\tothersite\n" +
	".twitch.tv\tTRUE\t/\tTRUE\t0\tlogin\texampleviewer\n" +
	".twitch.tv\tTRUE\t/\tTRUE\t0\tauth-token\t" + inventedToken + "\n"

// The login is for videos that are themselves not for everybody. The caller knows
// which are; the metadata of a public one may have been read with a login.
func TestLoginOnlyForClosedVideos(t *testing.T) {
	for closed, want := range map[bool]string{false: "", true: "OAuth " + inventedToken} {
		s := newSite(t, evenly(100, 3))
		_, err := s.fetch(t, func(r *ports.ChatReplayRequest) {
			r.Closed, r.Info.Availability, r.Fetch.CookiesFile = closed, "subscriber_only", cookiesFile(t, loginFile)
		})
		if err != nil || len(s.headers) != 2 {
			t.Fatalf("closed %v: %v", closed, err)
		}
		for _, header := range s.headers {
			if header.Get("Authorization") != want || header.Get("Cookie") != "" {
				t.Errorf("closed %v: headers %v", closed, header)
			}
		}
	}
}

// lentLogin is the only stored login. It counts how often its file was opened and
// given back.
type lentLogin struct {
	path         string
	err          error
	opened, done int
}

func (l *lentLogin) Open(_ context.Context, ref domain.SessionRef) (string, func(), error) {
	if l.opened++; l.err != nil || ref.ID != "s1" {
		return "", nil, errors.Join(l.err, domain.ErrSessionNotFound)
	}
	return l.path, func() { l.done++ }, nil
}

func TestStoredLogin(t *testing.T) {
	stored := domain.SessionRef{ID: "s1", Owner: domain.OwnerOf(7)}
	for name, tc := range map[string]struct {
		closed bool
		files  *lentLogin
		want   string
		opened int
		fails  bool
	}{
		"closed video":       {closed: true, files: &lentLogin{}, want: "OAuth " + inventedToken, opened: 1},
		"public video":       {files: &lentLogin{}},
		"cannot be opened":   {closed: true, files: &lentLogin{err: errors.New("secret key")}, opened: 1, fails: true},
		"nobody can open it": {closed: true, fails: true},
	} {
		s := newSite(t, evenly(100, 3))
		if tc.files != nil {
			tc.files.path = cookiesFile(t, loginFile)
			s.sessions = tc.files
		}
		_, err := s.fetch(t, func(r *ports.ChatReplayRequest) {
			r.Closed, r.Fetch.Session = tc.closed, stored
			if err := os.MkdirAll(r.Dir, 0o700); err != nil {
				t.Fatal(err)
			}
		})
		if (err != nil) != tc.fails || tc.fails && len(s.headers) > 0 {
			t.Errorf("%s: %v after %d requests", name, err, len(s.headers))
		}
		for _, header := range s.headers {
			if header.Get("Authorization") != tc.want {
				t.Errorf("%s: headers %v", name, header)
			}
		}
		if tc.files != nil && (tc.files.opened != tc.opened || !tc.fails && tc.files.done != tc.opened) {
			t.Errorf("%s: opened %d times, given back %d times", name, tc.files.opened, tc.files.done)
		}
	}
}

// Whoever is refused the chat of a public video would publish something that is
// not public by using the login. The file is not even opened.
func TestLoginNeverForAPublicVideo(t *testing.T) {
	s := newSite(t, evenly(100, 3))
	s.instead = between(1, 1<<30, errorOf("subscribers only"))
	got, err := s.fetch(t, func(r *ports.ChatReplayRequest) { r.Fetch.CookiesFile = filepath.Join(t.TempDir(), "missing") })
	if !errors.Is(err, ErrRefused) || got != "" {
		t.Errorf("%q, %v", got, err)
	}
	for _, header := range s.headers {
		if header.Get("Authorization") != "" {
			t.Error("the login was used")
		}
	}
}

// Neither a redirect nor an answer that repeats the login gives it away.
func TestLoginStaysSecret(t *testing.T) {
	asked := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	t.Cleanup(other.Close)
	for name, a := range map[string]*answer{
		"redirect":           {status: http.StatusTemporaryRedirect, header: map[string]string{"Location": other.URL + "/gql"}},
		"permanent redirect": {status: http.StatusPermanentRedirect, header: map[string]string{"Location": other.URL + "/gql"}},
		"invalid login":      {status: http.StatusUnauthorized, body: `{"error":"Unauthorized","status":401,"message":"The token ` + inventedToken + ` is invalid."}`},
		"error text":         errorOf("token " + inventedToken + " is invalid"),
		"service error":      errorOf("service error for " + inventedToken),
	} {
		s := newSite(t, evenly(100, 3))
		s.instead = between(1, 1<<30, a)
		got, err := s.fetch(t, func(r *ports.ChatReplayRequest) {
			r.Closed, r.Fetch.CookiesFile = true, cookiesFile(t, loginFile)
		})
		if err == nil || got != "" || strings.Contains(err.Error(), inventedToken) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		if s.headers[0].Get("Authorization") == "" {
			t.Errorf("%s: no login was sent, so this proves nothing", name)
		}
	}
	if asked {
		t.Error("another server was asked")
	}
}

func TestLoginOf(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	line := func(domain, expires, name, value string) string {
		return strings.Join([]string{domain, "TRUE", "/", "TRUE", expires, name, value}, "\t") + "\n"
	}
	for name, test := range map[string]struct{ content, want string }{
		"session cookie": {line(".twitch.tv", "0", "auth-token", "abc123"), "abc123"},
		"still valid":    {line(".twitch.tv", "1800000001", "auth-token", "abc123"), "abc123"},
		"expired":        {line(".twitch.tv", "1799999999", "auth-token", "abc123"), ""},
		"HttpOnly":       {line("#HttpOnly_.twitch.tv", "0", "auth-token", "abc123"), "abc123"},
		"host":           {line("gql.twitch.tv", "0", "auth-token", "abc123"), "abc123"},
		"Windows lines":  {strings.ReplaceAll(line("twitch.tv", "0", "auth-token", "abc123"), "\n", "\r\n"), "abc123"},
		"comment":        {"# " + line(".twitch.tv", "0", "auth-token", "abc123"), ""},
		"similar site":   {line(".nottwitch.tv", "0", "auth-token", "abc123") + line("twitch.tv.example.com", "0", "auth-token", "abc123"), ""},
		"another page":   {line("www.twitch.tv", "0", "auth-token", "abc123"), ""},
		"another cookie": {line(".twitch.tv", "0", "auth-token-secure", "abc123"), ""},
		"two headers":    {line(".twitch.tv", "0", "auth-token", "abc\rX: y"), ""},
		"empty":          {"", ""},
		"cut off":        {".twitch.tv\tTRUE\t/", ""},
	} {
		if got, err := loginOf(strings.NewReader(test.content), now); got != test.want || err != nil {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	if _, err := loginOf(strings.NewReader(strings.Repeat("x", 1<<20)), now); err == nil {
		t.Error("an endless line was accepted")
	}
}

func TestUnreadableLogin(t *testing.T) {
	s := newSite(t, evenly(100, 3))
	missing := filepath.Join(t.TempDir(), "private-name.txt")
	got, err := s.fetch(t, func(r *ports.ChatReplayRequest) {
		r.Closed, r.Fetch.CookiesFile = true, missing
		if err := os.MkdirAll(r.Dir, 0o700); err != nil {
			t.Fatal(err)
		}
	})
	if err == nil || got != "" || strings.Contains(err.Error(), "private-name") || len(s.queries) != 0 {
		t.Errorf("%q, %v, %d requests", got, err, len(s.queries))
	}
}
