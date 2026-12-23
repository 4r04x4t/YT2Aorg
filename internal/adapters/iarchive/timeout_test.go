package iarchive

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func stallingServer(t *testing.T, h func(w http.ResponseWriter, r *http.Request, hit int32)) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		h(w, r, n)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// newDefaultTransportClient returns a client that uses the built-in HTTP
// client with short timeouts. Only its TLS roots are patched to trust srv.
func newDefaultTransportClient(t *testing.T, srv *httptest.Server, to timeouts) (*Client, *recorder) {
	t.Helper()
	rec := &recorder{}
	c, err := New(Credentials{AccessKey: testAccess, SecretKey: testSecret},
		WithArchiveURL(srv.URL), WithS3URL(srv.URL), WithSleep(rec.sleep),
		withTimeouts(to),
		WithRetry(RetryPolicy{MaxAttempts: 3, BaseDelay: time.Second, MaxDelay: time.Second}))
	if err != nil {
		t.Fatal(err)
	}
	tr, ok := c.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport = %T, want *http.Transport", c.http.Transport)
	}
	tr.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	return c, rec
}

func TestDefaultHTTPClientHasTimeouts(t *testing.T) {
	c, err := New(Credentials{})
	if err != nil {
		t.Fatal(err)
	}
	tr, ok := c.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport = %T, want *http.Transport", c.http.Transport)
	}
	if tr.TLSHandshakeTimeout != 30*time.Second {
		t.Errorf("TLSHandshakeTimeout = %v", tr.TLSHandshakeTimeout)
	}
	if tr.ResponseHeaderTimeout != 15*time.Minute {
		t.Errorf("ResponseHeaderTimeout = %v", tr.ResponseHeaderTimeout)
	}
	if tr.IdleConnTimeout != 90*time.Second {
		t.Errorf("IdleConnTimeout = %v", tr.IdleConnTimeout)
	}
	if tr.DialContext == nil {
		t.Error("DialContext not set")
	}
	if tr.Proxy == nil {
		t.Error("proxy settings from the environment are not honoured")
	}
	if c.requestTimeout != 2*time.Minute {
		t.Errorf("requestTimeout = %v", c.requestTimeout)
	}
	if def := defaultTimeouts(); def.dial != 30*time.Second {
		t.Errorf("dial timeout = %v", def.dial)
	}
	// The shared default transport must not be modified.
	if http.DefaultTransport.(*http.Transport).ResponseHeaderTimeout != 0 {
		t.Error("http.DefaultTransport modified")
	}
}

func TestWithHTTPClientOverridesTimeouts(t *testing.T) {
	custom := &http.Client{Transport: &http.Transport{}}
	c, err := New(Credentials{}, WithHTTPClient(custom), withTimeouts(timeouts{request: time.Millisecond}))
	if err != nil {
		t.Fatal(err)
	}
	if c.http.Transport != custom.Transport {
		t.Error("custom transport replaced")
	}
	if c.requestTimeout != 0 {
		t.Errorf("requestTimeout = %v, want 0 with a custom client", c.requestTimeout)
	}
}

func TestDialTimeoutApplies(t *testing.T) {
	// A non-routable address: the dial hangs until the dial timeout.
	tr := newTransport(timeouts{dial: 50 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	conn, err := tr.DialContext(ctx, "tcp", "10.255.255.1:443")
	if err == nil {
		_ = conn.Close()
		t.Skip("network routes 10.255.255.1; cannot observe the dial timeout")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("dial took %v, want about the 50ms dial timeout", d)
	}
}

func TestStalledResponseHeadersAreRetried(t *testing.T) {
	// Do not return an implicit HTTP 200 while cancellation reaches the client.
	release := make(chan struct{})
	defer close(release)
	srv, hits := stallingServer(t, func(_ http.ResponseWriter, r *http.Request, _ int32) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-release
	})
	c, rec := newDefaultTransportClient(t, srv, timeouts{responseHeader: 100 * time.Millisecond})
	_, err := c.do(context.Background(), func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodPut, c.s3URL+"/item/file", strings.NewReader("data"))
	})
	if err == nil || !strings.Contains(err.Error(), "giving up after 3 attempts") {
		t.Fatalf("err = %v, want retries exhausted", err)
	}
	if n := hits.Load(); n != 3 {
		t.Errorf("hits = %d, want 3", n)
	}
	if n := len(rec.all()); n != 2 {
		t.Errorf("sleeps = %d, want 2", n)
	}
}

func TestStalledMetadataRequestIsRetried(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	srv, hits := stallingServer(t, func(w http.ResponseWriter, _ *http.Request, hit int32) {
		if hit == 1 {
			<-release
			return
		}
		_, _ = io.WriteString(w, `{"metadata":{"identifier":"x"}}`)
	})
	c, rec := newDefaultTransportClient(t, srv, timeouts{request: 500 * time.Millisecond})
	body, err := c.getJSON(context.Background(), c.archiveURL+"/metadata/x")
	if err != nil {
		t.Fatalf("getJSON: %v", err)
	}
	if !strings.Contains(string(body), "identifier") {
		t.Errorf("body = %q", body)
	}
	if n := hits.Load(); n != 2 {
		t.Errorf("hits = %d, want 2", n)
	}
	if n := len(rec.all()); n != 1 {
		t.Errorf("sleeps = %d, want 1", n)
	}
}

func TestStalledMetadataBodyIsRetried(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	srv, hits := stallingServer(t, func(w http.ResponseWriter, _ *http.Request, hit int32) {
		if hit == 1 {
			w.Header().Set("Content-Length", "1000")
			_, _ = io.WriteString(w, `{"metadata":`)
			w.(http.Flusher).Flush()
			<-release
			return
		}
		_, _ = io.WriteString(w, `{"metadata":{"identifier":"x"}}`)
	})
	c, _ := newDefaultTransportClient(t, srv, timeouts{request: 500 * time.Millisecond})
	body, err := c.getJSON(context.Background(), c.archiveURL+"/metadata/x")
	if err != nil {
		t.Fatalf("getJSON: %v", err)
	}
	if string(body) != `{"metadata":{"identifier":"x"}}` {
		t.Errorf("body = %q", body)
	}
	if n := hits.Load(); n != 2 {
		t.Errorf("hits = %d, want 2", n)
	}
}

func TestStalledFindGivesUpAfterRetries(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	srv, hits := stallingServer(t, func(_ http.ResponseWriter, _ *http.Request, _ int32) { <-release })
	c, _ := newDefaultTransportClient(t, srv, timeouts{request: 500 * time.Millisecond})
	_, err := c.getJSON(context.Background(), c.archiveURL+"/metadata/x")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the attempt deadline in the chain", err)
	}
	if n := hits.Load(); n != 3 {
		t.Errorf("hits = %d, want 3", n)
	}
}

func TestCallerCancellationIsNotRetried(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	srv, hits := stallingServer(t, func(_ http.ResponseWriter, _ *http.Request, _ int32) {
		cancel()
		<-release
	})
	c, rec := newDefaultTransportClient(t, srv, timeouts{request: time.Minute})
	if _, err := c.getJSON(ctx, c.archiveURL+"/metadata/x"); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("hits = %d, want 1", n)
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("sleeps = %d, want 0", n)
	}
}
