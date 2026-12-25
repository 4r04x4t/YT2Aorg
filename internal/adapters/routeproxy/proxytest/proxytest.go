// Package proxytest runs proxies for tests that note everything that is asked of them.
// They reach only what a test names, so a test shows both that a request came through
// the proxy and that nothing else could have answered it.
package proxytest

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Proxy is a proxy on this computer.
type Proxy struct {
	// Scheme is http, https, socks5 or socks5h.
	Scheme string
	// User and Password, when set, are the login that it wants.
	User, Password string
	// Sites maps a host and port, as a program asks for it, to an address on this
	// computer. Everything else is refused.
	Sites map[string]string
	// From, when set, is the address of this computer from which it asks the sites, so
	// that a site can tell its visitors apart.
	From string
	// TLS is the certificate of an https proxy.
	TLS *tls.Config

	host string
	stop func()

	mu    sync.Mutex
	asked []string
	conns map[net.Conn]bool
}

// Start runs the proxy until the test ends.
func (p *Proxy) Start(t testing.TB) *Proxy {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0") //nolint:noctx // a test
	if err != nil {
		t.Fatal(err)
	}
	p.host, p.conns = listener.Addr().String(), map[net.Conn]bool{}
	p.stop = func() { _ = listener.Close() }
	t.Cleanup(p.Stop)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			if p.TLS != nil {
				conn = tls.Server(conn, p.TLS)
			}
			go p.serve(conn)
		}
	}()
	return p
}

// Stop ends the proxy and all its connections, as when its computer goes away.
func (p *Proxy) Stop() {
	p.stop()
	p.mu.Lock()
	defer p.mu.Unlock()
	for conn := range p.conns {
		_ = conn.Close()
	}
}

// Host returns its host and port.
func (p *Proxy) Host() string { return p.host }

// URL returns its address without a login.
func (p *Proxy) URL() *url.URL { return &url.URL{Scheme: p.Scheme, Host: p.host} }

// Asked returns the hosts and ports that it was asked for, as they were written.
func (p *Proxy) Asked() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.asked...)
}

func (p *Proxy) note(target string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, target)
}

func (p *Proxy) hold(conn net.Conn) (release func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.conns[conn] = true
	return func() {
		p.mu.Lock()
		delete(p.conns, conn)
		p.mu.Unlock()
		_ = conn.Close()
	}
}

func (p *Proxy) serve(conn net.Conn) {
	defer p.hold(conn)()
	if strings.HasPrefix(p.Scheme, "socks5") {
		p.socks(conn)
		return
	}
	reader := bufio.NewReader(conn)
	for {
		request, err := http.ReadRequest(reader)
		if err != nil {
			return
		}
		login := base64.StdEncoding.EncodeToString([]byte(p.User + ":" + p.Password))
		if p.User != "" && request.Header.Get("Proxy-Authorization") != "Basic "+login {
			_, _ = io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic\r\nContent-Length: 0\r\n\r\n")
			continue
		}
		if request.Method != http.MethodConnect {
			if !p.forward(conn, request) {
				return
			}
			continue
		}
		p.note(request.Host)
		site, err := p.dial(request.Host)
		if err != nil {
			_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
			continue
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
		p.join(conn, reader, site)
		return
	}
}

// dial connects to the site behind a target; an unknown one is refused.
func (p *Proxy) dial(target string) (net.Conn, error) {
	dialer := &net.Dialer{}
	if p.From != "" {
		dialer.LocalAddr = &net.TCPAddr{IP: net.ParseIP(p.From)}
	}
	return dialer.Dial("tcp", p.Sites[target]) //nolint:noctx // a test
}

func (p *Proxy) forward(conn net.Conn, request *http.Request) (goOn bool) {
	target := request.URL.Host
	if request.URL.Port() == "" {
		target += ":80"
	}
	p.note(target)
	site, known := p.Sites[target]
	if !known {
		_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return true
	}
	request.URL.Host, request.RequestURI = site, ""
	request.Header.Del("Proxy-Authorization")
	response, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(request)
	if err != nil {
		return false
	}
	defer func() { _ = response.Body.Close() }()
	return response.Write(conn) == nil && !response.Close
}

func (p *Proxy) join(conn net.Conn, early io.Reader, site net.Conn) {
	defer p.hold(site)()
	go func() {
		_, _ = io.Copy(site, early)
		if half, ok := site.(*net.TCPConn); ok {
			_ = half.CloseWrite()
		}
	}()
	_, _ = io.Copy(conn, site)
}

// socks serves one connection by RFC 1928 and RFC 1929.
func (p *Proxy) socks(conn net.Conn) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(conn, head); err != nil {
		return
	}
	methods := make([]byte, head[1])
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}
	if p.User != "" && !bytes.Contains(methods, []byte{2}) {
		_, _ = conn.Write([]byte{5, 0xff})
		return
	}
	if p.User != "" && !p.socksLogin(conn) {
		return
	} else if p.User == "" {
		_, _ = conn.Write([]byte{5, 0})
	}
	target, ok := socksTarget(conn)
	if !ok {
		return
	}
	p.note(target)
	site, err := p.dial(target)
	if err != nil {
		_, _ = conn.Write([]byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	_, _ = conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	p.join(conn, conn, site)
}

func (p *Proxy) socksLogin(conn net.Conn) bool {
	_, _ = conn.Write([]byte{5, 2})
	read := func() string {
		size := make([]byte, 1)
		_, _ = io.ReadFull(conn, size)
		text := make([]byte, size[0])
		_, _ = io.ReadFull(conn, text)
		return string(text)
	}
	if _, err := io.ReadFull(conn, make([]byte, 1)); err != nil {
		return false
	}
	if user, password := read(), read(); user != p.User || password != p.Password {
		_, _ = conn.Write([]byte{1, 1})
		return false
	}
	_, _ = conn.Write([]byte{1, 0})
	return true
}

func socksTarget(conn net.Conn) (string, bool) {
	head := make([]byte, 4)
	if _, err := io.ReadFull(conn, head); err != nil {
		return "", false
	}
	var host string
	switch head[3] {
	case 1, 4:
		address := make(net.IP, map[byte]int{1: net.IPv4len, 4: net.IPv6len}[head[3]])
		_, _ = io.ReadFull(conn, address)
		host = address.String()
	default:
		size := make([]byte, 1)
		_, _ = io.ReadFull(conn, size)
		name := make([]byte, size[0])
		_, _ = io.ReadFull(conn, name)
		host = string(name)
	}
	port := make([]byte, 2)
	if _, err := io.ReadFull(conn, port); err != nil {
		return "", false
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port)))), true
}
