package iarchive

import (
	"context"
	"io"
	"sync"
	"time"
)

// throttleChunk is the largest read passed through at once, so the rate
// limit stays smooth.
const throttleChunk = 32 << 10

// rateLimiter spreads bytes over time at a fixed rate. It is shared by all
// uploads of a Client, so the limit applies to their sum.
type rateLimiter struct {
	mu    sync.Mutex
	rate  float64 // bytes per second
	next  time.Time
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

// wait blocks until n more bytes may be sent.
func (l *rateLimiter) wait(ctx context.Context, n int) error {
	l.mu.Lock()
	now := l.now()
	if l.next.Before(now) {
		l.next = now
	}
	delay := l.next.Sub(now)
	l.next = l.next.Add(time.Duration(float64(n) / l.rate * float64(time.Second)))
	l.mu.Unlock()
	if delay <= 0 {
		return ctx.Err()
	}
	return l.sleep(ctx, delay)
}

// throttledReader reads through a rateLimiter.
type throttledReader struct {
	ctx context.Context //nolint:containedctx // an io.Reader has no context parameter
	r   io.Reader
	l   *rateLimiter
}

// Read implements io.Reader.
func (t *throttledReader) Read(p []byte) (int, error) {
	if len(p) > throttleChunk {
		p = p[:throttleChunk]
	}
	n, err := t.r.Read(p)
	if n > 0 {
		if werr := t.l.wait(t.ctx, n); werr != nil {
			return n, werr
		}
	}
	return n, err
}

// WithUploadRateLimit caps the combined upload speed of the client in bytes
// per second. 0 or less means unlimited.
func WithUploadRateLimit(bytesPerSecond int64) Option {
	return func(c *Client) {
		if bytesPerSecond > 0 {
			c.upLimit = &rateLimiter{rate: float64(bytesPerSecond)}
		}
	}
}

// limitBody wraps body with the client's upload limit, if any.
func (c *Client) limitBody(ctx context.Context, body io.Reader) io.Reader {
	if c.upLimit == nil || body == nil {
		return body
	}
	return &throttledReader{ctx: ctx, r: body, l: c.upLimit}
}
