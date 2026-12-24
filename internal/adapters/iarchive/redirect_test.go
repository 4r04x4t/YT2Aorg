package iarchive

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// TestUploadNeverFollowsRedirects checks that a redirected PUT never
// resends the keys, even to plain HTTP and with a caller-supplied client
// (newTestClient uses WithHTTPClient).
func TestUploadNeverFollowsRedirects(t *testing.T) {
	var hits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Errorf("credentials sent over plain HTTP: %s %s", r.Method, r.URL)
		}
	}))
	t.Cleanup(plain.Close)
	for _, code := range []int{
		http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect,
	} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			hits.Store(0)
			item := testItem(t, map[string]string{"a.mp4": "x"}, "a.mp4")
			fake := newFakeIA(t)
			fake.putHook = func(w http.ResponseWriter, _ *http.Request, _ int) bool {
				w.Header().Set("Location", plain.URL+"/x")
				w.WriteHeader(code)
				return true
			}
			c, _ := newTestClient(t, fake)
			err := c.Upload(context.Background(), item)
			if err == nil || !strings.Contains(err.Error(), "redirect") {
				t.Fatalf("err = %v, want redirect error", err)
			}
			assertNoSecret(t, err.Error())
			if n := hits.Load(); n != 0 {
				t.Errorf("redirect followed: %d requests to the plain HTTP server", n)
			}
		})
	}
}

// TestCustomHTTPClientKeepsRedirectPolicy checks that WithHTTPClient keeps
// the https-only redirect policy, leaves the caller's client untouched and
// still runs the caller's own policy for allowed redirects.
func TestCustomHTTPClientKeepsRedirectPolicy(t *testing.T) {
	var plainHits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { plainHits.Add(1) }))
	t.Cleanup(plain.Close)
	var tlsSrv *httptest.Server
	tlsSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to-plain":
			http.Redirect(w, r, plain.URL+"/x", http.StatusFound)
		case "/to-tls":
			http.Redirect(w, r, tlsSrv.URL+"/final", http.StatusFound)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(tlsSrv.Close)

	hc := tlsSrv.Client()
	var callerPolicy atomic.Int32
	callerCheck := func(*http.Request, []*http.Request) error {
		callerPolicy.Add(1)
		return nil
	}
	hc.CheckRedirect = callerCheck
	rec := &recorder{}
	c, err := New(Credentials{AccessKey: testAccess, SecretKey: testSecret},
		WithArchiveURL(tlsSrv.URL), WithS3URL(tlsSrv.URL), WithHTTPClient(hc), WithSleep(rec.sleep),
		WithRetry(RetryPolicy{MaxAttempts: 3}))
	if err != nil {
		t.Fatal(err)
	}
	if c.http == hc {
		t.Error("the caller's client must not be modified")
	}
	get := func(path string) (*http.Response, error) {
		return c.do(context.Background(), func(ctx context.Context) (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodGet, c.archiveURL+path, nil)
		})
	}

	if _, err := get("/to-plain"); !errors.Is(err, ErrInsecureURL) {
		t.Errorf("redirect to http: err = %v, want ErrInsecureURL", err)
	}
	if s := rec.all(); len(s) != 0 {
		t.Errorf("an insecure redirect must not be retried: sleeps = %v", s)
	}
	if n := plainHits.Load(); n != 0 {
		t.Errorf("plain HTTP server got %d requests", n)
	}
	if n := callerPolicy.Load(); n != 0 {
		t.Errorf("caller policy ran %d times for a rejected redirect", n)
	}

	resp, err := get("/to-tls")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if n := callerPolicy.Load(); n != 1 {
		t.Errorf("caller policy ran %d times, want 1", n)
	}
}
