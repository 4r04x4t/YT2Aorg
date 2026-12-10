package iarchive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// recorder collects the delays the client asked to sleep.
type recorder struct {
	mu     sync.Mutex
	sleeps []time.Duration
}

func (r *recorder) sleep(ctx context.Context, d time.Duration) error {
	r.mu.Lock()
	r.sleeps = append(r.sleeps, d)
	r.mu.Unlock()
	return ctx.Err()
}

func (r *recorder) all() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Duration(nil), r.sleeps...)
}

var testNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// newTestClient starts a TLS fake of archive.org and IA-S3 and returns a
// client wired to it that never really sleeps.
func newTestClient(t *testing.T, h http.Handler, opts ...Option) (*Client, *recorder) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	rec := &recorder{}
	base := []Option{
		WithArchiveURL(srv.URL),
		WithS3URL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithSleep(rec.sleep),
		WithClock(func() time.Time { return testNow }),
		WithRetry(RetryPolicy{MaxAttempts: 4, BaseDelay: time.Second, MaxDelay: 4 * time.Second}),
	}
	c, err := New(Credentials{AccessKey: testAccess, SecretKey: testSecret}, append(base, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return c, rec
}

func TestNewRejectsInsecureURLs(t *testing.T) {
	creds := Credentials{AccessKey: testAccess, SecretKey: testSecret}
	for _, opt := range []Option{
		WithS3URL("http://s3.us.archive.org"),
		WithArchiveURL("http://archive.org"),
		WithS3URL("://bad"),
		WithArchiveURL("ftp://archive.org"),
	} {
		if _, err := New(creds, opt); !errors.Is(err, ErrInsecureURL) {
			t.Errorf("err = %v, want ErrInsecureURL", err)
		}
	}
	c, err := New(creds)
	if err != nil {
		t.Fatal(err)
	}
	if c.s3URL != DefaultS3URL || c.archiveURL != DefaultArchiveURL {
		t.Errorf("defaults not applied: %q %q", c.s3URL, c.archiveURL)
	}
	if c.retry != DefaultRetryPolicy() {
		t.Errorf("retry = %+v", c.retry)
	}
}

func TestNewIgnoresZeroOptions(t *testing.T) {
	c, err := New(Credentials{}, WithHTTPClient(nil), WithSleep(nil), WithClock(nil),
		WithRetry(RetryPolicy{}), WithUserAgent(""), WithVerifyPolling(0, 0), WithS3URL("https://x.test/"))
	if err != nil {
		t.Fatal(err)
	}
	if c.http == nil || c.sleep == nil || c.now == nil || c.userAgent == "" || c.pollInterval <= 0 || c.verifyTimeout <= 0 {
		t.Errorf("zero options must keep defaults: %+v", c)
	}
	if c.retry.MaxAttempts < 1 {
		t.Errorf("MaxAttempts = %d", c.retry.MaxAttempts)
	}
	if c.s3URL != "https://x.test" {
		t.Errorf("trailing slash not trimmed: %q", c.s3URL)
	}
}

func TestClientStringRedacted(t *testing.T) {
	c, err := New(Credentials{AccessKey: testAccess, SecretKey: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		assertNoSecret(t, fmt.Sprintf(verb, c))
	}
}

func TestDoRetries(t *testing.T) {
	tests := []struct {
		name       string
		responses  []func(w http.ResponseWriter)
		wantStatus int
		wantErr    bool
		wantSleeps []time.Duration // exact; nil means only check the count
		wantCount  int
	}{
		{
			name:       "success first try",
			responses:  []func(http.ResponseWriter){status(200)},
			wantStatus: 200,
		},
		{
			name:       "404 is not retried",
			responses:  []func(http.ResponseWriter){status(404)},
			wantStatus: 404,
		},
		{
			name:       "503 SlowDown then success",
			responses:  []func(http.ResponseWriter){slowDown, status(200)},
			wantStatus: 200,
			wantCount:  1,
		},
		{
			name:       "429 with Retry-After seconds",
			responses:  []func(http.ResponseWriter){retryAfter(429, "30"), status(200)},
			wantStatus: 200,
			wantSleeps: []time.Duration{30 * time.Second},
		},
		{
			name:       "500 with Retry-After date",
			responses:  []func(http.ResponseWriter){retryAfter(500, testNow.Add(90*time.Second).Format(http.TimeFormat)), status(200)},
			wantStatus: 200,
			wantSleeps: []time.Duration{90 * time.Second},
		},
		{
			name:       "past Retry-After date falls back to backoff",
			responses:  []func(http.ResponseWriter){retryAfter(502, testNow.Add(-time.Hour).Format(http.TimeFormat)), status(200)},
			wantStatus: 200,
			wantCount:  1,
		},
		{
			name:       "garbage Retry-After falls back to backoff",
			responses:  []func(http.ResponseWriter){retryAfter(503, "soon"), status(200)},
			wantStatus: 200,
			wantCount:  1,
		},
		{
			name:      "gives up after MaxAttempts",
			responses: []func(http.ResponseWriter){slowDown, slowDown, slowDown, slowDown, status(200)},
			wantErr:   true,
			wantCount: 3,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var n atomic.Int32
			h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				i := int(n.Add(1)) - 1
				tt.responses[min(i, len(tt.responses)-1)](w)
			})
			c, rec := newTestClient(t, h)
			resp, err := c.do(context.Background(), func(ctx context.Context) (*http.Request, error) {
				return http.NewRequestWithContext(ctx, http.MethodGet, c.archiveURL+"/x", nil)
			})
			if tt.wantErr {
				if err == nil {
					_ = resp.Body.Close()
					t.Fatal("want error")
				}
				if !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "SlowDown") {
					t.Errorf("error lacks status and code: %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode != tt.wantStatus {
					t.Errorf("status = %d", resp.StatusCode)
				}
			}
			sleeps := rec.all()
			if tt.wantSleeps != nil {
				if fmt.Sprint(sleeps) != fmt.Sprint(tt.wantSleeps) {
					t.Errorf("sleeps = %v, want %v", sleeps, tt.wantSleeps)
				}
			} else if len(sleeps) != tt.wantCount {
				t.Errorf("sleeps = %v, want %d", sleeps, tt.wantCount)
			}
		})
	}
}

func TestBackoffGrowsWithJitterAndCap(t *testing.T) {
	p := RetryPolicy{MaxAttempts: 10, BaseDelay: time.Second, MaxDelay: 4 * time.Second}
	for attempt, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 4 * time.Second, 4 * time.Second} {
		for range 50 {
			d := p.backoff(attempt + 1)
			if d < want/2 || d > want {
				t.Fatalf("attempt %d: delay %v outside [%v, %v]", attempt+1, d, want/2, want)
			}
		}
	}
	if d := (RetryPolicy{}).backoff(3); d != 0 {
		t.Errorf("zero policy delay = %v", d)
	}
}

func TestDoRetriesNetworkErrors(t *testing.T) {
	var n atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("no hijacker")
				return
			}
			conn, _, err := hj.Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		w.WriteHeader(200)
	})
	c, rec := newTestClient(t, h)
	resp, err := c.do(context.Background(), func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, c.archiveURL, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if len(rec.all()) != 1 {
		t.Errorf("sleeps = %v", rec.all())
	}
}

func TestDoStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cancel()
		w.WriteHeader(503)
	}))
	_, err := c.do(ctx, func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, c.archiveURL, nil)
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestDoBuildError(t *testing.T) {
	c, _ := newTestClient(t, http.NotFoundHandler(), WithUserAgent("YT2Aorg-test"))
	boom := errors.New("boom")
	if _, err := c.do(context.Background(), func(context.Context) (*http.Request, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
}

func TestDefaultSleep(t *testing.T) {
	if err := sleepContext(context.Background(), time.Millisecond); err != nil {
		t.Error(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepContext(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

func TestHTTPSOnlyRedirect(t *testing.T) {
	mk := func(u string) *http.Request {
		r, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if err := httpsOnlyRedirect(mk("http://archive.org/x"), nil); !errors.Is(err, ErrInsecureURL) {
		t.Errorf("http redirect: err = %v", err)
	}
	if err := httpsOnlyRedirect(mk("https://archive.org/x"), nil); err != nil {
		t.Errorf("https redirect: err = %v", err)
	}
	if err := httpsOnlyRedirect(mk("https://archive.org/x"), make([]*http.Request, 10)); err == nil {
		t.Error("want error after 10 redirects")
	}
}

func status(code int) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { w.WriteHeader(code) }
}

func slowDown(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusServiceUnavailable)
	fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>SlowDown</Code><Message>Please reduce your request rate.</Message></Error>`)
}

func retryAfter(code int, value string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Retry-After", value)
		w.WriteHeader(code)
	}
}
