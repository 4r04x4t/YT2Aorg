package ytdlp

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"sync"
	"time"
)

// liveInput carries the bytes of one source into ffmpeg.
type liveInput interface {
	// args are the ffmpeg options that open the input.
	args() []string
	// attach connects the input to a command that has not been started.
	attach(cmd *exec.Cmd) error
	// started releases what only the child process needs.
	started()
	// writer returns where the bytes go. It may wait until ffmpeg asks for
	// them, but not longer than ctx.
	writer(ctx context.Context) (io.Writer, error)
	// Close tells ffmpeg that the input has ended.
	Close() error
}

// stdinInput is ffmpeg's standard input.
type stdinInput struct{ pipe io.WriteCloser }

func (*stdinInput) args() []string { return []string{"-i", "pipe:0"} }

func (i *stdinInput) attach(cmd *exec.Cmd) (err error) {
	i.pipe, err = cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("connect ffmpeg input: %w", err)
	}
	return nil
}

func (*stdinInput) started() {}

func (i *stdinInput) writer(context.Context) (io.Writer, error) { return i.pipe, nil }

func (i *stdinInput) Close() error {
	if i.pipe == nil {
		return nil
	}
	return i.pipe.Close()
}

// httpInput serves one response on the loopback interface. It exists because
// a process on Windows cannot inherit a second pipe from Go.
//
// The address holds a random token that other local users might be able to
// read in ffmpeg's arguments. It is good for one request only, the listener is
// closed after it, and ffmpeg can never be made to read somebody else's data.
type httpInput struct {
	listener net.Listener
	server   *http.Server
	token    string
	taken    sync.Once
	response chan *httpBody
	closing  chan struct{}
	served   chan struct{}
	close    sync.Once
}

type httpBody struct {
	mu      sync.Mutex
	w       io.Writer
	flusher *http.ResponseController
	ended   bool
}

// Write implements io.Writer and passes the bytes on at once.
func (b *httpBody) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ended {
		return 0, io.ErrClosedPipe
	}
	n, err := b.w.Write(p)
	if err == nil {
		err = b.flusher.Flush()
	}
	return n, err
}

// end waits for a running Write; the response must not be used after it.
func (b *httpBody) end() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ended = true
}

func newHTTPInput() (liveInput, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for ffmpeg: %w", err)
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, errors.Join(fmt.Errorf("create ffmpeg input token: %w", err), listener.Close())
	}
	input := &httpInput{
		listener: listener, token: hex.EncodeToString(secret),
		response: make(chan *httpBody, 1),
		closing:  make(chan struct{}), served: make(chan struct{}),
	}
	input.server = &http.Server{Handler: input, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		defer close(input.served)
		_ = input.server.Serve(listener) // ends with the listener
	}()
	return input, nil
}

// ServeHTTP implements http.Handler.
func (i *httpInput) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	known := subtle.ConstantTimeCompare([]byte(request.URL.Path), []byte("/"+i.token)) == 1
	if !known || request.Method != http.MethodGet || request.Host != i.listener.Addr().String() {
		http.NotFound(w, request)
		return
	}
	first := false
	i.taken.Do(func() { first = true })
	if !first {
		http.NotFound(w, request)
		return
	}
	_ = i.listener.Close()
	body := &httpBody{w: w, flusher: http.NewResponseController(w)}
	_, _ = body.Write(nil) // answers at once, even when no media is there yet
	i.response <- body
	select {
	case <-i.closing:
	case <-request.Context().Done():
	}
	body.end()
}

func (i *httpInput) args() []string {
	return []string{"-seekable", "0", "-i", "http://" + i.listener.Addr().String() + "/" + i.token}
}

func (*httpInput) attach(*exec.Cmd) error { return nil }

func (*httpInput) started() {}

func (i *httpInput) writer(ctx context.Context) (io.Writer, error) {
	select {
	case body := <-i.response:
		return body, nil
	case <-i.closing:
		return nil, errors.New("ffmpeg input is closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Close implements liveInput. A response that is being written ends normally.
func (i *httpInput) Close() error {
	var err error
	i.close.Do(func() {
		close(i.closing)
		ctx, cancel := context.WithTimeout(context.Background(), waitDelay)
		defer cancel()
		if err = i.server.Shutdown(ctx); err != nil {
			err = i.server.Close()
		}
		<-i.served
	})
	return err
}
