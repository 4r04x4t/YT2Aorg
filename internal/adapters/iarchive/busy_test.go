package iarchive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// patient returns a retry policy that waits out a busy archive for patience.
// Other failures end after three tries; the busy waits grow from 1 s to 8 s.
func patient(patience time.Duration) RetryPolicy {
	return RetryPolicy{
		MaxAttempts: 3, BaseDelay: time.Second, MaxDelay: 4 * time.Second,
		BusyPatience: patience, BusyMaxDelay: 8 * time.Second,
	}
}

// checkBusyWaits checks that waits follow the capped, jittered busy backoff
// of p and never exceed its patience. It returns their sum.
func checkBusyWaits(t *testing.T, p RetryPolicy, waits []time.Duration) time.Duration {
	t.Helper()
	var sum time.Duration
	d := p.BaseDelay
	for i, wait := range waits {
		left := p.BusyPatience - sum
		if lo, hi := min(d/2, left), min(d, left); wait < lo || wait > hi {
			t.Errorf("wait %d = %v, want within [%v, %v]", i+1, wait, lo, hi)
		}
		sum += wait
		d = min(2*d, p.BusyMaxDelay)
	}
	if sum > p.BusyPatience {
		t.Errorf("waited %v in total, more than the patience %v", sum, p.BusyPatience)
	}
	return sum
}

// refuseFile makes fake answer the PUTs of the file with the given suffix by
// answer, for the first times attempts.
func refuseFile(fake *fakeIA, suffix string, times int, answer func(http.ResponseWriter)) {
	fake.putHook = func(w http.ResponseWriter, r *http.Request, attempt int) bool {
		if !strings.HasSuffix(r.URL.Path, suffix) || attempt > times {
			return false
		}
		answer(w)
		return true
	}
}

const forever = 1 << 30

func TestDefaultRetryPolicyIsPatient(t *testing.T) {
	want := RetryPolicy{
		MaxAttempts: 8, BaseDelay: 2 * time.Second, MaxDelay: 2 * time.Minute,
		BusyPatience: 24 * time.Hour, BusyMaxDelay: 10 * time.Minute,
	}
	if got := DefaultRetryPolicy(); got != want {
		t.Errorf("DefaultRetryPolicy() = %+v, want %+v", got, want)
	}
}

func TestBusyBackoffGrowsWithJitterAndCap(t *testing.T) {
	for _, tt := range []struct {
		name   string
		policy RetryPolicy
		want   []time.Duration // the upper bound of every wait
	}{
		{"own cap", patient(time.Hour), []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second}},
		{
			"no cap means MaxDelay", RetryPolicy{BaseDelay: time.Second, MaxDelay: 2 * time.Second},
			[]time.Duration{time.Second, 2 * time.Second, 2 * time.Second},
		},
		{"no delays", RetryPolicy{}, []time.Duration{0, 0}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for n, want := range tt.want {
				for range 50 {
					if d := tt.policy.busyBackoff(n + 1); d < want/2 || d > want {
						t.Fatalf("busy answer %d: delay %v outside [%v, %v]", n+1, d, want/2, want)
					}
				}
			}
		})
	}
}

// TestUploadWaitsOutBusyArchive covers an archive that refuses more often
// than MaxAttempts allows and then takes the file.
func TestUploadWaitsOutBusyArchive(t *testing.T) {
	const refusals = 10
	policy := patient(time.Hour)
	for name, send := range map[string]func(context.Context, *Client, domain.Item) error{
		"upload": func(ctx context.Context, c *Client, item domain.Item) error { return c.Upload(ctx, item) },
		"append": func(ctx context.Context, c *Client, item domain.Item) error { return c.Append(ctx, item) },
	} {
		t.Run(name, func(t *testing.T) {
			item := testItem(t, map[string]string{"a.webm": "video", "a.info.json": "{}"}, "a.webm", "a.info.json")
			fake := newFakeIA(t)
			refuseFile(fake, ".webm", refusals, slowDown)
			c, rec := newTestClient(t, fake, WithRetry(policy))
			if err := send(t.Context(), c, item); err != nil {
				t.Fatalf("a busy archive that recovers must not fail the upload: %v", err)
			}
			if got := len(fake.recordedPuts()); got != 2 {
				t.Errorf("stored %d files, want 2", got)
			}
			waits := rec.all()
			if len(waits) != refusals {
				t.Errorf("waited %d times, want %d: %v", len(waits), refusals, waits)
			}
			checkBusyWaits(t, policy, waits)
		})
	}
}

// TestReplaceWaitsOutBusyArchive checks that the repair of one file sends it
// the way uploads do.
func TestReplaceWaitsOutBusyArchive(t *testing.T) {
	const refusals = 10
	policy := patient(time.Hour)
	item := testItem(t, map[string]string{"a.webm": "new!"}, "a.webm")
	fake := newFakeIA(t)
	refuseFile(fake, ".webm", refusals, slowDown)
	fake.metadataHook = func(w http.ResponseWriter, _ string, _ int) bool {
		listed := "old"
		if len(fake.recordedPuts()) > 0 {
			listed = "new!"
		}
		fmt.Fprint(w, filesDoc([3]string{"a.webm", fmt.Sprint(len(listed)), md5hex(listed)}))
		return true
	}
	c, rec := newTestClient(t, fake, WithRetry(policy))
	if err := c.Replace(t.Context(), item.Identifier, item.Files[0], int64(len("old")), md5hex("old")); err != nil {
		t.Fatalf("a busy archive that recovers must not fail the replacement: %v", err)
	}
	if waits := rec.all(); len(waits) != refusals {
		t.Errorf("waited %d times, want %d: %v", len(waits), refusals, waits)
	}
	checkBusyWaits(t, policy, rec.all())
}

// TestBusyPatienceRunsOut covers an archive that stays busy. Only a refusal
// of the first file proves that the upload left nothing behind.
func TestBusyPatienceRunsOut(t *testing.T) {
	policy := patient(time.Minute)
	for _, tt := range []struct {
		name    string
		refused string
		nothing bool
		stored  int
	}{
		{"first file", "a.webm", true, 0},
		{"later file", "a.info.json", false, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			item := testItem(t, map[string]string{"a.webm": "video", "a.info.json": "{}"}, "a.webm", "a.info.json")
			fake := newFakeIA(t)
			refuseFile(fake, tt.refused, forever, slowDown)
			c, rec := newTestClient(t, fake, WithRetry(policy))
			err := c.Upload(t.Context(), item)
			if !errors.Is(err, domain.ErrArchiveBusy) {
				t.Fatalf("err = %v, want domain.ErrArchiveBusy", err)
			}
			if errors.Is(err, domain.ErrNothingUploaded) != tt.nothing {
				t.Errorf("err = %v, want ErrNothingUploaded: %t", err, tt.nothing)
			}
			waits := rec.all()
			if sum := checkBusyWaits(t, policy, waits); sum != policy.BusyPatience {
				t.Errorf("waited %v in total, want all of the patience %v", sum, policy.BusyPatience)
			}
			tries := len(waits) + 1
			path := "/" + item.Identifier + "/" + tt.refused
			for _, part := range []string{
				"PUT https://", path, "waited 1m0s", fmt.Sprintf("%d tries", tries),
				"HTTP 503 SlowDown", "Please reduce your request rate",
			} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not mention %q", err, part)
				}
			}
			assertNoSecret(t, err.Error())
			fake.mu.Lock()
			sent := fake.attempts[path]
			fake.mu.Unlock()
			if sent != tries || len(fake.recordedPuts()) != tt.stored {
				t.Errorf("sent %d requests and stored %d files, want %d and %d",
					sent, len(fake.recordedPuts()), tries, tt.stored)
			}
		})
	}
}

// TestBusyPatienceRunsOutWithoutDelays checks that a policy without delays
// still uses up its patience instead of asking a busy archive forever.
func TestBusyPatienceRunsOutWithoutDelays(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	fake := newFakeIA(t)
	refuseFile(fake, ".webm", forever, slowDown)
	var waits []time.Duration
	c, _ := newTestClient(t, fake, WithRetry(RetryPolicy{MaxAttempts: 2, BusyPatience: 5 * time.Second}),
		WithSleep(func(ctx context.Context, d time.Duration) error {
			if waits = append(waits, d); len(waits) > 100 {
				return errors.New("the patience does not run out")
			}
			return ctx.Err()
		}))
	if err := c.Upload(t.Context(), item); !errors.Is(err, domain.ErrArchiveBusy) {
		t.Fatalf("err = %v, want domain.ErrArchiveBusy", err)
	}
	var sum time.Duration
	for _, wait := range waits {
		if wait <= 0 {
			t.Fatalf("a wait of %v does not use up any patience: %v", wait, waits)
		}
		sum += wait
	}
	if sum != 5*time.Second {
		t.Errorf("waited %v in total, want 5s", sum)
	}
}

// TestZeroBusyPatienceCountsBusyAnswers checks that without patience a busy
// answer is one of MaxAttempts, as it was before uploads became patient.
func TestZeroBusyPatienceCountsBusyAnswers(t *testing.T) {
	plain := RetryPolicy{MaxAttempts: 4, BaseDelay: time.Second, MaxDelay: 4 * time.Second}
	capped, negative := plain, plain
	capped.BusyMaxDelay = time.Hour
	negative.BusyPatience = -time.Hour
	for name, policy := range map[string]RetryPolicy{
		"no busy settings": plain, "busy cap without patience": capped, "negative patience": negative,
	} {
		t.Run(name, func(t *testing.T) {
			item := testItem(t, map[string]string{"a.webm": "video", "a.info.json": "{}"}, "a.webm", "a.info.json")
			fake := newFakeIA(t)
			refuseFile(fake, ".webm", forever, slowDown)
			noticed := 0
			c, rec := newTestClient(t, fake, WithRetry(policy), WithBusyNotice(func(BusyNotice) { noticed++ }))
			err := c.Upload(t.Context(), item)
			if err == nil || errors.Is(err, domain.ErrArchiveBusy) || !errors.Is(err, domain.ErrNothingUploaded) {
				t.Fatalf("err = %v, want ErrNothingUploaded without ErrArchiveBusy", err)
			}
			if !strings.Contains(err.Error(), "giving up after 4 attempts: HTTP 503 SlowDown") {
				t.Errorf("error %q has not the old shape", err)
			}
			waits := rec.all()
			if len(waits) != 3 || noticed != 0 {
				t.Fatalf("waited %v and gave %d notices, want 3 waits and no notice", waits, noticed)
			}
			for i, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
				if waits[i] < want/2 || waits[i] > want {
					t.Errorf("wait %d = %v, want within [%v, %v]", i+1, waits[i], want/2, want)
				}
			}
		})
	}
}

// TestOnlyOtherFailuresUseUpAttempts checks that busy answers are not counted
// against MaxAttempts while internal server errors still are.
func TestOnlyOtherFailuresUseUpAttempts(t *testing.T) {
	broken, tooMany, ok := status(http.StatusInternalServerError), status(http.StatusTooManyRequests), status(http.StatusOK)
	type answers = []func(http.ResponseWriter)
	for _, tt := range []struct {
		name      string
		responses answers // the last one repeats
		wantHits  int
		wantErr   string
	}{
		{"503 more often than MaxAttempts, then success", answers{slowDown, slowDown, slowDown, slowDown, slowDown, ok}, 6, ""},
		{"429 is busy too", answers{tooMany, tooMany, tooMany, tooMany, tooMany, ok}, 6, ""},
		{"internal errors end after MaxAttempts", answers{broken}, 3, "giving up after 3 attempts"},
		{"busy before the internal errors", answers{slowDown, slowDown, slowDown, slowDown, slowDown, broken}, 8, "giving up after 8 attempts"},
		{"busy between the internal errors", answers{broken, slowDown, tooMany, broken, slowDown, broken, ok}, 6, "giving up after 6 attempts"},
		{"two internal errors leave one try", answers{broken, slowDown, broken, slowDown, slowDown, ok}, 6, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var hits atomic.Int32
			h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				tt.responses[min(int(hits.Add(1)), len(tt.responses))-1](w)
			})
			c, rec := newTestClient(t, h, WithRetry(patient(time.Hour)))
			resp, err := c.do(t.Context(), func(ctx context.Context) (*http.Request, error) {
				return http.NewRequestWithContext(ctx, http.MethodGet, c.archiveURL+"/x", nil)
			})
			if err == nil {
				_ = resp.Body.Close()
			}
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatal(err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr) ||
				!strings.Contains(err.Error(), "HTTP 500") || errors.Is(err, domain.ErrArchiveBusy)):
				t.Fatalf("err = %v, want %q after an internal error", err, tt.wantErr)
			}
			if n := int(hits.Load()); n != tt.wantHits || len(rec.all()) != tt.wantHits-1 {
				t.Errorf("sent %d requests and waited %d times, want %d and %d", n, len(rec.all()), tt.wantHits, tt.wantHits-1)
			}
		})
	}
}

func TestBusyWaitEndsWithTheContext(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	fake := newFakeIA(t)
	refuseFile(fake, ".webm", forever, slowDown)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waits := 0
	c, _ := newTestClient(t, fake, WithRetry(patient(24*time.Hour)),
		WithSleep(func(ctx context.Context, _ time.Duration) error {
			waits++
			cancel()
			return ctx.Err()
		}))
	err := c.Upload(ctx, item)
	if !errors.Is(err, context.Canceled) || errors.Is(err, domain.ErrArchiveBusy) {
		t.Fatalf("err = %v, want only context.Canceled", err)
	}
	fake.mu.Lock()
	sent := fake.attempts["/"+item.Identifier+"/a.webm"]
	fake.mu.Unlock()
	if sent != 1 || waits != 1 {
		t.Errorf("sent %d requests and waited %d times, want one of each", sent, waits)
	}
}

// TestBusyWaitHonoursRetryAfter checks that the archive's own Retry-After
// outlasts the backoff, but not the patience that is left.
func TestBusyWaitHonoursRetryAfter(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	retryAfter := []string{"30", testNow.Add(time.Hour).Format(http.TimeFormat)}
	fake := newFakeIA(t)
	fake.putHook = func(w http.ResponseWriter, _ *http.Request, attempt int) bool {
		if attempt <= len(retryAfter) {
			w.Header().Set("Retry-After", retryAfter[attempt-1])
		}
		slowDown(w)
		return true
	}
	c, rec := newTestClient(t, fake, WithRetry(patient(100*time.Second)))
	if err := c.Upload(t.Context(), item); !errors.Is(err, domain.ErrArchiveBusy) {
		t.Fatalf("err = %v, want domain.ErrArchiveBusy", err)
	}
	if got, want := fmt.Sprint(rec.all()), fmt.Sprint([]time.Duration{30 * time.Second, 70 * time.Second}); got != want {
		t.Errorf("waits = %s, want %s", got, want)
	}
}

// TestBusyNoticeTellsEveryWaitWithoutKeys covers an endpoint with a password
// and an answer that repeats the keys: neither may reach the notice.
func TestBusyNoticeTellsEveryWaitWithoutKeys(t *testing.T) {
	const refusals = 3
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	fake := newFakeIA(t)
	refuseFile(fake, ".webm", refusals, s3Error(http.StatusServiceUnavailable, "SlowDown "+testAccess, "secret "+testSecret))
	withPassword := func(c *Client) {
		u, err := url.Parse(c.s3URL)
		if err != nil {
			t.Fatal(err)
		}
		u.User = url.UserPassword("uploader", testSecret)
		c.s3URL = u.String()
	}
	var notices []BusyNotice
	c, rec := newTestClient(t, fake, WithRetry(patient(time.Hour)), withPassword,
		WithBusyNotice(func(n BusyNotice) { notices = append(notices, n) }))
	if err := c.Upload(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	waits := rec.all()
	if len(notices) != refusals || len(waits) != refusals {
		t.Fatalf("%d notices for %d waits, want %d of each", len(notices), len(waits), refusals)
	}
	var waited time.Duration
	for i, got := range notices {
		assertNoSecret(t, fmt.Sprintf("%+v", got))
		want := BusyNotice{
			Method: http.MethodPut, URL: got.URL, Status: http.StatusServiceUnavailable, Code: "SlowDown " + redacted,
			Wait: waits[i], Waited: waited, Patience: time.Hour, Try: i + 1,
		}
		if got != want {
			t.Errorf("notice %d = %+v, want %+v", i+1, got, want)
		}
		if !strings.Contains(got.URL, "://uploader:xxxxx@") || !strings.HasSuffix(got.URL, "/"+item.Identifier+"/a.webm") {
			t.Errorf("notice %d names %q, want the redacted address of the file", i+1, got.URL)
		}
		waited += got.Wait
	}
}

// TestLookupsNeverWaitOutBusyArchive checks that only uploads are patient: a
// lookup under a storm of 503 ends after MaxAttempts, however much patience
// the policy has.
func TestLookupsNeverWaitOutBusyArchive(t *testing.T) {
	policy := RetryPolicy{
		MaxAttempts: 4, BaseDelay: time.Second, MaxDelay: 4 * time.Second,
		BusyPatience: 24 * time.Hour, BusyMaxDelay: 10 * time.Minute,
	}
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	noIdentifier := func(domain.Info) string { return "" }
	find := func(ctx context.Context, c *Client) error {
		_, _, err := c.Find(ctx, meInfo)
		return err
	}
	for _, tt := range []struct {
		name       string
		identifier func(domain.Info) string
		run        func(context.Context, *Client) error
		wantHits   int
	}{
		{"find by identifier", tubeupID, find, 4},
		{"find by search", noIdentifier, find, 4},
		{"present", tubeupID, func(ctx context.Context, c *Client) error {
			_, err := c.Present(ctx, item)
			return err
		}, 4},
		{"check keys", tubeupID, func(ctx context.Context, c *Client) error { return c.CheckKeys(ctx) }, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var hits atomic.Int32
			h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				slowDown(w)
			})
			noticed := 0
			c, rec := newTestClient(t, h, WithRetry(policy), WithIdentifier(tt.identifier),
				WithBusyNotice(func(BusyNotice) { noticed++ }))
			err := tt.run(t.Context(), c)
			if err == nil || errors.Is(err, domain.ErrArchiveBusy) || !strings.Contains(err.Error(), "503") {
				t.Fatalf("err = %v, want the 503 without ErrArchiveBusy", err)
			}
			if tt.wantHits > 1 && !strings.Contains(err.Error(), "giving up after 4 attempts") {
				t.Errorf("error %q does not tell that the attempts ran out", err)
			}
			waits := rec.all()
			if n := int(hits.Load()); n != tt.wantHits || len(waits) != tt.wantHits-1 || noticed != 0 {
				t.Errorf("sent %d requests, waited %v and gave %d notices; want %d requests, %d waits and no notice",
					n, waits, noticed, tt.wantHits, tt.wantHits-1)
			}
			for _, wait := range waits {
				if wait > policy.MaxDelay {
					t.Errorf("waited %v, longer than the %v of an ordinary retry", wait, policy.MaxDelay)
				}
			}
		})
	}
}
