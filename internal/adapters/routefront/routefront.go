// Package routefront is the proxy on this computer through which yt-dlp and ffmpeg
// reach a route (ADR-0023). It speaks HTTP, the one form that all programs understand:
// ffmpeg would ignore any other kind and connect directly. Every visit has a login of
// its own, so no other program of the computer can use a route, and none can go on with
// it when the visit is over.
package routefront

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	headerTimeout = 30 * time.Second
	dialTimeout   = 60 * time.Second
	realm         = `Basic realm="yt2aorg"`
)

// Front serves all visits on one port. The zero value is ready to use.
type Front struct {
	mu     sync.Mutex
	server *http.Server
	host   string
	visits map[string]*visit
}

var _ ports.RouteFront = (*Front)(nil)

type visit struct {
	ports.RouteVisit
	password string
	ctx      context.Context // ends with the visit
	end      context.CancelFunc
}

// Open implements ports.RouteFront.
func (f *Front) Open(given ports.RouteVisit) (address string, done func(), err error) {
	name, err := secret()
	if err != nil {
		return "", nil, err
	}
	password, err := secret()
	if err != nil {
		return "", nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.listen(); err != nil {
		return "", nil, err
	}
	v := &visit{RouteVisit: given, password: password}
	v.ctx, v.end = context.WithCancel(context.Background())
	f.visits[name] = v
	return "http://" + name + ":" + password + "@" + f.host, func() {
		f.mu.Lock()
		delete(f.visits, name)
		f.mu.Unlock()
		v.end()
	}, nil
}

// Close ends all visits.
func (f *Front) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for name, v := range f.visits {
		v.end()
		delete(f.visits, name)
	}
	if f.server == nil {
		return nil
	}
	err := f.server.Close()
	f.server = nil
	return err
}

// listen begins to serve with the first visit. f.mu must be held.
func (f *Front) listen() error {
	if f.server != nil {
		return nil
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0") //nolint:noctx // it returns at once
	if err != nil {
		return fmt.Errorf("open the loopback proxy: %w", err)
	}
	f.host, f.visits = listener.Addr().String(), map[string]*visit{}
	f.server = &http.Server{Handler: f, ReadHeaderTimeout: headerTimeout}
	go func(server *http.Server) { _ = server.Serve(listener) }(f.server)
	return nil
}

func secret() (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("make a password: %w", err)
	}
	return hex.EncodeToString(random[:]), nil
}

// ServeHTTP implements http.Handler.
func (f *Front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	v := f.visitOf(r)
	switch {
	case v == nil:
		w.Header().Set("Proxy-Authenticate", realm)
		w.WriteHeader(http.StatusProxyAuthRequired)
	case r.Method == http.MethodConnect:
		v.connect(w, r)
	case r.URL.IsAbs() && r.URL.Scheme == "http":
		v.forward(w, r)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// visitOf returns the visit whose login the request has, or nil.
func (f *Front) visitOf(r *http.Request) *visit {
	kind, value, _ := strings.Cut(r.Header.Get("Proxy-Authorization"), " ")
	login, err := base64.StdEncoding.DecodeString(value)
	if err != nil || !strings.EqualFold(kind, "Basic") {
		return nil
	}
	name, password, _ := strings.Cut(string(login), ":")
	f.mu.Lock()
	v := f.visits[name]
	f.mu.Unlock()
	if v == nil || subtle.ConstantTimeCompare([]byte(v.password), []byte(password)) != 1 {
		return nil
	}
	return v
}

// connect joins the program with the site. TLS goes from one to the other.
func (v *visit) connect(w http.ResponseWriter, r *http.Request) {
	_, port, err := net.SplitHostPort(r.Host)
	if err != nil || v.OnlyPort != "" && port != v.OnlyPort {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ctx, cancel := v.during(r.Context(), dialTimeout)
	defer cancel()
	site, err := v.Dial(ctx, r.Host)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway) // the reason goes to the pass, not to the program
		return
	}
	defer func() { _ = site.Close() }()
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	program, buffered, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer func() { _ = program.Close() }()
	if _, err := io.WriteString(program, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	v.join(program, buffered.Reader, site)
}

// join copies in both directions until one side ends or the visit is over.
func (v *visit) join(program net.Conn, early *bufio.Reader, site net.Conn) {
	stop := context.AfterFunc(v.ctx, func() { _, _ = program.Close(), site.Close() })
	defer stop()
	ended := make(chan struct{}, 2)
	pass := func(to net.Conn, from io.Reader) {
		_, _ = io.Copy(to, from)
		if half, ok := to.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite() // the other direction may still have something to say
		} else {
			_ = to.Close()
		}
		ended <- struct{}{}
	}
	go pass(site, early)
	go pass(program, site)
	<-ended
	<-ended
}

// forward sends a request without TLS.
func (v *visit) forward(w http.ResponseWriter, r *http.Request) {
	if v.Plain == nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ctx, cancel := v.during(r.Context(), 0)
	defer cancel()
	request := r.Clone(ctx)
	request.RequestURI, request.Close = "", false
	removeHopHeaders(request.Header)
	response, err := v.Plain.RoundTrip(request)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer func() { _ = response.Body.Close() }()
	removeHopHeaders(response.Header)
	for name, values := range response.Header {
		w.Header()[name] = values
	}
	w.WriteHeader(response.StatusCode)
	_, err = io.Copy(flusher{w}, response.Body)
	if err != nil && !errors.Is(err, io.EOF) {
		panic(http.ErrAbortHandler) // the program must not take a part for the whole
	}
}

// during returns a context that also ends with the visit.
func (v *visit) during(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	cancel := context.CancelFunc(func() {})
	if limit > 0 {
		ctx, cancel = context.WithTimeout(ctx, limit)
	}
	ctx, end := context.WithCancel(ctx)
	stop := context.AfterFunc(v.ctx, end)
	return ctx, func() { stop(); end(); cancel() }
}

// removeHopHeaders deletes what concerns one connection only, above all the login of
// the visit.
func removeHopHeaders(header http.Header) {
	for _, field := range header.Values("Connection") {
		for name := range strings.SplitSeq(field, ",") {
			header.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range []string{
		"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer",
		"Transfer-Encoding", "Upgrade",
	} {
		header.Del(name)
	}
}

// flusher hands over every piece at once, because a live stream comes slowly.
type flusher struct{ http.ResponseWriter }

// Write implements io.Writer.
func (f flusher) Write(p []byte) (int, error) {
	n, err := f.ResponseWriter.Write(p)
	_ = http.NewResponseController(f.ResponseWriter).Flush() // not every writer can
	return n, err
}
