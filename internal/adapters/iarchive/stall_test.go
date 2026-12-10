package iarchive

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUploadStallIsRetriedThenFails(t *testing.T) {
	release := make(chan struct{})
	var attempts atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			attempts.Add(1)
			<-release // never read the body
			return
		}
		http.NotFound(w, r)
	})
	item := testItem(t, map[string]string{"big.webm": strings.Repeat("v", 16<<20)}, "big.webm")
	c, _ := newTestClient(t, handler, WithUploadStallTimeout(200*time.Millisecond))
	t.Cleanup(func() { close(release) })
	start := time.Now()
	err := c.Upload(context.Background(), item)
	if err == nil {
		t.Fatal("a stalled upload must fail")
	}
	if n := attempts.Load(); n < 2 {
		t.Errorf("attempts = %d, want the stall retried", n)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("took %v", d)
	}
}

func TestUploadStallWatchdogDisabled(t *testing.T) {
	c, _ := newTestClient(t, newFakeIA(t), WithUploadStallTimeout(0))
	ctx := context.Background()
	got, body := c.watchBody(ctx, strings.NewReader("x"))
	if got != ctx || body == nil {
		t.Error("disabled watchdog must not wrap")
	}
}

func TestStallReaderStopsTimerAtEOF(t *testing.T) {
	fired := make(chan struct{}, 1)
	timer := time.AfterFunc(50*time.Millisecond, func() { fired <- struct{}{} })
	r := &stallReader{r: strings.NewReader("abc"), timer: timer, idle: 50 * time.Millisecond}
	buf := make([]byte, 8)
	for {
		if _, err := r.Read(buf); err != nil {
			break
		}
	}
	select {
	case <-fired:
		t.Error("timer fired after the body was fully read")
	case <-time.After(150 * time.Millisecond):
	}
}
