package iarchive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestVerifyDefaultsArePatient(t *testing.T) {
	c, err := New(Credentials{})
	if err != nil {
		t.Fatal(err)
	}
	if c.pollInterval != 30*time.Second || c.verifyTimeout != 6*time.Hour {
		t.Errorf("polls every %v for %v, want 30s and 6h", c.pollInterval, c.verifyTimeout)
	}
	c, err = New(Credentials{}, WithVerifyPolling(time.Second, time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if c.pollInterval != time.Second || c.verifyTimeout != time.Minute {
		t.Errorf("polls every %v for %v, want the configured 1s and 1m", c.pollInterval, c.verifyTimeout)
	}
}

// TestVerifySlowsDownAndEndsAtTheTimeout covers an item that archive.org
// never lists completely. The waits are counted, not measured, so the test
// needs no real time.
func TestVerifySlowsDownAndEndsAtTheTimeout(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	repeat := func(d time.Duration, n int) []time.Duration {
		out := make([]time.Duration, n)
		for i := range out {
			out[i] = d
		}
		return out
	}
	for _, tt := range []struct {
		name  string
		opts  []Option
		waits []time.Duration
	}{
		{
			"slow after half an hour, last wait cut at the timeout",
			[]Option{WithVerifyPolling(10*time.Minute, 2*time.Hour)},
			[]time.Duration{10 * time.Minute, 10 * time.Minute, 10 * time.Minute, 50 * time.Minute, 40 * time.Minute},
		},
		{
			"timeout before the slow phase",
			[]Option{WithVerifyPolling(10*time.Minute, 25*time.Minute)},
			[]time.Duration{10 * time.Minute, 10 * time.Minute, 5 * time.Minute},
		},
		{
			"defaults: 30 s for half an hour, then 150 s until six hours have passed", nil,
			append(repeat(30*time.Second, 60), repeat(150*time.Second, 132)...),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeIA(t)
			c, rec := newTestClient(t, fake, tt.opts...)
			err := c.Verify(t.Context(), item)
			if !errors.Is(err, ErrNotVerified) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("err = %v, want ErrNotVerified and DeadlineExceeded", err)
			}
			want := "verify " + item.Identifier + ": " + ErrNotVerified.Error() + ": a.webm (not listed): " + context.DeadlineExceeded.Error()
			if err.Error() != want {
				t.Errorf("error = %q, want the shape %q", err, want)
			}
			if got := rec.all(); fmt.Sprint(got) != fmt.Sprint(tt.waits) {
				t.Errorf("waits = %v, want %v", got, tt.waits)
			}
			var sum time.Duration
			for _, wait := range rec.all() {
				sum += wait
			}
			if sum != c.verifyTimeout {
				t.Errorf("waited %v in total, want the verify timeout %v", sum, c.verifyTimeout)
			}
			if polls := fake.metadataCallCount(); polls != len(tt.waits)+1 {
				t.Errorf("polled %d times, want %d", polls, len(tt.waits)+1)
			}
		})
	}
}

// TestVerifyPollsDoNotWaitOutBusyArchive checks that every poll of Verify
// ends after MaxAttempts under a storm of 503, so that the verify timeout
// stays the only limit.
func TestVerifyPollsDoNotWaitOutBusyArchive(t *testing.T) {
	policy := RetryPolicy{
		MaxAttempts: 4, BaseDelay: time.Second, MaxDelay: 4 * time.Second,
		BusyPatience: 24 * time.Hour, BusyMaxDelay: 10 * time.Minute,
	}
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	var hits atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		slowDown(w)
	})
	c, rec := newTestClient(t, h, WithRetry(policy), WithVerifyPolling(time.Minute, 3*time.Minute))
	err := c.Verify(t.Context(), item)
	if !errors.Is(err, ErrNotVerified) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want ErrNotVerified and DeadlineExceeded", err)
	}
	polls := 0
	for _, wait := range rec.all() {
		switch {
		case wait == time.Minute:
			polls++
		case wait > policy.MaxDelay:
			t.Errorf("waited %v, longer than the %v of an ordinary retry", wait, policy.MaxDelay)
		}
	}
	// Four polls of four requests each: one at the start and one after every wait.
	if n := hits.Load(); n != 16 || polls != 3 {
		t.Errorf("sent %d requests around %d poll waits, want 16 and 3", n, polls)
	}
}
