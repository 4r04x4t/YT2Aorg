package web

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

// The tests here are about clients that take their time, on real connections.

// raw opens a connection and sends text.
func raw(t *testing.T, address, text string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := io.WriteString(conn, text); err != nil {
		t.Fatal(err)
	}
	return conn
}

// ended reports that the server closes conn within a few seconds.
func ended(conn net.Conn) bool {
	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	_, err := io.Copy(io.Discard, conn)
	timeout, ok := err.(net.Error)
	return !ok || !timeout.Timeout()
}

// headOf is the beginning of a request that announces a body of a size.
func headOf(b *browser, method, path, address, size string) string {
	head := method + " " + path + " HTTP/1.1\r\nHost: " + address + "\r\nContent-Type: application/json\r\nContent-Length: " + size + "\r\n"
	if b.cookie != nil {
		head += "Cookie: " + b.cookie.Name + "=" + b.cookie.Value + "\r\n" + csrfHeader + ": " + b.csrf + "\r\n"
	}
	return head + "\r\n"
}

func TestHalfARequestEnds(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.server.timing.header, f.server.timing.read = 100*time.Millisecond, 200*time.Millisecond
	address, _ := f.serving()
	for name, text := range map[string]string{
		"half a head":              "POST /api/v1/login HTTP/1.1\r\nHost: " + address + "\r\n",
		"half a login":             headOf(f.nobody(), "POST", "/api/v1/login", address, "100") + "{",
		"a body for a page":        headOf(f.nobody(), "GET", "/", address, "100") + "{",
		"a body for a wrong host":  headOf(f.nobody(), "GET", "/", "attacker.example", "100") + "{",
		"a list without a login":   headOf(f.nobody(), "POST", "/api/v1/previews", address, "100") + "{",
		"half a change with login": headOf(f.login(userID), "PUT", "/api/v1/session/language", address, "100") + "{",
	} {
		started := time.Now()
		if !ended(raw(t, address, text)) {
			t.Errorf("%s: the connection is still open after %s", name, time.Since(started))
		}
	}
}

// slowly answers a check of the setup after a while.
func slowly(wait time.Duration) func(*fixture, *Deps) {
	return func(f *fixture, _ *Deps) {
		check := f.gate.Check
		f.gate.Check = func(ctx context.Context, known map[string]app.ReadinessItem) []app.ReadinessItem {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
			}
			return check(ctx, known)
		}
	}
}

func TestSlowRoutesOutliveTheShortLimits(t *testing.T) {
	t.Parallel()

	f := newFixture(t, slowly(700*time.Millisecond))
	f.server.timing.read, f.server.timing.write = 200*time.Millisecond, 200*time.Millisecond
	address, _ := f.serving()
	b := f.login(adminID)
	request, err := http.NewRequestWithContext(t.Context(), "POST", "http://"+address+"/api/v1/setup/check", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.AddCookie(b.cookie)
	request.Header.Set(csrfHeader, b.csrf)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("a check that takes longer than the ordinary limits: %v", err)
	}
	_ = response.Body.Close()
	wantEqual(t, "status", response.StatusCode, http.StatusOK)

	// A long list over a slow line.
	body := `{"text": "https://www.youtube.com/watch?v=aaaaaaaaaaa"}`
	conn := raw(t, address, headOf(b, "POST", "/api/v1/previews", address, "55")+body[:20])
	time.Sleep(500 * time.Millisecond)
	if _, err := io.WriteString(conn, body[20:]); err != nil {
		t.Fatal(err)
	}
	answer, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("a slow list: %v", err)
	}
	_ = answer.Body.Close()
	wantEqual(t, "status of a slow list", answer.StatusCode, http.StatusAccepted)
}

func TestStreamOutlivesTheLimitsOfARequest(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.server.timing.read, f.server.timing.write = 200*time.Millisecond, 200*time.Millisecond
	address, _ := f.serving()
	events, hangUp := f.login(userID).follow(address)
	defer hangUp()
	next(t, events, "hello", nil)
	time.Sleep(700 * time.Millisecond)
	f.hub.Refresh("later")
	next(t, events, "refresh", nil)
}

// Connections that only wait must not lock out the owner. He shares the address
// 127.0.0.1 with everybody who uses a tunnel or a proxy.
func TestWaitingConnectionsLockNobodyOut(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.server.timing.header, f.server.timing.read = time.Minute, time.Minute
	address, _ := f.serving()
	owner := f.login(adminID)
	loggedIn := raw(t, address, "GET /api/v1/session HTTP/1.1\r\nHost: "+address+"\r\nCookie: "+owner.cookie.Name+"="+owner.cookie.Value+"\r\n\r\n")
	reader := bufio.NewReader(loggedIn)
	read := func(what string) {
		t.Helper()
		_ = loggedIn.SetReadDeadline(time.Now().Add(20 * time.Second))
		response, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		wantEqual(t, what, response.StatusCode, http.StatusOK)
	}
	read("the owner before the attack")
	for range maxConnections + 20 {
		raw(t, address, headOf(f.nobody(), "POST", "/api/v1/login", address, "100")+"{")
	}
	request, err := http.NewRequestWithContext(t.Context(), "GET", "http://"+address+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("a new visitor is locked out: %v", err)
	}
	_ = response.Body.Close()
	wantEqual(t, "a new visitor", response.StatusCode, http.StatusOK)
	if _, err := io.WriteString(loggedIn, "GET /api/v1/session HTTP/1.1\r\nHost: "+address+"\r\nCookie: "+owner.cookie.Name+"="+owner.cookie.Value+"\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	read("the connection of the owner")
}

func TestOnlyConnectionsWithoutALoginMakeRoom(t *testing.T) {
	t.Parallel()

	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener := newLimitedListener(inner, nil)
	accept := func() *limitedConn {
		t.Helper()
		raw(t, inner.Addr().String(), "")
		conn, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		return conn.(*limitedConn)
	}
	first := accept()
	keepConn(withConn(t.Context(), first))
	second := accept()
	for range maxConnections - 2 {
		accept()
	}
	accept()
	if _, err := second.Read(nil); err == nil {
		t.Error("the oldest connection without a login is still open")
	}
	if _, err := first.Write([]byte("x")); err != nil {
		t.Errorf("the connection with a login was closed: %v", err)
	}
	wantEqual(t, "taken places", len(listener.places), maxConnections)

	// When everybody is logged in, a new connection waits until one is free.
	listener.mu.Lock()
	clear(listener.strangers)
	listener.mu.Unlock()
	raw(t, inner.Addr().String(), "")
	accepted := make(chan error, 1)
	go func() { _, err := listener.Accept(); accepted <- err }()
	select {
	case err := <-accepted:
		t.Fatalf("a connection beyond the limit: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	_ = first.Close()
	if err := <-accepted; err != nil {
		t.Error(err)
	}
	listener.mu.Lock()
	clear(listener.strangers)
	listener.mu.Unlock()
	raw(t, inner.Addr().String(), "")
	go func() { _, err := listener.Accept(); accepted <- err }()
	time.Sleep(50 * time.Millisecond)
	_ = listener.Close()
	if err := <-accepted; err == nil {
		t.Error("a closed listener accepts")
	}
	wantEqual(t, "address that cannot be read", remoteAddress("pipe"), netip.Addr{})
}

// One list takes megabytes until its links are known.
func TestOneListPerUserAtATime(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	address, _ := f.serving()
	b, other := f.login(userID), f.login(otherID)
	second := f.login(userID) // another browser of the same user
	conn := raw(t, address, headOf(b, "POST", "/api/v1/previews", address, "100")+"{")
	reading := func(want int) func() bool {
		return func() bool {
			f.server.lists.mu.Lock()
			defer f.server.lists.mu.Unlock()
			return len(f.server.lists.users) == want
		}
	}
	eventually(t, "the first list", reading(1))
	list := map[string]string{"text": "only words"}
	second.refused("POST", "/api/v1/previews", list, http.StatusTooManyRequests, "rate_limited")
	other.call("POST", "/api/v1/previews", list, http.StatusAccepted, nil)
	_ = conn.Close()
	eventually(t, "the end of the first list", reading(0))
	second.call("POST", "/api/v1/previews", list, http.StatusAccepted, nil)

	var lists listCounter
	for user := range int64(maxListsAtOnce) {
		wantEqual(t, "place", lists.enter(user), true)
	}
	wantEqual(t, "one more", lists.enter(99), false)
	lists.leave(0)
	wantEqual(t, "after one has ended", lists.enter(99), true)
}

// The HTTP server of Go writes the addresses of strangers into its log.
func TestLogWithoutAddresses(t *testing.T) {
	t.Parallel()

	f, _, _ := certified(t)
	address, _ := f.serving()
	conn := raw(t, address, strings.Repeat("no TLS ", 20))
	stranger := conn.LocalAddr().String()
	eventually(t, "a word in the log", func() bool { return strings.Contains(f.logs.String(), "web connection failed") })
	if logs := f.logs.String(); strings.Contains(logs, stranger) || strings.Contains(logs, "handshake") {
		t.Errorf("log = %s", logs)
	}
}
