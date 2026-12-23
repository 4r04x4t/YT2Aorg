package iarchive

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Default endpoints of the Internet Archive.
const (
	DefaultArchiveURL = "https://archive.org"
	DefaultS3URL      = "https://s3.us.archive.org"
)

// defaultMaxJSON caps Metadata API and search answers. Items with many
// files have large documents, but far below this.
const defaultMaxJSON = 64 << 20

// ErrInsecureURL reports an endpoint that is not an https:// URL. Keys are
// only ever sent over HTTPS.
var ErrInsecureURL = errors.New("internet archive endpoint must use https")

// errTooManyRedirects stops a redirect chain longer than 10.
var errTooManyRedirects = errors.New("stopped after 10 redirects")

// RetryPolicy controls retries of failed requests: transient network errors, HTTP 429
// and 5xx (including IA-S3's 503 SlowDown). The n-th retry waits a random
// time in [d/2, d] with d = BaseDelay·2^(n-1) capped at MaxDelay, or longer
// when the server sends Retry-After.
type RetryPolicy struct {
	// MaxAttempts is the total number of tries, at least 1.
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
}

// DefaultRetryPolicy returns the policy used when none is configured.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{MaxAttempts: 8, BaseDelay: 2 * time.Second, MaxDelay: 2 * time.Minute}
}

// backoff returns the jittered delay before retry number attempt (1-based).
func (p RetryPolicy) backoff(attempt int) time.Duration {
	d := p.BaseDelay
	for i := 1; i < attempt && d < p.MaxDelay; i++ {
		d *= 2
	}
	d = min(d, p.MaxDelay)
	if d <= 0 {
		return 0
	}
	half := d / 2
	return half + rand.N(d-half+1) // #nosec G404 -- jitter needs no cryptographic randomness
}

// Client talks to archive.org. It implements ports.Archive. A Client is safe
// for concurrent use.
type Client struct {
	creds         Credentials
	archiveURL    string
	s3URL         string
	http          *http.Client
	retry         RetryPolicy
	sleep         func(context.Context, time.Duration) error
	now           func() time.Time
	identifier    func(domain.Info) string
	userAgent     string
	pollInterval  time.Duration
	verifyTimeout time.Duration
	// maxJSON caps the size of a Metadata API or search answer.
	maxJSON int64
	// upLimit, when set, caps the combined upload speed.
	upLimit *rateLimiter
	// stallTimeout abandons an upload attempt whose body stops moving.
	stallTimeout time.Duration
	// timeouts configures the built-in HTTP client; unused when
	// WithHTTPClient supplies one.
	timeouts timeouts
	// requestTimeout bounds each attempt of a metadata or search GET.
	// Zero means no limit (a client from WithHTTPClient sets its own).
	requestTimeout time.Duration
}

// Client implements the Archive port.
var _ ports.Archive = (*Client)(nil)

// Option configures a Client.
type Option func(*Client)

// WithArchiveURL sets the base URL of the Metadata and search APIs
// (default https://archive.org). It must be https.
func WithArchiveURL(u string) Option {
	return func(c *Client) { c.archiveURL = strings.TrimRight(u, "/") }
}

// WithS3URL sets the base URL of IA-S3 (default https://s3.us.archive.org).
// It must be https.
func WithS3URL(u string) Option {
	return func(c *Client) { c.s3URL = strings.TrimRight(u, "/") }
}

// WithHTTPClient sets the HTTP client. nil keeps the default, which limits
// dialing and the TLS handshake to 30 s, waits up to 15 min for response
// headers, and gives each Metadata API or search request 2 min. A client
// set here replaces all of these limits with its own.
func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) {
		if h != nil {
			c.http = h
		}
	}
}

// WithRetry sets the retry policy. A policy with MaxAttempts < 1 keeps the
// default.
func WithRetry(p RetryPolicy) Option {
	return func(c *Client) {
		if p.MaxAttempts >= 1 {
			c.retry = p
		}
	}
}

// WithSleep replaces the function used to wait between retries and polls.
// It must return ctx.Err() when ctx ends first. nil keeps the default.
func WithSleep(sleep func(ctx context.Context, d time.Duration) error) Option {
	return func(c *Client) {
		if sleep != nil {
			c.sleep = sleep
		}
	}
}

// WithClock replaces time.Now, used to interpret Retry-After dates.
func WithClock(now func() time.Time) Option {
	return func(c *Client) {
		if now != nil {
			c.now = now
		}
	}
}

// WithIdentifier sets the function that computes the tubeup identifier of a
// video (metadata.Identifier). Find needs it.
func WithIdentifier(f func(domain.Info) string) Option {
	return func(c *Client) { c.identifier = f }
}

// WithUserAgent sets the User-Agent header, e.g. "YT2Aorg/0.1.0".
func WithUserAgent(ua string) Option {
	return func(c *Client) {
		if ua != "" {
			c.userAgent = ua
		}
	}
}

// WithVerifyPolling sets how often Verify polls the Metadata API and how long
// it waits in total. Zero values keep the defaults (30 s, 30 min).
func WithVerifyPolling(interval, timeout time.Duration) Option {
	return func(c *Client) {
		if interval > 0 {
			c.pollInterval = interval
		}
		if timeout > 0 {
			c.verifyTimeout = timeout
		}
	}
}

// New returns a Client that authenticates with creds.
func New(creds Credentials, opts ...Option) (*Client, error) {
	c := &Client{
		creds:         creds,
		archiveURL:    DefaultArchiveURL,
		s3URL:         DefaultS3URL,
		retry:         DefaultRetryPolicy(),
		sleep:         sleepContext,
		now:           time.Now,
		userAgent:     "YT2Aorg",
		pollInterval:  30 * time.Second,
		verifyTimeout: 30 * time.Minute,
		maxJSON:       defaultMaxJSON,
		stallTimeout:  DefaultUploadStallTimeout,
		timeouts:      defaultTimeouts(),
	}
	for _, opt := range opts {
		opt(c)
	}
	if c.http == nil {
		c.http = &http.Client{Transport: newTransport(c.timeouts)}
		c.requestTimeout = c.timeouts.request
	}
	if c.upLimit != nil {
		c.upLimit.now, c.upLimit.sleep = c.now, c.sleep
	}
	for _, u := range []string{c.archiveURL, c.s3URL} {
		if p, err := url.Parse(u); err != nil || p.Scheme != "https" || p.Host == "" {
			return nil, fmt.Errorf("%w: %q", ErrInsecureURL, u)
		}
	}
	c.http = withRedirectPolicy(c.http)
	return c, nil
}

// withRedirectPolicy returns a shallow copy of h whose redirect policy
// enforces the client's rules before h's own: redirects of requests other
// than GET and HEAD (the IA-S3 PUTs) and of any request that carries the keys
// are never followed, and redirects only go to https URLs. h itself is left
// unchanged.
func withRedirectPolicy(h *http.Client) *http.Client {
	hc := *h
	next := h.CheckRedirect
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		m := via[0].Method
		if m != http.MethodGet && m != http.MethodHead || via[0].Header.Get("Authorization") != "" {
			// Hand the 3xx back to the caller: following it could resend
			// the Authorization header, and turns a PUT into a GET.
			return http.ErrUseLastResponse
		}
		if err := httpsOnlyRedirect(req, via); err != nil {
			return err
		}
		if next != nil {
			return next(req, via)
		}
		return nil
	}
	return &hc
}

// String describes the client without its credentials.
func (c *Client) String() string {
	return "iarchive.Client{archive: " + c.archiveURL + ", s3: " + c.s3URL + ", credentials: " + c.creds.String() + "}"
}

// GoString is the %#v form; it is redacted like String.
func (c *Client) GoString() string { return c.String() }

func httpsOnlyRedirect(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("%w: redirect to %s", ErrInsecureURL, req.URL.Redacted())
	}
	if len(via) >= 10 {
		return errTooManyRedirects
	}
	return nil
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// httpError is a failed HTTP response, with the S3 error code when the body
// carried one. Message is redacted of credentials.
type httpError struct {
	Status  int
	Code    string
	Message string
}

func (e *httpError) Error() string {
	s := "HTTP " + strconv.Itoa(e.Status)
	if e.Code != "" {
		s += " " + e.Code
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

// readHTTPError consumes and closes resp.Body and describes the failure.
func (c *Client) readHTTPError(resp *http.Response) *httpError {
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	e := &httpError{Status: resp.StatusCode}
	var s3 struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	if xml.Unmarshal(body, &s3) == nil {
		e.Code, e.Message = s3.Code, s3.Message
	}
	e.Code, e.Message = c.redact(strings.TrimSpace(e.Code)), c.redact(strings.TrimSpace(e.Message))
	return e
}

// redact removes the client's keys from s.
func (c *Client) redact(s string) string {
	for _, secret := range []string{c.creds.SecretKey, c.creds.AccessKey} {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, redacted)
		}
	}
	return s
}

// redactedError is an error whose message has the client's keys removed.
// It keeps the original error in the chain for errors.Is and errors.As.
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

// redactErr wraps err so that its message never contains the keys.
func (c *Client) redactErr(err error) error {
	if err == nil {
		return nil
	}
	return &redactedError{msg: c.redact(err.Error()), err: err}
}

// retryableTransport reports whether an error of http.Client.Do may succeed
// when the request is sent again. Redirect-policy rejections, too many
// redirects and certificate or TLS protocol failures are permanent; other
// transport errors (resets, EOF, timeouts, DNS) are treated as transient.
func retryableTransport(err error) bool {
	var (
		certErr    *tls.CertificateVerificationError
		unknownCA  x509.UnknownAuthorityError
		hostErr    x509.HostnameError
		invalidErr x509.CertificateInvalidError
		recordErr  tls.RecordHeaderError
	)
	switch {
	case errors.Is(err, ErrInsecureURL), errors.Is(err, errTooManyRedirects),
		errors.As(err, &certErr), errors.As(err, &unknownCA), errors.As(err, &hostErr),
		errors.As(err, &invalidErr), errors.As(err, &recordErr):
		return false
	}
	return true
}

func retryable(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

// refusedError marks a request that the server turned down at every attempt,
// so that it had no effect. After a lost answer or an internal server error
// nobody can tell, and the mark is missing.
type refusedError struct{ err error }

func (e *refusedError) Error() string { return e.err.Error() }
func (e *refusedError) Unwrap() error { return e.err }

// turnedDown reports whether status means that the server did not act on the
// request: it was busy (SlowDown), or the request was not acceptable.
func turnedDown(status int) bool {
	return status == http.StatusServiceUnavailable || status < 500
}

// do sends the request built by build, retrying per the policy. build is
// called once per attempt so request bodies can be reopened. Any response
// that is not retryable is returned to the caller, who must close its body.
func (c *Client) do(ctx context.Context, build func(context.Context) (*http.Request, error)) (*http.Response, error) {
	return c.doAttempts(ctx, build, 0, 0)
}

// doBuffered is do for small answers: each attempt, reading the body
// included, ends after timeout (when > 0), and the returned response holds
// at most limit bytes of the body in memory. A timed-out or broken attempt
// is retried like any transient network error.
func (c *Client) doBuffered(ctx context.Context, timeout time.Duration, limit int64, build func(context.Context) (*http.Request, error)) (*http.Response, error) {
	return c.doAttempts(ctx, build, timeout, limit)
}

// doAttempts implements do and doBuffered; limit > 0 selects buffering.
func (c *Client) doAttempts(ctx context.Context, build func(context.Context) (*http.Request, error), timeout time.Duration, limit int64) (*http.Response, error) {
	refused := true
	for attempt := 1; ; attempt++ {
		actx, cancel := ctx, context.CancelFunc(func() {})
		if timeout > 0 {
			actx, cancel = context.WithTimeout(ctx, timeout)
		}
		req, err := build(actx)
		if err != nil {
			cancel()
			return nil, err
		}
		req.Header.Set("User-Agent", c.userAgent)
		var wait time.Duration
		resp, err := c.http.Do(req)
		if err == nil && limit > 0 && !retryable(resp.StatusCode) {
			resp, err = buffer(resp, limit)
		}
		cancel()
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			refused = false
			err = c.redactErr(err)
			if !retryableTransport(err) {
				return nil, fmt.Errorf("%s %s: %w", req.Method, req.URL.Redacted(), err)
			}
		case retryable(resp.StatusCode):
			wait = c.retryAfter(resp.Header.Get("Retry-After"))
			refused = refused && turnedDown(resp.StatusCode)
			err = c.readHTTPError(resp)
		default:
			return resp, nil
		}
		if attempt >= c.retry.MaxAttempts {
			err = fmt.Errorf("%s %s: giving up after %d attempts: %w", req.Method, req.URL.Redacted(), attempt, err)
			if refused {
				err = &refusedError{err}
			}
			return nil, err
		}
		if err := c.sleep(ctx, max(wait, c.retry.backoff(attempt))); err != nil {
			return nil, err
		}
	}
}

// retryAfter parses a Retry-After header (seconds or HTTP date); 0 when
// absent, invalid or in the past.
func (c *Client) retryAfter(h string) time.Duration {
	if h == "" {
		return 0
	}
	if s, err := strconv.Atoi(h); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		return max(t.Sub(c.now()), 0)
	}
	return 0
}
