package iarchive

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"time"
)

// timeouts bounds the network operations of the built-in HTTP client.
// Zero fields mean no limit.
type timeouts struct {
	// dial bounds establishing a TCP connection.
	dial time.Duration
	// tlsHandshake bounds the TLS handshake.
	tlsHandshake time.Duration
	// responseHeader bounds the wait for response headers after the
	// request, including its body, was sent. IA-S3 can take long to
	// answer after a large PUT.
	responseHeader time.Duration
	// idleConn is how long an idle keep-alive connection is kept.
	idleConn time.Duration
	// request bounds each attempt of a Metadata API or search GET,
	// reading the answer included.
	request time.Duration
}

// defaultTimeouts returns the limits of the built-in HTTP client.
func defaultTimeouts() timeouts {
	return timeouts{
		dial:           30 * time.Second,
		tlsHandshake:   30 * time.Second,
		responseHeader: 15 * time.Minute,
		idleConn:       90 * time.Second,
		request:        2 * time.Minute,
	}
}

// withTimeouts replaces the limits of the built-in HTTP client. It has no
// effect when WithHTTPClient supplies a client.
func withTimeouts(t timeouts) Option {
	return func(c *Client) { c.timeouts = t }
}

const expectContinueTimeout = 10 * time.Second

// newTransport returns a transport like http.DefaultTransport (proxy from
// the environment, HTTP/2, keep-alives) with the limits of t.
func newTransport(t timeouts) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: t.dial, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSHandshakeTimeout = t.tlsHandshake
	tr.ResponseHeaderTimeout = t.responseHeader
	tr.IdleConnTimeout = t.idleConn
	// How long an upload waits to be told to go on. After that it sends the file
	// unasked, so a server that never says it costs only this much.
	tr.ExpectContinueTimeout = expectContinueTimeout
	return tr
}

// buffer reads up to limit bytes of resp's body into memory and closes the
// network body, so the response outlives its request context.
func buffer(resp *http.Response, limit int64) (*http.Response, error) {
	defer resp.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(io.LimitReader(resp.Body, limit)); err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(&buf)
	return resp, nil
}
