package web

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

const publicOrigin = "https://archive.example.org"

func behindProxy(_ *fixture, deps *Deps) {
	deps.Local, deps.Origin = false, publicOrigin
	deps.Proxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")}
}

func TestNewRefusesAnOpenServer(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	for name, change := range map[string]func(*Deps){
		"nothing":        func(d *Deps) { *d = Deps{} },
		"no origin":      func(d *Deps) { d.Local, d.Proxies = false, []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")} },
		"no https":       func(d *Deps) { d.Local, d.Origin = false, publicOrigin },
		"strange origin": func(d *Deps) { d.Origin = "archive.example.org" },
		"no page":        func(d *Deps) { d.Files = fstest.MapFS{} },
	} {
		deps := f.deps
		change(&deps)
		if _, err := New(deps); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestHostNames(t *testing.T) {
	t.Parallel()

	local, public := newFixture(t), newFixture(t, func(_ *fixture, deps *Deps) { deps.Origin = publicOrigin })
	for host, allowed := range map[string][2]bool{ // without and with a public address
		"127.0.0.1:8091": {true, true}, "127.0.0.1:9": {true, true}, "localhost:8091": {true, true},
		"LOCALHOST": {true, true}, "[::1]:8091": {true, true}, "[::1]": {true, true},
		"archive.example.org": {false, true}, "archive.example.org:443": {false, true}, "Archive.Example.Org": {false, true},
		"archive.example.org:8443": {false, false}, "archive.example.org.attacker.example": {false, false},
		"attacker.example": {false, false}, "127.0.0.1.attacker.example:8091": {false, false}, "127.0.0.2": {false, false},
		"0.0.0.0:8091": {false, false}, "": {false, false}, "127.0.0.1:": {false, false},
	} {
		for at, f := range []*fixture{local, public} {
			if got := f.server.allowedHost(host); got != allowed[at] {
				t.Errorf("host %q, public=%v: %v", host, at == 1, got)
			}
		}
	}
}

func TestOnlyTheProxyMayUseThePort(t *testing.T) {
	t.Parallel()

	f := newFixture(t, behindProxy)
	for name, test := range map[string]struct {
		remote string
		proto  []string
		status int
	}{
		"proxy":           {"10.0.0.2:5000", []string{"https"}, 200},
		"proxy as IPv6":   {"[::ffff:10.0.0.2]:5000", []string{"https"}, 200},
		"plain http":      {"10.0.0.2:5000", []string{"http"}, 403},
		"not said":        {"10.0.0.2:5000", nil, 403},
		"said twice":      {"10.0.0.2:5000", []string{"https", "https"}, 403},
		"list":            {"10.0.0.2:5000", []string{"https, http"}, 403},
		"stranger":        {"203.0.113.9:5000", []string{"https"}, 403},
		"loopback":        {"127.0.0.1:5000", []string{"https"}, 403},
		"strange address": {"pipe", []string{"https"}, 403},
	} {
		request := f.nobody().request("GET", "/", nil)
		request.Host, request.RemoteAddr = "archive.example.org", test.remote
		if test.proto != nil {
			request.Header["X-Forwarded-Proto"] = test.proto
		}
		request.Header.Set("X-Forwarded-For", "10.0.0.2")
		if status := f.send(request); status != test.status {
			t.Errorf("%s = %d, want %d", name, status, test.status)
		}
	}
}

func TestSecureCookieOverHTTPS(t *testing.T) {
	t.Parallel()

	f := newFixture(t, func(_ *fixture, deps *Deps) { deps.Origin = publicOrigin })
	login := func(change func(*http.Request)) *http.Cookie {
		t.Helper()
		request := f.nobody().request("POST", "/api/v1/login", map[string]string{"token": f.link(userID)})
		change(request)
		response := f.do(request)
		if response.StatusCode != http.StatusNoContent {
			t.Fatalf("login = %d", response.StatusCode)
		}
		return response.Cookies()[0]
	}
	for name, change := range map[string]func(*http.Request){
		"host":   func(r *http.Request) { r.Host = "archive.example.org" },
		"origin": func(r *http.Request) { r.Header.Set("Origin", publicOrigin) }, // the proxy replaced the host
		"tls":    func(r *http.Request) { r.TLS = &tls.ConnectionState{} },
	} {
		cookie := login(change)
		if !cookie.Secure || !strings.HasPrefix(cookie.Name, "__Host-yt2aorg_") || cookie.Domain != "" || cookie.Path != "/" {
			t.Errorf("%s: cookie = %+v", name, cookie)
		}
		b := f.nobody()
		b.cookie, b.host = cookie, "archive.example.org"
		b.get("/api/v1/session", nil)
	}
	if cookie := login(func(*http.Request) {}); cookie.Secure {
		t.Errorf("a tunnel gets a Secure cookie: %+v", cookie)
	}
}

// testPage is a small built page.
func testPage(_ *fixture, deps *Deps) {
	deps.Files = fstest.MapFS{
		"index.html":         {Data: []byte("<!doctype html><title>x</title>")},
		"assets/_a-1234.js":  {Data: []byte(strings.Repeat("let a = 1;\n", 100))},
		"icon-192.png":       {Data: []byte("png")},
		"licenses.txt":       {Data: []byte("text")},
		"assets/unknown.bin": {Data: []byte{0}},
	}
}

func TestPage(t *testing.T) {
	t.Parallel()

	b := newFixture(t, testPage).nobody()
	index := b.do("GET", "/", nil)
	wantEqual(t, "caching", index.Header.Get("Cache-Control"), "no-cache")
	wantEqual(t, "type", index.Header.Get("Content-Type"), "text/html; charset=utf-8")
	for _, path := range []string{"/login", "/jobs/" + missingJobID, "/settings/archive-keys", "/something/else"} {
		response := b.do("GET", path, nil)
		wantEqual(t, path, response.StatusCode, http.StatusOK)
		wantEqual(t, path+": tag", response.Header.Get("ETag"), index.Header.Get("ETag"))
	}
	head := b.do("HEAD", "/", nil)
	data, _ := io.ReadAll(head.Body)
	wantEqual(t, "body of HEAD", len(data), 0)
	wantEqual(t, "length of HEAD", head.Header.Get("Content-Length"), index.Header.Get("Content-Length"))
	b.header.Set("If-None-Match", index.Header.Get("ETag"))
	wantEqual(t, "unchanged page", b.do("GET", "/", nil).StatusCode, http.StatusNotModified)
}

func TestFilesOfThePage(t *testing.T) {
	t.Parallel()

	b := newFixture(t, testPage).nobody()
	script := b.do("GET", "/assets/_a-1234.js", nil)
	wantEqual(t, "caching", script.Header.Get("Cache-Control"), assetCache)
	wantEqual(t, "compression without asking", script.Header.Get("Content-Encoding"), "")
	wantEqual(t, "type", script.Header.Get("Content-Type"), "text/javascript; charset=utf-8")
	for path, status := range map[string]int{
		"/assets/none.js": 404, "/robots.txt": 404, "/icon-192.png": 200, "/licenses.txt": 200, "/assets/unknown.bin": 200,
	} {
		wantEqual(t, path, b.do("GET", path, nil).StatusCode, status)
	}
	for accept, want := range map[string]string{"gzip, br": "gzip", "br;q=1, gzip;q=0": "", "GZIP; q=0.5": "gzip", "identity": ""} {
		b.header.Set("Accept-Encoding", accept)
		wantEqual(t, "compression for "+accept, b.do("GET", "/assets/_a-1234.js", nil).Header.Get("Content-Encoding"), want)
	}
}

// TestEmbeddedPage checks the page that is part of the binary, whoever built it.
func TestEmbeddedPage(t *testing.T) {
	t.Parallel()

	index, err := fs.ReadFile(embedded, "dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(index)
	if regexp.MustCompile(`(?is)<script[^>]*>\s*[^<\s]`).MatchString(page) {
		t.Error("the page has an inline script; the policy blocks it")
	}
	if regexp.MustCompile(`(?i)\sstyle=|<style|\son[a-z]+=`).MatchString(page) {
		t.Error("the page has inline styles or handlers; the policy blocks them")
	}
	if regexp.MustCompile(`(?i)(src|href)=["']?(https?:)?//`).MatchString(page) {
		t.Error("the page loads something from another server")
	}
	for _, match := range regexp.MustCompile(`(?:src|href)="/([^"]+)"`).FindAllStringSubmatch(page, -1) {
		if _, err := fs.Stat(embedded, "dist/"+match[1]); err != nil {
			t.Errorf("the page names a file that is not embedded: %v", err)
		}
	}
	if err := fs.WalkDir(embedded, "dist", func(name string, _ fs.DirEntry, err error) error {
		if strings.HasSuffix(name, ".map") {
			t.Errorf("source map %s", name)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPanicBecomesAnError(t *testing.T) {
	t.Parallel()

	f := newFixture(t, func(_ *fixture, deps *Deps) {
		read := deps.Settings.Read
		deps.Settings.Read = func() (settings app.Settings) {
			if read != nil {
				panic(markerSecret)
			}
			return settings
		}
	})
	f.login(adminID).refused("GET", "/api/v1/settings", nil, http.StatusInternalServerError, "internal")
	if logs := f.logs.String(); strings.Contains(logs, markerSecret) || !strings.Contains(logs, "panic_type=string") {
		t.Errorf("log = %s", logs)
	}
}

func TestConnectionLimits(t *testing.T) {
	t.Parallel()

	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener := newLimitedListener(inner, func(netip.Addr) int { return 2 })
	accepted := make(chan net.Conn, 10)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accepted <- conn
		}
	}()
	var clients []net.Conn
	for range 3 {
		conn, err := net.Dial("tcp", inner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, conn)
		defer func() { _ = conn.Close() }()
	}
	first, second := <-accepted, <-accepted
	_ = clients[2].SetReadDeadline(time.Now().Add(20 * time.Second))
	if _, err := clients[2].Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
		t.Errorf("the third connection of one address stays open: %v", err)
	}
	_, _ = first.Close(), first.Close() // the place is given back once
	conn, err := net.Dial("tcp", inner.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	third := <-accepted
	_, _ = second.Close(), third.Close()
	if len(listener.places) > 1 || len(listener.open) != 0 {
		t.Errorf("%d places and %d addresses are still taken", len(listener.places), len(listener.open))
	}
	_ = listener.Close()
	<-done
}

func TestStrangersGetFewerConnections(t *testing.T) {
	t.Parallel()

	if limit := newFixture(t).server.ownConnections(); limit != nil {
		t.Error("a tunnel has one address for everybody; it must not be limited")
	}
	limit := newFixture(t, behindProxy).server.ownConnections()
	if limit(netip.MustParseAddr("10.0.0.2")) != maxConnections || limit(netip.MustParseAddr("203.0.113.1")) != maxConnectionsPerAddress {
		t.Error("the proxy is limited like a stranger")
	}
}

// writeCertificate creates a self-signed pair for loopback.
func writeCertificate(t *testing.T, certFile, keyFile string, serial int64) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for name, block := range map[string]*pem.Block{
		certFile: {Type: "CERTIFICATE", Bytes: der}, keyFile: {Type: "PRIVATE KEY", Bytes: private},
	} {
		if err := os.WriteFile(name, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// certified is a server with an own certificate, and the files of the pair.
func certified(t *testing.T) (f *fixture, certificate *Certificate, files [2]string) {
	t.Helper()
	dir := t.TempDir()
	files = [2]string{filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")}
	if _, err := LoadCertificate(files[0], files[1], nil); err == nil {
		t.Fatal("missing files are accepted")
	}
	writeCertificate(t, files[0], files[1], 1)
	f = newFixture(t)
	certificate, err := LoadCertificate(files[0], files[1], f.server.logger)
	if err != nil {
		t.Fatal(err)
	}
	certificate.now = f.now
	deps := f.deps
	deps.Local, deps.Origin, deps.Certificate = false, publicOrigin, certificate
	if f.server, err = New(deps); err != nil {
		t.Fatal(err)
	}
	return f, certificate, files
}

func TestOwnCertificate(t *testing.T) {
	t.Parallel()

	f, _, _ := certified(t)
	address, _ := f.serving()
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, ForceAttemptHTTP2: true, // #nosec G402 -- self-signed in a test
	}}
	response, err := client.Get("https://" + address + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	wantEqual(t, "status", response.StatusCode, http.StatusOK)
	wantEqual(t, "HTTP version", response.ProtoMajor, 2)
	client.CloseIdleConnections()
	if response, err := http.Get("http://" + address + "/"); err == nil {
		_ = response.Body.Close()
		wantEqual(t, "plain http", response.StatusCode, http.StatusBadRequest)
	}
}

func TestRenewedCertificate(t *testing.T) {
	t.Parallel()

	f, certificate, files := certified(t)
	serial := func() int64 {
		t.Helper()
		pair, err := certificate.get(nil)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		return parsed.SerialNumber.Int64()
	}
	writeCertificate(t, files[0], files[1], 2)
	later := time.Now().Add(time.Hour)
	for _, name := range files {
		if err := os.Chtimes(name, later, later); err != nil {
			t.Fatal(err)
		}
	}
	wantEqual(t, "at once", serial(), 1)
	f.advance(2 * time.Minute)
	wantEqual(t, "after a while", serial(), 2)
	if err := os.WriteFile(files[0], []byte("half a file"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.advance(2 * time.Minute)
	wantEqual(t, "with an unusable file", serial(), 2)
	wantEqual(t, "a word about it in the log", strings.Contains(f.logs.String(), "keeps the old one"), true)
}

func TestRunReportsAFailedListener(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = listener.Close()
	if err := f.server.Run(context.Background(), listener); err == nil {
		t.Error("no error")
	}
}
