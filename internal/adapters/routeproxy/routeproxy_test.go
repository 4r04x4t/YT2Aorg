package routeproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/routeproxy/proxytest"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const password = "p@ss:w%rd'"

// site is a web server that says who asks, and the names it has at the proxy.
func site(t *testing.T) (map[string]string, *[]http.Header) {
	t.Helper()
	var headers []http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers = append(headers, r.Header)
		_, _ = io.WriteString(w, "hello from "+r.Host) // #nosec G705 -- a test server
	}))
	t.Cleanup(server.Close)
	address := server.Listener.Addr().String()
	return map[string]string{"video.example.org:443": address, "video.example.org:80": address}, &headers
}

// start runs a proxy of a scheme with a login and returns the route through it.
func start(t *testing.T, scheme string, sites map[string]string, change func(*Options)) (*Proxy, *proxytest.Proxy) {
	t.Helper()
	fake := &proxytest.Proxy{Scheme: scheme, User: "u ser", Password: password, Sites: sites}
	opts := Options{Name: "home", User: "u ser", Password: password}
	if scheme == "https" {
		certified := httptest.NewUnstartedServer(nil)
		certified.StartTLS()
		t.Cleanup(certified.Close)
		fake.TLS = &tls.Config{Certificates: certified.TLS.Certificates} //nolint:gosec // G402: a test server
		pool := x509.NewCertPool()
		pool.AddCert(certified.Certificate())
		opts.TLS = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	opts.Address = fake.Start(t).URL()
	if change != nil {
		change(&opts)
	}
	route, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return route, fake
}

func schemes() []string { return []string{"http", "https", "socks5", "socks5h"} }

func get(t *testing.T, conn net.Conn) string {
	t.Helper()
	_, _ = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: video.example.org\r\nConnection: close\r\n\r\n")
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	return string(body)
}

func problem(err error) domain.RouteProblem {
	var down *domain.RouteDownError
	if !errors.As(err, &down) {
		return "not down"
	}
	return down.Troubles[0].Problem
}

func TestEveryKindGetsTheName(t *testing.T) {
	for _, scheme := range schemes() {
		t.Run(scheme, func(t *testing.T) {
			sites, headers := site(t)
			route, fake := start(t, scheme, sites, nil)
			if state, _ := route.State(); state != domain.RouteUnused {
				t.Errorf("state before the first use = %q", state)
			}
			if err := route.Ready(t.Context()); err != nil {
				t.Fatal(err)
			}
			conn, err := route.Dial(t.Context(), "video.example.org:443")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			if got := get(t, conn); got != "hello from video.example.org" {
				t.Errorf("answer = %q", got)
			}
			request, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://video.example.org/x", http.NoBody)
			response, err := route.Plain().RoundTrip(request)
			if err != nil {
				t.Fatal(err)
			}
			_ = response.Body.Close()
			// A computer that looked the name up would have sent an address.
			if want := []string{"video.example.org:443", "video.example.org:80"}; !slices.Equal(fake.Asked(), want) {
				t.Errorf("the proxy was asked for %v, want %v", fake.Asked(), want)
			}
			for _, header := range *headers {
				if header.Get("Proxy-Authorization") != "" {
					t.Error("the site got the login of the proxy")
				}
			}
			if state, _ := route.State(); state != domain.RouteUp {
				t.Errorf("state = %q", state)
			}
		})
	}
}

func TestRefusedLogin(t *testing.T) {
	for _, scheme := range schemes() {
		for name, change := range map[string]func(*Options){
			"wrong": func(o *Options) { o.Password = "wrong-" + password },
			"none":  func(o *Options) { o.User, o.Password = "", "" },
		} {
			t.Run(scheme+" "+name, func(t *testing.T) {
				sites, _ := site(t)
				route, _ := start(t, scheme, sites, change)
				_, err := route.Dial(t.Context(), "video.example.org:443")
				if problem(err) != domain.RouteLoginRefused {
					t.Errorf("error = %v", err)
				}
				if strings.Contains(fmt.Sprintf("%v %+v", err, err), password) {
					t.Error("the error holds the password")
				}
				if err := route.Ready(t.Context()); problem(err) != domain.RouteLoginRefused {
					t.Errorf("Ready forgot why: %v", err)
				}
			})
		}
	}
	t.Run("plain", func(t *testing.T) {
		sites, _ := site(t)
		route, _ := start(t, "http", sites, func(o *Options) { o.Password = "wrong" })
		request, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://video.example.org/", http.NoBody)
		if _, err := route.Plain().RoundTrip(request); problem(err) != domain.RouteLoginRefused { //nolint:bodyclose // it fails
			t.Errorf("error = %v", err)
		}
	})
}

func TestCertificateOfTheProxyIsChecked(t *testing.T) {
	sites, _ := site(t)
	route, fake := start(t, "https", sites, func(o *Options) { o.TLS = nil })
	if err := route.Ready(t.Context()); problem(err) != domain.RouteCertificate {
		t.Errorf("error = %v", err)
	}
	if len(fake.Asked()) != 0 {
		t.Error("the proxy got a request")
	}
}

func TestADeadProxyRestsAndComesBack(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	sites, _ := site(t)
	route, fake := start(t, "http", sites, func(o *Options) { o.Now = func() time.Time { return now } })
	if err := route.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	fake.Stop()
	if err := route.Ready(t.Context()); err != nil {
		t.Errorf("a proxy that has just answered was asked again: %v", err)
	}
	if _, err := route.Dial(t.Context(), "video.example.org:443"); problem(err) != domain.RouteUnreachable {
		t.Errorf("Dial = %v", err)
	}
	if state, why := route.State(); state != domain.RouteDown || why != domain.RouteUnreachable {
		t.Errorf("state = %q, %q", state, why)
	}
	longest := time.Duration(0)
	for range 10 {
		now = route.until.Add(time.Millisecond)
		if err := route.Ready(t.Context()); err == nil {
			t.Fatal("a dead proxy is ready")
		}
		if wait := route.until.Sub(now); wait > longest {
			longest = wait
		}
	}
	if longest < longestWait || longest > longestWait*6/5+time.Second {
		t.Errorf("longest wait = %v", longest)
	}
	sites2, _ := site(t)
	again := (&proxytest.Proxy{Scheme: "http", Sites: sites2}).Start(t)
	route.host = again.Host()
	if err := route.Ready(t.Context()); err == nil {
		t.Error("it was not left alone")
	}
	now = route.until.Add(time.Millisecond)
	if err := route.Ready(t.Context()); err != nil {
		t.Errorf("after the wait: %v", err)
	}
}

func TestOneDeadSiteIsNotTheProxy(t *testing.T) {
	for _, scheme := range []string{"http", "socks5"} {
		sites, _ := site(t)
		route, _ := start(t, scheme, sites, nil)
		for range 5 {
			if _, err := route.Dial(t.Context(), "gone.example.org:443"); err == nil || errors.Is(err, domain.ErrRouteDown) {
				t.Fatalf("%s: one dead site: %v", scheme, err)
			}
		}
		conn, err := route.Dial(t.Context(), "video.example.org:443")
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
		for i, name := range []string{"a", "b", "c"} {
			_, err := route.Dial(t.Context(), name+".example.org:443")
			if down := errors.Is(err, domain.ErrRouteDown); down != (i == 2) {
				t.Errorf("%s: after %d different sites: %v", scheme, i+1, err)
			}
		}
	}
}

func TestAStopIsNotTheProxysFault(t *testing.T) {
	sites, _ := site(t)
	route, _ := start(t, "http", sites, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := route.Dial(ctx, "video.example.org:443"); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v", err)
	}
	if state, _ := route.State(); state == domain.RouteDown {
		t.Error("the proxy counts as down")
	}
}

func TestNewRefuses(t *testing.T) {
	for _, address := range []string{"ftp://proxy.example:1", "http://user:secret@proxy.example:1", "http://", "socks4://proxy.example"} {
		parsed, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := New(Options{Address: parsed}); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("New(%q) = %v", address, err)
		}
	}
	parsed, _ := url.Parse("socks5h://proxy.example")
	if route, err := New(Options{Address: parsed}); err != nil || route.Via() != "proxy.example:1080" {
		t.Errorf("default port: %v", err)
	}
}
