package routefront

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// open returns the address of a visit whose connections all lead to server.
func open(t *testing.T, front *Front, server *httptest.Server, change func(*ports.RouteVisit)) (*url.URL, func()) {
	t.Helper()
	visit := ports.RouteVisit{
		Dial: func(ctx context.Context, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
		},
		Plain: roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("X-Hop") != "" {
				t.Error("a header of this connection was passed on")
			}
			r.URL.Host = server.Listener.Addr().String()
			return http.DefaultTransport.RoundTrip(r)
		}),
	}
	if change != nil {
		change(&visit)
	}
	address, done, err := front.Open(visit)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	if host := parsed.Hostname(); host != "127.0.0.1" || parsed.Scheme != "http" {
		t.Errorf("address = %s://%s", parsed.Scheme, host)
	}
	return parsed, done
}

func client(proxy *url.URL, server *httptest.Server) *http.Client {
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(proxy)
	if transport.TLSClientConfig != nil {
		transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		transport.TLSClientConfig.ServerName = "example.com" // a name of the test certificate
	}
	return &http.Client{Transport: transport, Timeout: 10 * time.Second}
}

func fetch(t *testing.T, client *http.Client, address string) (int, string, error) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Connection", "X-Hop")
	request.Header.Set("X-Hop", "1")
	response, err := client.Do(request)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	return response.StatusCode, string(body), err
}

func site() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "at "+r.URL.Path) }) // #nosec G705 -- a test server
}

func TestCarriesBothForms(t *testing.T) {
	front := &Front{}
	defer func() { _ = front.Close() }()
	secure, plain := httptest.NewTLSServer(site()), httptest.NewServer(site())
	defer secure.Close()
	defer plain.Close()
	proxy, done := open(t, front, secure, nil)
	defer done()
	if _, body, err := fetch(t, client(proxy, secure), "https://video.example.org/a"); err != nil || body != "at /a" {
		t.Errorf("https: %q, %v", body, err)
	}
	proxy, done = open(t, front, plain, nil)
	defer done()
	if status, body, err := fetch(t, client(proxy, plain), "http://video.example.org/b"); err != nil || status != 200 || body != "at /b" {
		t.Errorf("http: %d %q, %v", status, body, err)
	}
}

func TestOnlyWhoKnowsTheLoginGetsIn(t *testing.T) {
	front := &Front{}
	defer func() { _ = front.Close() }()
	server := httptest.NewServer(site())
	defer server.Close()
	proxy, done := open(t, front, server, nil)
	other, otherDone := open(t, front, server, nil)
	defer otherDone()
	password, _ := proxy.User.Password()
	otherPassword, _ := other.User.Password()
	if password == otherPassword || len(password) < 32 {
		t.Errorf("passwords %q and %q", password, otherPassword)
	}
	for name, login := range map[string]*url.Userinfo{
		"none":          nil,
		"wrong":         url.UserPassword(proxy.User.Username(), "wrong"),
		"another visit": url.UserPassword(proxy.User.Username(), otherPassword),
	} {
		stranger := *proxy
		stranger.User = login
		if status, _, _ := fetch(t, client(&stranger, server), "http://video.example.org/"); status != http.StatusProxyAuthRequired {
			t.Errorf("%s: status %d", name, status)
		}
	}
	done()
	if status, _, _ := fetch(t, client(proxy, server), "http://video.example.org/"); status != http.StatusProxyAuthRequired {
		t.Errorf("after the visit: status %d", status)
	}
}

func TestLimitsOfAVisit(t *testing.T) {
	front := &Front{}
	defer func() { _ = front.Close() }()
	secure := httptest.NewTLSServer(site())
	defer secure.Close()
	proxy, done := open(t, front, secure, func(v *ports.RouteVisit) { v.Plain, v.OnlyPort = nil, "443" })
	defer done()
	if status, _, _ := fetch(t, client(proxy, secure), "http://video.example.org/"); status != http.StatusForbidden {
		t.Errorf("without TLS: status %d", status)
	}
	if _, _, err := fetch(t, client(proxy, secure), "https://video.example.org:8443/"); err == nil {
		t.Error("another port was allowed")
	}
	if _, body, err := fetch(t, client(proxy, secure), "https://video.example.org/"); err != nil || body != "at /" {
		t.Errorf("https: %q, %v", body, err)
	}
}

func TestAFailedRouteIsABadGateway(t *testing.T) {
	front := &Front{}
	defer func() { _ = front.Close() }()
	server := httptest.NewServer(site())
	defer server.Close()
	failure := errors.New("the password secret is wrong")
	proxy, done := open(t, front, server, func(v *ports.RouteVisit) {
		v.Dial = func(context.Context, string) (net.Conn, error) { return nil, failure }
		v.Plain = roundTrip(func(*http.Request) (*http.Response, error) { return nil, failure })
	})
	defer done()
	status, body, err := fetch(t, client(proxy, server), "http://video.example.org/")
	if status != http.StatusBadGateway || strings.Contains(body, "secret") || err != nil {
		t.Errorf("http: %d %q %v", status, body, err)
	}
	if _, _, err := fetch(t, client(proxy, server), "https://video.example.org/"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("https: %v", err)
	}
}

// TestTheEndOfAVisitCutsItsConnections: a route that is given back carries nothing more.
func TestTheEndOfAVisitCutsItsConnections(t *testing.T) {
	front := &Front{}
	defer func() { _ = front.Close() }()
	began := make(chan struct{})
	endless := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "a")
		_ = http.NewResponseController(w).Flush()
		began <- struct{}{}
		<-r.Context().Done()
	}))
	endless.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	endless.StartTLS()
	defer endless.Close()
	proxy, done := open(t, front, endless, nil)
	result := make(chan error, 1)
	go func() {
		_, _, err := fetch(t, client(proxy, endless), "https://video.example.org/")
		result <- err
	}()
	<-began
	done()
	select {
	case err := <-result:
		if err == nil {
			t.Error("the answer counts as whole")
		}
	case <-time.After(5 * time.Second):
		t.Error("the connection goes on")
	}
}
