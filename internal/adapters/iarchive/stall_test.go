package iarchive

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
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

// The whole body is sent, the status arrives, and the answer never ends. The
// upload must not hang, and what had arrived of the answer still counts.
func TestUploadAnswerThatNeverEnds(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status int
		first  string
		want   error
	}{
		{"accepted", http.StatusOK, "ok", nil},
		{"spam verdict", http.StatusServiceUnavailable, "<Error><Resource>this appears to be spam", domain.ErrArchiveSpam},
	} {
		t.Run(tt.name, func(t *testing.T) {
			release := make(chan struct{})
			var puts atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				puts.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.first)
				w.(http.Flusher).Flush()
				<-release
			})
			c, _ := newTestClient(t, handler, WithUploadStallTimeout(300*time.Millisecond))
			t.Cleanup(func() { close(release) }) // runs before the server is closed
			item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")

			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			err := c.Upload(ctx, item)
			if ctx.Err() != nil || !errors.Is(err, tt.want) || puts.Load() != 1 {
				t.Errorf("Upload = %v after %d PUTs (test deadline: %v); want %v", err, puts.Load(), ctx.Err(), tt.want)
			}
		})
	}
}
