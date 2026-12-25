package iarchive

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

// countingTLS starts a TLS server that counts requests and answers with h.
func countingTLS(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		h(w, r)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // expected TLS handshake failures
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, &hits
}

func getRoot(c *Client) (*http.Response, error) {
	return c.do(context.Background(), func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, c.archiveURL+"/", nil)
	})
}

func TestDoDoesNotRetryPermanentTransportErrors(t *testing.T) {
	t.Run("untrusted certificate", func(t *testing.T) {
		srv, hits := countingTLS(t, func(http.ResponseWriter, *http.Request) {})
		rec := &recorder{}
		// The default client does not trust the test server's certificate.
		c, err := New(Credentials{}, WithArchiveURL(srv.URL), WithS3URL(srv.URL), WithSleep(rec.sleep))
		if err != nil {
			t.Fatal(err)
		}
		_, err = getRoot(c)
		var unknownCA x509.UnknownAuthorityError
		if !errors.As(err, &unknownCA) {
			t.Errorf("err = %v, want x509.UnknownAuthorityError in the chain", err)
		}
		if s := rec.all(); len(s) != 0 {
			t.Errorf("certificate error retried: sleeps = %v", s)
		}
		if hits.Load() != 0 {
			t.Errorf("hits = %d", hits.Load())
		}
	})
	t.Run("redirect loop", func(t *testing.T) {
		var srv *httptest.Server
		srv, hits := countingTLS(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, srv.URL+"/", http.StatusFound)
		})
		c, rec := newTestClientFor(t, srv)
		if _, err := getRoot(c); !errors.Is(err, errTooManyRedirects) {
			t.Errorf("err = %v, want errTooManyRedirects", err)
		}
		if s := rec.all(); len(s) != 0 {
			t.Errorf("redirect loop retried: sleeps = %v", s)
		}
		if n := hits.Load(); n != 10 {
			t.Errorf("hits = %d, want 10 (one attempt)", n)
		}
	})
}

func TestDoKeepsNetworkErrorChain(t *testing.T) {
	srv, hits := countingTLS(t, func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	})
	c, rec := newTestClientFor(t, srv)
	_, err := getRoot(c)
	var uerr *url.Error
	if !errors.As(err, &uerr) {
		t.Fatalf("err = %v (%T), want *url.Error in the chain", err, err)
	}
	if n := hits.Load(); n != 4 {
		t.Errorf("hits = %d, want 4 attempts", n)
	}
	if n := len(rec.all()); n != 3 {
		t.Errorf("sleeps = %d, want 3", n)
	}
}

func TestRedactedErrorRemovesKeys(t *testing.T) {
	c := &Client{keys: newKeyring(Credentials{AccessKey: testAccess, SecretKey: testSecret})}
	inner := errors.New("boom " + testAccess + ":" + testSecret)
	err := c.redactErr(inner)
	assertNoSecret(t, err.Error())
	if !errors.Is(err, inner) {
		t.Error("chain lost")
	}
	if c.redactErr(nil) != nil {
		t.Error("nil must stay nil")
	}
}

func newTestClientFor(t *testing.T, srv *httptest.Server) (*Client, *recorder) {
	t.Helper()
	rec := &recorder{}
	c, err := New(Credentials{AccessKey: testAccess, SecretKey: testSecret},
		WithArchiveURL(srv.URL), WithS3URL(srv.URL), WithHTTPClient(srv.Client()), WithSleep(rec.sleep),
		WithRetry(RetryPolicy{MaxAttempts: 4, BaseDelay: time.Second, MaxDelay: 4 * time.Second}))
	if err != nil {
		t.Fatal(err)
	}
	return c, rec
}
