package iarchive

import (
	"context"
	"io"
	"net/http"
	"time"
)

// DefaultUploadStallTimeout ends an upload attempt when the Internet Archive
// stops reading the request body for this long; the attempt is then retried.
const DefaultUploadStallTimeout = 5 * time.Minute

// WithUploadStallTimeout sets how long an upload may make no progress before
// the attempt is abandoned and retried. 0 or less disables the watchdog.
func WithUploadStallTimeout(d time.Duration) Option {
	return func(c *Client) { c.stallTimeout = d }
}

// stallReader resets a watchdog timer on every successful read and stops it
// when the body is exhausted.
type stallReader struct {
	r     io.Reader
	timer *time.Timer
	idle  time.Duration
}

// Read implements io.Reader.
func (s *stallReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 {
		s.timer.Reset(s.idle)
	}
	if err != nil {
		s.timer.Stop()
	}
	return n, err
}

// watchBody returns a context for one upload attempt that is cancelled when
// body makes no progress for c.stallTimeout, and the wrapped body. A body
// that the transport stops reading (server not reading) trips the watchdog;
// the cancelled attempt is retried like any network error.
func (c *Client) watchBody(ctx context.Context, body io.Reader) (context.Context, io.Reader) {
	if c.stallTimeout <= 0 {
		return ctx, body
	}
	attempt, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(c.stallTimeout, cancel)
	return attempt, &stallReader{r: body, timer: timer, idle: c.stallTimeout}
}

// limitAnswer gives the body of an upload's answer the time that the upload may
// stand still, and then ends the attempt: a body that never ends would hold the
// upload forever. What had arrived is read, so the status and a spam verdict
// stay. Closing the body releases the attempt, and cancel with it.
func (c *Client) limitAnswer(resp *http.Response, cancel context.CancelFunc) {
	body := &limitedBody{ReadCloser: resp.Body, cancel: cancel}
	if c.stallTimeout > 0 {
		body.timer = time.AfterFunc(c.stallTimeout, cancel)
	}
	resp.Body = body
}

type limitedBody struct {
	io.ReadCloser
	timer  *time.Timer
	cancel context.CancelFunc
}

// Close implements io.Closer.
func (b *limitedBody) Close() error {
	if b.timer != nil {
		b.timer.Stop()
	}
	defer b.cancel()
	return b.ReadCloser.Close()
}
