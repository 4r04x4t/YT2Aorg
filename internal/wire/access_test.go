package wire

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestAccessServiceLifecycle(t *testing.T) {
	service := newAccessServiceForTest(t)

	session, err := service.ImportSession(t.Context(), domain.CookieSession{
		Name: "personal", Site: "youtube.com", UserID: 7,
	}, []byte(".example.test\tTRUE\t/\tTRUE\t0\tSID\tsecret\n"))
	if err != nil || session.ID == "" {
		t.Fatalf("ImportSession = %+v, %v", session, err)
	}

	sessions, err := service.ListSessions(t.Context(), domain.SessionFilter{UserID: 7})
	if err != nil || len(sessions) != 1 || sessions[0].ID != session.ID {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}

	if err := service.RemoveSession(t.Context(), session.ID, 7); err != nil {
		t.Fatal(err)
	}
}

func TestAccessProxyLifecycle(t *testing.T) {
	service := newAccessServiceForTest(t)
	proxy := domain.Proxy{
		Label: "local", URL: "http://proxy.example:8080", Site: "youtube.com",
		UserID: 7, Enabled: true,
	}
	if err := service.SaveProxy(t.Context(), proxy); err != nil {
		t.Fatal(err)
	}
	proxies, err := service.ListProxies(t.Context(), domain.ProxyFilter{UserID: 7})
	if err != nil || len(proxies) != 1 || proxies[0].ID == "" {
		t.Fatalf("proxies = %+v, %v", proxies, err)
	}
	var testedURL string
	service.proxyTest = func(_ context.Context, raw string) error {
		testedURL = raw
		return nil
	}
	if err := service.TestProxy(t.Context(), proxies[0].ID, 7); err != nil || testedURL != proxy.URL {
		t.Fatalf("TestProxy error=%v url=%q", err, testedURL)
	}
	if err := service.TestProxy(t.Context(), proxies[0].ID, 8); !errors.Is(err, domain.ErrAccessNotFound) {
		t.Fatalf("TestProxy other owner error = %v", err)
	}
	proxy.ID = proxies[0].ID
	proxy.Enabled = false
	if err := service.SaveProxy(t.Context(), proxy); err != nil {
		t.Fatal(err)
	}
	if err := service.TestProxy(t.Context(), proxies[0].ID, 7); !errors.Is(err, domain.ErrAccessNotFound) {
		t.Fatalf("TestProxy disabled proxy error = %v", err)
	}
	if err := service.RemoveProxy(t.Context(), proxies[0].ID, 7); err != nil {
		t.Fatal(err)
	}
}

func newAccessServiceForTest(t *testing.T) *accessService {
	t.Helper()
	sys, home := testSystem(t)
	w := &wiring{sys: sys}
	paths := config.Paths{Config: filepath.Join(home, "config"), Data: filepath.Join(home, "data")}
	if err := w.EnsureSecretKey(t.Context(), paths); err != nil {
		t.Fatal(err)
	}
	service, err := w.newAccessService(t.Context(), config.Config{}, paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	return service
}

func TestProbeProxyTargetUsesProxyAndSanitizesFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Host != "www.youtube.com" || request.URL.Path != "/generate_204" {
			t.Errorf("proxy request target = %s", request.URL)
		}
		writer.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	if err := probeProxyTarget(t.Context(), server.URL, "http://www.youtube.com/generate_204"); err != nil {
		t.Fatal(err)
	}

	failure := probeProxyTarget(t.Context(), "http://user:secret@127.0.0.1:0", "http://www.youtube.com/generate_204")
	if failure == nil || strings.Contains(failure.Error(), "secret") {
		t.Fatalf("connection failure = %v", failure)
	}
	if err := probeProxyTarget(t.Context(), "file:///tmp/proxy", "http://www.youtube.com/generate_204"); err == nil {
		t.Fatal("invalid proxy URL was accepted")
	}
	if err := probeProxy(t.Context(), "file:///tmp/proxy"); err == nil {
		t.Fatal("default proxy probe accepted an invalid URL")
	}

	unexpected := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
	}))
	defer unexpected.Close()
	if err := probeProxyTarget(t.Context(), unexpected.URL, "http://www.youtube.com/generate_204"); err == nil {
		t.Fatal("unexpected proxy response status was accepted")
	}
	if err := probeProxyTarget(t.Context(), server.URL, "http://[::1"); err == nil {
		t.Fatal("invalid probe target was accepted")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := probeProxyTarget(cancelled, server.URL, "http://www.youtube.com/generate_204"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled proxy probe error = %v", err)
	}
}
