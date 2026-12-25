package iarchive

import (
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// The archive answers from the headers alone and closes the connection. The
// client must not be busy sending a large file then, or the answer is lost with
// the connection and the file is sent again.
func TestVerdictBeforeTheBodyOfALargeFile(t *testing.T) {
	var puts atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		puts.Add(1)
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		body := "<Error><Code>SlowDown</Code><Resource>this appears to be spam</Resource></Error>"
		_, _ = fmt.Fprintf(buf, "HTTP/1.1 503 Service Unavailable\r\nConnection: close\r\nContent-Length: %d\r\n\r\n%s",
			len(body), body)
		_ = buf.Flush()
		_ = conn.Close()
	})
	c, _ := newTestClient(t, handler, WithRetry(RetryPolicy{MaxAttempts: 8, BaseDelay: time.Second, MaxDelay: time.Second}))
	// The transport the program uses, with the certificate of the test server.
	own := newTransport(defaultTimeouts())
	own.TLSClientConfig = c.http.Transport.(*http.Transport).TLSClientConfig
	c.http.Transport = own
	t.Cleanup(own.CloseIdleConnections)
	item := testItem(t, map[string]string{"a.webm": string(make([]byte, 16<<20))}, "a.webm")

	for round := range 10 {
		before := puts.Load()
		err := c.Upload(t.Context(), item)
		if sent := puts.Load() - before; sent != 1 || !errors.Is(err, domain.ErrArchiveSpam) {
			t.Fatalf("round %d: %d PUTs, %v; want one and domain.ErrArchiveSpam", round, sent, err)
		}
	}
}
