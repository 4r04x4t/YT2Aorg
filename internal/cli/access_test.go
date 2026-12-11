package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type fakeAccessService struct {
	proxies        []domain.Proxy
	sessions       []domain.CookieSession
	sessionListErr error
	savedProxy     domain.Proxy
	imported       domain.CookieSession
	cookieData     []byte
	removedID      string
	closed         bool
	proxyListErr   error
	proxyTestErr   error
	testedProxyID  string
	listedOwner    int64
	recoveredKind  string
	recoveredID    string
	recoveredOwner int64
}

const fakeAccessProxyURL = "https://private-user:very-secret@proxy.example:8443" //nolint:gosec // G101: test marker

func (s *fakeAccessService) SaveProxy(_ context.Context, proxy domain.Proxy) error {
	s.savedProxy = proxy
	return nil
}

func (s *fakeAccessService) ListProxies(_ context.Context, filter domain.ProxyFilter) ([]domain.Proxy, error) {
	s.listedOwner = filter.UserID
	return s.proxies, s.proxyListErr
}

func (s *fakeAccessService) RemoveProxy(_ context.Context, id string, _ int64) error {
	s.removedID = id
	return nil
}

func (s *fakeAccessService) TestProxy(_ context.Context, id string, _ int64) error {
	s.testedProxyID = id
	return s.proxyTestErr
}

func (s *fakeAccessService) ImportSession(
	_ context.Context,
	session domain.CookieSession,
	cookies []byte,
) (domain.CookieSession, error) {
	s.imported = session
	s.cookieData = append([]byte(nil), cookies...)
	session.ID = "session-id"
	return session, nil
}

func (s *fakeAccessService) ListSessions(_ context.Context, filter domain.SessionFilter) ([]domain.CookieSession, error) {
	s.listedOwner = filter.UserID
	return s.sessions, s.sessionListErr
}

func (s *fakeAccessService) RecoverLegacy(_ context.Context, kind, id string, owner int64) error {
	s.recoveredKind, s.recoveredID, s.recoveredOwner = kind, id, owner
	return nil
}

func TestLegacyAccessRecoveryRequiresExplicitOwner(t *testing.T) {
	for _, kind := range []string{"proxies", "sessions"} {
		t.Run(kind, func(t *testing.T) {
			service := &fakeAccessService{}
			deps := accessHarness(service, nil)
			if code, _, _ := runWith(t, deps, kind, "list", "--legacy"); code != ExitOK || service.listedOwner != domain.LegacyAccessOwner {
				t.Fatal("legacy listing was not scoped to quarantined records")
			}
			if code, _, _ := runWith(t, deps, kind, "recover-legacy", "old-id"); code != ExitError {
				t.Fatal("recovery without explicit owner succeeded")
			}
			if code, _, _ := runWith(t, deps, kind, "recover-legacy", "old-id", "--owner", "telegram-1"); code != ExitOK ||
				service.recoveredOwner != 1 || service.recoveredID != "old-id" {
				t.Fatal("explicit Telegram recovery failed")
			}
			if code, _, _ := runWith(t, deps, kind, "recover-legacy", "old-id", "--owner", "local"); code != ExitOK ||
				service.recoveredOwner != domain.LocalAccessOwner {
				t.Fatal("explicit local recovery failed")
			}
			if code, _, _ := runWith(t, deps, kind, "recover-legacy", "old-id", "--owner", "other"); code != ExitError {
				t.Fatal("recovery accepted an unrelated owner")
			}
		})
	}
}

func (s *fakeAccessService) RemoveSession(_ context.Context, id string, _ int64) error {
	s.removedID = id
	return nil
}

func (s *fakeAccessService) Close() error {
	s.closed = true
	return nil
}

func accessHarness(service *fakeAccessService, prompt *fakePrompt) Deps {
	deps := Deps{
		Lang: "en",
		NewAccess: func(context.Context, config.Config, config.Paths) (AccessService, error) {
			return service, nil
		},
	}
	if prompt != nil {
		deps.Prompt = prompt
	}
	return deps
}

func TestProxyAddPromptsForCredentialsWithoutEchoingThem(t *testing.T) {
	service := &fakeAccessService{}
	prompt := &fakePrompt{lines: []string{"private-user"}, secrets: []string{"very-secret"}}
	code, out, errOut := runWith(t, accessHarness(service, prompt),
		"proxies", "add", "socks5h://proxy.example:1080",
		"--label", "home", "--site", "youtube.com", "--auth")
	if code != ExitOK || errOut != "" || strings.Contains(out, "very-secret") {
		t.Fatalf("code=%d out=%q stderr=%q", code, out, errOut)
	}
	if !strings.Contains(service.savedProxy.URL, "private-user:very-secret@") ||
		service.savedProxy.UserID != localAccessOwner || !service.savedProxy.Enabled {
		t.Fatalf("saved proxy = %+v", service.savedProxy)
	}
}

func TestProxyCommandsRejectCredentialArgsAndMaskList(t *testing.T) {
	service := &fakeAccessService{proxies: []domain.Proxy{{
		ID: "proxy-id", Label: "home", Site: "youtube.com", Enabled: true,
		URL: fakeAccessProxyURL,
	}}}
	code, _, errOut := runWith(t, accessHarness(service, nil),
		"proxies", "add", "https://user:very-secret@proxy.example:8443", "--label", "home")
	if code != ExitError || !strings.Contains(errOut, "without credentials") {
		t.Fatalf("credential argument: code=%d stderr=%q", code, errOut)
	}
	code, out, errOut := runWith(t, accessHarness(service, nil), "proxies", "list")
	if code != ExitOK || errOut != "" || strings.Contains(out, "very-secret") ||
		!strings.Contains(out, "redacted@proxy.example") {
		t.Fatalf("masked proxy list: code=%d out=%q stderr=%q", code, out, errOut)
	}
}

func TestProxyTestUsesOwnerScopedService(t *testing.T) {
	service := &fakeAccessService{}
	code, out, errOut := runWith(t, accessHarness(service, nil), "proxies", "test", "proxy-id")
	if code != ExitOK || errOut != "" || service.testedProxyID != "proxy-id" ||
		!strings.Contains(out, "Proxy test passed") {
		t.Fatalf("code=%d out=%q stderr=%q testedID=%q", code, out, errOut, service.testedProxyID)
	}

	service.proxyTestErr = errors.New("proxy test failed")
	code, _, errOut = runWith(t, accessHarness(service, nil), "proxies", "test", "proxy-id")
	if code != ExitError || !strings.Contains(errOut, "proxy test failed") {
		t.Fatalf("failed proxy test: code=%d stderr=%q", code, errOut)
	}
}

func TestSessionAddImportsOnlyBoundedCookieFile(t *testing.T) {
	service := &fakeAccessService{}
	cookiePath := filepath.Join(t.TempDir(), "cookies.txt")
	cookies := []byte("# Netscape HTTP Cookie File\nexample.test\tTRUE\t/\tTRUE\t0\tSID\tsecret\n")
	if err := os.WriteFile(cookiePath, cookies, 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runWith(t, accessHarness(service, nil),
		"sessions", "add", cookiePath, "--name", "personal", "--site", "youtube.com",
		"--channel", "channel-1", "--age-verified", "--member")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "session-id") ||
		strings.Contains(out, "secret") {
		t.Fatalf("code=%d out=%q stderr=%q", code, out, errOut)
	}
	if service.imported.Name != "personal" || service.imported.UserID != localAccessOwner ||
		!service.imported.AgeVerified || !service.imported.Member ||
		string(service.cookieData) != string(cookies) {
		t.Fatalf("imported session = %+v, cookies-read=%t", service.imported, len(service.cookieData) > 0)
	}
}

func TestSessionCommandsListWithoutSecretsAndCloseService(t *testing.T) {
	service := &fakeAccessService{sessions: []domain.CookieSession{{
		ID: "session-id", Name: "personal", Site: "youtube.com", AgeVerified: true,
		Cookies: []byte("very-secret"),
	}}}
	code, out, errOut := runWith(t, accessHarness(service, nil), "sessions", "list")
	if code != ExitOK || errOut != "" || strings.Contains(out, "very-secret") ||
		!strings.Contains(out, "personal") || !service.closed {
		t.Fatalf("code=%d out=%q stderr=%q closed=%t", code, out, errOut, service.closed)
	}
}

func TestAccessListEmptyAndRemoveCommands(t *testing.T) {
	service := &fakeAccessService{}
	deps := accessHarness(service, nil)
	for _, args := range [][]string{{"proxies", "list"}, {"sessions", "list"}} {
		code, out, errOut := runWith(t, deps, args...)
		if code != ExitOK || errOut != "" || !strings.Contains(out, "No ") {
			t.Errorf("%v: code=%d out=%q stderr=%q", args, code, out, errOut)
		}
	}
	for _, test := range []struct {
		args []string
		id   string
	}{
		{args: []string{"proxies", "remove", "proxy-id"}, id: "proxy-id"},
		{args: []string{"sessions", "remove", "session-id"}, id: "session-id"},
	} {
		code, _, errOut := runWith(t, deps, test.args...)
		if code != ExitOK || errOut != "" || service.removedID != test.id {
			t.Errorf("%v: code=%d stderr=%q removed=%q", test.args, code, errOut, service.removedID)
		}
	}
}

func TestAccessCommandsHandleMissingDependenciesAndInputErrors(t *testing.T) {
	code, _, errOut := runWith(t, Deps{}, "proxies", "list")
	if code != ExitError || !strings.Contains(errOut, "not available") {
		t.Fatalf("unwired access command: code=%d stderr=%q", code, errOut)
	}
	factoryErr := errors.New("access database unavailable")
	code, _, errOut = runWith(t, Deps{
		NewAccess: func(context.Context, config.Config, config.Paths) (AccessService, error) {
			return nil, factoryErr
		},
	}, "sessions", "list")
	if code != ExitError || !strings.Contains(errOut, factoryErr.Error()) {
		t.Fatalf("access factory error: code=%d stderr=%q", code, errOut)
	}
	code, _, errOut = runWith(t, accessHarness(&fakeAccessService{}, nil),
		"proxies", "add", "ftp://proxy.example", "--label", "bad")
	if code != ExitError || !strings.Contains(errOut, "scheme must be http") {
		t.Fatalf("invalid proxy URL: code=%d stderr=%q", code, errOut)
	}
	if _, err := readCookieInput(filepath.Join(t.TempDir(), "missing.txt")); err == nil {
		t.Fatal("reading a missing cookie file succeeded")
	}
	oversized := filepath.Join(t.TempDir(), "large-cookies.txt")
	if err := os.WriteFile(oversized, make([]byte, maxCookieInput+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readCookieInput(oversized); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("oversized cookie file error = %v", err)
	}
}

func TestProxyAuthRequiresSecurePromptAndSessionListPropagatesError(t *testing.T) {
	service := &fakeAccessService{sessionListErr: errors.New("session list failed")}
	code, _, errOut := runWith(t, accessHarness(service, nil),
		"proxies", "add", "http://proxy.example:8080", "--label", "home", "--auth")
	if code != ExitError || !strings.Contains(errOut, "prompt is unavailable") {
		t.Fatalf("missing secure prompt: code=%d stderr=%q", code, errOut)
	}
	code, _, errOut = runWith(t, accessHarness(service, nil), "sessions", "list")
	if code != ExitError || !strings.Contains(errOut, "session list failed") {
		t.Fatalf("session list error: code=%d stderr=%q", code, errOut)
	}
}
