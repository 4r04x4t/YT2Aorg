package iarchive

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestRateLimiterSpreadsBytes(t *testing.T) {
	now := time.Unix(0, 0)
	var slept time.Duration
	l := &rateLimiter{rate: 1000, now: func() time.Time { return now },
		sleep: func(_ context.Context, d time.Duration) error { slept += d; return nil }}
	ctx := context.Background()
	for range 3 {
		if err := l.wait(ctx, 500); err != nil {
			t.Fatal(err)
		}
	}
	// 1500 bytes at 1000 B/s: the first 500 go at once, then 0.5 s + 1 s of waiting.
	if slept != 1500*time.Millisecond {
		t.Errorf("slept %v, want 1.5s", slept)
	}
}

func TestThrottledReaderPassesDataAndStopsOnCancel(t *testing.T) {
	l := &rateLimiter{rate: 1 << 20, now: time.Now, sleep: sleepContext}
	data := strings.Repeat("x", 100_000)
	r := &throttledReader{ctx: context.Background(), r: strings.NewReader(data), l: l}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil || buf.String() != data {
		t.Fatalf("copy: %v, %d bytes", err, buf.Len())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	slow := &throttledReader{ctx: ctx, r: strings.NewReader(data), l: &rateLimiter{rate: 1, now: time.Now, sleep: sleepContext}}
	p := make([]byte, 64)
	_, _ = slow.Read(p) // first read is free
	if _, err := slow.Read(p); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestUploadRespectsRateLimit(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": strings.Repeat("v", 200_000)}, "a.webm")
	fake := newFakeIA(t)
	c, rec := newTestClient(t, fake, WithUploadRateLimit(100_000))
	if err := c.Upload(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	var total time.Duration
	for _, d := range rec.all() {
		total += d
	}
	if total < time.Second {
		t.Errorf("throttled upload slept %v, want >= 1s for 200 kB at 100 kB/s", total)
	}
	if got := fake.recordedPuts(); len(got) != 1 {
		t.Fatalf("puts = %d", len(got))
	}
}

func TestUploadRateLimitZeroIsUnlimited(t *testing.T) {
	c, _ := newTestClient(t, newFakeIA(t), WithUploadRateLimit(0))
	if c.upLimit != nil {
		t.Error("0 should disable the limit")
	}
}
