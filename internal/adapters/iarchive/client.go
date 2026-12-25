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
//
// An upload has more patience with an overloaded archive: see BusyPatience.
// Lookups never have it, so that they cannot hang for hours; they give up with
// domain.ErrArchiveBusy.
type RetryPolicy struct {
	// MaxAttempts is the total number of tries, at least 1. For an upload
	// with BusyPatience it is the number of tries in a row that fail for
	// another reason than an overload.
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
	// BusyPatience is how long the upload of one file keeps trying while the
	// archive is overloaded. That is an HTTP 429, or a 503 while the archive's own load
	// check does not say that there is room; a 503 with room is a refusal of
	// this upload and one of MaxAttempts (see overload.go). The patience is
	// the sum of the waits between those tries, not time on the clock, so
	// that it does not depend on how long the tries take or on a clock that
	// jumps. While it lasts, an overload is not one of MaxAttempts, and the
	// count of the other failures starts again after it: an overloaded
	// archive can mix bad gateways and broken connections into its answers,
	// and they must not add up to the end of the upload. Zero keeps the old
	// behaviour: an overload is one of MaxAttempts.
	BusyPatience time.Duration
	// BusyMaxDelay caps one wait while the archive is busy: the n-th busy
	// answer is followed by a random wait in [d/2, d] with
	// d = BaseDelay·2^(n-1) capped at BusyMaxDelay. Zero means MaxDelay.
	BusyMaxDelay time.Duration
}

// DefaultRetryPolicy returns the policy used when none is configured. It
// waits out an overloaded archive for up to a day, because giving up earlier
// means downloading the video again.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxAttempts: 8, BaseDelay: 2 * time.Second, MaxDelay: 2 * time.Minute,
		BusyPatience: 24 * time.Hour, BusyMaxDelay: 10 * time.Minute,
	}
}

// minBusyWait is the wait after a busy answer when the policy has no delays.
// Without it such a policy would never use up its patience.
const minBusyWait = time.Second

// backoff returns the jittered delay before retry number attempt (1-based).
func (p RetryPolicy) backoff(attempt int) time.Duration {
	return jittered(p.BaseDelay, p.MaxDelay, attempt)
}

// busyBackoff returns the jittered delay after the n-th busy answer (1-based).
func (p RetryPolicy) busyBackoff(n int) time.Duration {
	return jittered(p.BaseDelay, p.longestWait(), n)
}

// longestWait is the cap of one wait after a busy answer.
func (p RetryPolicy) longestWait() time.Duration {
	if p.BusyMaxDelay > 0 {
		return p.BusyMaxDelay
	}
	return p.MaxDelay
}

// busyWait returns the wait after the n-th busy answer: the longer of the
// server's Retry-After and the busy backoff, but never more than the patience
// that is left.
func (p RetryPolicy) busyWait(n int, retryAfter, left time.Duration) time.Duration {
	wait := max(retryAfter, p.busyBackoff(n))
	if wait <= 0 {
		wait = minBusyWait
	}
	return min(wait, left)
}

// jittered returns a random time in [d/2, d] with d = base·2^(n-1) capped at
// limit, and 0 when d is not positive.
func jittered(base, limit time.Duration, n int) time.Duration {
	d := base
	for i := 1; i < n && d < limit; i++ {
		d *= 2
	}
	d = min(d, limit)
	if d <= 0 {
		return 0
	}
	half := d / 2
	return half + rand.N(d-half+1) // #nosec G404 -- jitter needs no cryptographic randomness
}

// BusyNotice describes one wait of an upload for an archive that answered
// that it is busy. It never holds the access keys.
type BusyNotice struct {
	// Method and URL name the request. The URL is without a password and
	// without the keys.
	Method string
	URL    string
	// Status is the HTTP status of the answer, 503 or 429, and Code its S3
	// error code, such as "SlowDown", when the answer has one.
	Status int
	Code   string
	// Reason is what the answer says beyond that, without account names.
	Reason string
	// Wait is the wait that starts now, Waited the sum of the waits of this
	// request before it, and Patience the most that the request waits in all.
	Wait     time.Duration
	Waited   time.Duration
	Patience time.Duration
	// Try counts the tries of this request so far, this one included.
	Try int
}

// Client talks to archive.org. It implements ports.Archive. A Client is safe
// for concurrent use.
type Client struct {
	keys          *keyring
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
	// busyNotice, when set, is told about every wait for a busy archive.
	busyNotice func(BusyNotice)
	// refusals, when set, remembers what the archive refused.
	refusals RefusalMemory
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

// WithBusyNotice sets a function that is called once before every wait of an
// upload for a busy archive (RetryPolicy.BusyPatience), so that the caller
// can log it. It runs on the goroutine of the upload, which goes on only when
// it returns: it must not block. nil means no notice.
func WithBusyNotice(notice func(BusyNotice)) Option {
	return func(c *Client) { c.busyNotice = notice }
}

// RefusalMemory remembers, beyond one run, the items whose upload the archive
// refused, and whether one of them holds back every upload.
type RefusalMemory interface {
	ports.UploadHolds
	Refusal(ctx context.Context, identifier string) (domain.Refusal, bool, error)
	RememberRefusal(ctx context.Context, refusal domain.Refusal) error
}

// WithRefusalMemory makes Upload and Append remember a refused upload, and send
// nothing to an item that the memory holds. They then fail as the upload did. During
// a hold they send nothing at all, and fail with domain.ErrUploadsHeld.
func WithRefusalMemory(memory RefusalMemory) Option {
	return func(c *Client) { c.refusals = memory }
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
// it waits in total. Zero values keep the defaults (30 s, 6 h). After half an
// hour of waiting Verify polls five times less often.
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
		keys:          newKeyring(creds),
		archiveURL:    DefaultArchiveURL,
		s3URL:         DefaultS3URL,
		retry:         DefaultRetryPolicy(),
		sleep:         sleepContext,
		now:           time.Now,
		userAgent:     "YT2Aorg",
		pollInterval:  defaultPollInterval,
		verifyTimeout: defaultVerifyTimeout,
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
		withKeys := via[0].Header.Get("Authorization") != "" || via[0].URL.Query().Has("accesskey")
		if m != http.MethodGet && m != http.MethodHead || withKeys {
			// Hand the 3xx back to the caller: following it could resend
			// the Authorization header or name an address with a key as the
			// referrer, and turns a PUT into a GET.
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
	return "iarchive.Client{archive: " + c.archiveURL + ", s3: " + c.s3URL + ", credentials: " + c.keys.get().String() + "}"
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
	// Reason is what the answer says beyond the general message, without
	// account names. IA-S3 puts there why it turned an upload down.
	Reason string
	// Spam says that the archive's spam check refused the request.
	Spam bool
}

func (e *httpError) Error() string {
	s := "HTTP " + strconv.Itoa(e.Status)
	if e.Code != "" {
		s += " " + e.Code
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	if e.Reason != "" {
		s += " (" + e.Reason + ")"
	}
	return s
}

// readHTTPError consumes and closes resp.Body and describes the failure.
func (c *Client) readHTTPError(resp *http.Response) *httpError {
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	e := &httpError{Status: resp.StatusCode}
	var s3 struct {
		Code      string `xml:"Code"`
		Message   string `xml:"Message"`
		Resource  string `xml:"Resource"`
		RequestID string `xml:"RequestId"`
	}
	e.Spam = looksLikeSpam(body)
	if xml.Unmarshal(body, &s3) == nil {
		e.Code, e.Message, e.Reason = s3.Code, s3.Message, c.reason(s3.Resource)
		if id := c.reason(s3.RequestID); e.Spam && id != "" {
			// The archive's staff finds the refusal by this number.
			e.Reason = strings.TrimSpace(e.Reason + " Request " + id)
		}
	}
	e.Code, e.Message = c.withoutAccounts(strings.TrimSpace(e.Code)), c.withoutAccounts(strings.TrimSpace(e.Message))
	return e
}

// redact removes the client's keys from s.
func (c *Client) redact(s string) string {
	for _, secret := range c.keys.secrets() {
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

// busy reports whether status is one that the archive uses when it has no room
// for a request right now: IA-S3's "503 SlowDown", or 429. A 503 alone does not
// prove it, see overload.go.
func busy(status int) bool {
	return status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests
}

// exchange says how doAttempts sends one request.
type exchange struct {
	// build makes the request of one attempt, so that a body can be reopened.
	build func(context.Context) (*http.Request, error)
	// beforeRetry, when set, is asked before every attempt but the first.
	// afterBusy says that the attempt before it was turned down by a busy
	// archive. An error ends the request.
	beforeRetry func(ctx context.Context, afterBusy bool) error
	// timeout, when > 0, ends each attempt, reading the answer included.
	timeout time.Duration
	// limit, when > 0, keeps at most this many bytes of the answer, in memory.
	limit int64
	// overloaded, set for uploads only, asks whether the archive has no room
	// right now. A refusal is then waited out (RetryPolicy.BusyPatience).
	// Lookups have none: they must never hang for hours.
	overloaded func(context.Context) bool
	// settle, set for uploads only, is told about the end of every attempt, also of a
	// successful one. Its error ends the request.
	settle func(context.Context, failure) error
}

// settled is settle for every kind of request.
func (x exchange) settled(ctx context.Context, failed failure) error {
	if x.settle == nil {
		return nil
	}
	return x.settle(ctx, failed)
}

// askBeforeRetry asks x.beforeRetry, if there is one, before every attempt
// but the first.
func (x exchange) askBeforeRetry(ctx context.Context, state attempts) error {
	if state.tries == 0 || x.beforeRetry == nil {
		return nil
	}
	return x.beforeRetry(ctx, state.afterBusy)
}

// failure is an attempt that may be tried again.
type failure struct {
	// err says what went wrong, without the keys.
	err error
	// status is the HTTP status of the answer, 0 when none arrived, and code
	// its S3 error code, if any.
	status int
	code   string
	// reason is why the server turned the request down, if it said so, and
	// spam that its spam check did.
	reason string
	spam   bool
	// retryAfter is the wait that the server asked for, or 0.
	retryAfter time.Duration
}

// attempts is what doAttempts remembers between the attempts of one request.
type attempts struct {
	// tries counts all attempts, failures those that count toward
	// MaxAttempts since the latest busy answer that was waited out, and
	// busyWaits those busy answers.
	tries, failures, busyWaits int
	// waited is the sum of the waits for a busy archive.
	waited time.Duration
	// refusals counts those of failures in which the archive refused the
	// upload although it had room.
	refusals int
	// refused stays true while every attempt was turned down.
	refused bool
	// afterBusy says that the latest attempt got a busy answer.
	afterBusy bool
}

// mark adds the refusedError mark to err when every attempt was turned down.
func (a *attempts) mark(err error) error {
	if a.refused {
		return &refusedError{err}
	}
	return err
}

// doBuffered sends a request with a small answer, retrying per the policy:
// each attempt, reading the body included, ends after timeout (when > 0), and
// the returned response holds at most limit bytes of the body in memory. A
// timed-out or broken attempt is retried like any transient network error.
// It has no patience with a busy archive: a busy answer is one of MaxAttempts.
func (c *Client) doBuffered(ctx context.Context, timeout time.Duration, limit int64, build func(context.Context) (*http.Request, error)) (*http.Response, error) {
	return c.doAttempts(ctx, exchange{build: build, timeout: timeout, limit: limit})
}

// doAttempts sends the request of x until there is an answer to hand on, the
// attempts are used up or, for a patient request, the patience with a busy
// archive is. x.build is called once per attempt so that a request body can
// be reopened. Any response that is not retryable is returned to the caller,
// who must close its body. doBuffered and putFile send through it.
func (c *Client) doAttempts(ctx context.Context, x exchange) (*http.Response, error) {
	state := attempts{refused: true}
	for {
		if err := x.askBeforeRetry(ctx, state); err != nil {
			return nil, err
		}
		req, resp, err := c.attempt(ctx, x)
		if req == nil {
			return nil, err
		}
		state.tries++
		var failed failure
		switch {
		case err != nil:
			if ctx.Err() != nil {
				_ = x.settled(ctx, failure{err: err}) // what is known by now is noted
				return nil, ctx.Err()
			}
			state.refused = false
			failed.err = c.redactErr(err)
			if !retryableTransport(failed.err) {
				return nil, fmt.Errorf("%s %s: %w", req.Method, req.URL.Redacted(), failed.err)
			}
		case retryable(resp.StatusCode):
			failed = c.failedAnswer(resp)
			state.refused = state.refused && turnedDown(failed.status)
		default:
			return c.finalAnswer(ctx, x, resp)
		}
		if err := x.settled(ctx, failed); err != nil {
			return nil, fmt.Errorf("%s %s: %w", req.Method, req.URL.Redacted(), err)
		}
		wait, err := c.waitAfter(ctx, req, x, &state, failed)
		if err != nil {
			return nil, err
		}
		if err := c.sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// finalAnswer hands an answer on that no other attempt follows.
func (c *Client) finalAnswer(ctx context.Context, x exchange, resp *http.Response) (*http.Response, error) {
	failed := failure{status: resp.StatusCode, err: fmt.Errorf("HTTP %d", resp.StatusCode)}
	if err := x.settled(ctx, failed); err != nil {
		_ = resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

// attempt sends the request of x once. The request is nil when it could not
// be built. The time limit of the attempt ends when attempt returns. The answer
// to an upload is read later, so it gets its limit here: see limitAnswer.
func (c *Client) attempt(ctx context.Context, x exchange) (*http.Request, *http.Response, error) {
	actx, cancel := ctx, context.CancelFunc(func() {})
	upload := x.overloaded != nil
	switch {
	case x.timeout > 0:
		actx, cancel = context.WithTimeout(ctx, x.timeout)
	case upload:
		actx, cancel = context.WithCancel(ctx)
	}
	req, err := x.build(actx)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	req.Header.Set("User-Agent", c.userAgent)
	resp, err := c.http.Do(req)
	if upload && err == nil {
		c.limitAnswer(resp, cancel)
		return req, resp, nil
	}
	defer cancel()
	if err == nil && x.limit > 0 && !retryable(resp.StatusCode) {
		resp, err = buffer(resp, x.limit)
	}
	return req, resp, err
}

// failedAnswer reads and closes an answer that asks to try again.
func (c *Client) failedAnswer(resp *http.Response) failure {
	wait := c.retryAfter(resp.Header.Get("Retry-After"))
	e := c.readHTTPError(resp)
	return failure{err: e, status: e.Status, code: e.Code, reason: e.Reason, spam: e.Spam, retryAfter: wait}
}

// waitAfter decides what follows a failed attempt: the wait before the next
// one, or the error that ends the request. A spam verdict on an upload is final.
// Any other refusal is waited out when the archive is overloaded; when it has
// room, the refusal is about this upload and counts like any other failure.
func (c *Client) waitAfter(ctx context.Context, req *http.Request, x exchange, state *attempts, failed failure) (time.Duration, error) {
	state.afterBusy = busy(failed.status)
	upload := x.overloaded != nil
	if upload && failed.spam {
		return 0, state.mark(fmt.Errorf("%s %s: %w: %w", req.Method, req.URL.Redacted(), domain.ErrArchiveSpam, failed.err))
	}
	patient := upload && state.afterBusy && c.retry.BusyPatience > 0
	if patient && (failed.status == http.StatusTooManyRequests || x.overloaded(ctx)) {
		return c.waitForRoom(ctx, req, state, failed)
	}
	state.failures++
	if patient {
		state.refusals++
	}
	if state.failures >= c.retry.MaxAttempts {
		// Most, not all: a connection can break while the archive refuses a
		// large file. One refusal in an outage does not mean anything.
		if 2*state.refusals > state.failures {
			failed.err = fmt.Errorf("%w: %w", domain.ErrArchiveRefused, failed.err)
		}
		if !upload {
			failed.err = lookupFailure(failed)
		}
		return 0, state.mark(fmt.Errorf("%s %s: giving up after %d attempts: %w",
			req.Method, req.URL.Redacted(), state.tries, failed.err))
	}
	wait := failed.retryAfter
	if patient {
		// Only an overload is worth a long wait, and that has a limit.
		wait = min(wait, c.retry.longestWait())
	}
	return max(wait, c.retry.backoff(state.failures)), nil
}

// lookupFailure is the error of a look-up that gave up. It has no patience, but when the
// archive asked for fewer requests, or its service was not available, giving up is not
// the video's fault, and the caller can tell.
func lookupFailure(failed failure) error {
	switch {
	case failed.status == http.StatusTooManyRequests || failed.code == "SlowDown":
		return fmt.Errorf("%w: %w", domain.ErrLookupBusy, failed.err)
	case failed.status == http.StatusServiceUnavailable:
		return fmt.Errorf("%w: %w", domain.ErrArchiveDown, failed.err)
	}
	return failed.err
}

// waitForRoom handles a busy answer to a patient request. It returns the
// wait before the next attempt and tells the caller's notice about it. When
// the patience is used up, the error is domain.ErrArchiveBusy.
//
// A busy answer shows that the archive is there and only has no room, so the
// failures before it are over and their count starts again. The request still
// ends: every busy answer uses up some of the patience.
func (c *Client) waitForRoom(ctx context.Context, req *http.Request, state *attempts, failed failure) (time.Duration, error) {
	left := c.retry.BusyPatience - state.waited
	if left <= 0 {
		return 0, state.mark(fmt.Errorf("%s %s: %w: waited %s in %d tries: %w",
			req.Method, req.URL.Redacted(), domain.ErrArchiveBusy, state.waited, state.tries, failed.err))
	}
	state.failures, state.refusals = 0, 0
	state.busyWaits++
	wait := c.retry.busyWait(state.busyWaits, failed.retryAfter, left)
	if c.busyNotice != nil {
		c.busyNotice(BusyNotice{
			Method: req.Method, URL: c.redact(req.URL.Redacted()), Status: failed.status, Code: failed.code, Reason: failed.reason,
			Wait: wait, Waited: state.waited, Patience: c.retry.BusyPatience, Try: state.tries,
		})
	}
	ports.ReportArchiveWait(ctx, wait)
	state.waited += wait
	return wait, nil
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
