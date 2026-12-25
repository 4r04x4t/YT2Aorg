package iarchive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// stepLog notes the steps of an upload in their order. fail names the one that fails.
type stepLog struct {
	steps []string
	fail  string
}

var errNotNoted = errors.New("the job belongs to another worker")

func (l *stepLog) step(name string) func(context.Context) error {
	return func(context.Context) error {
		l.steps = append(l.steps, name)
		if name == l.fail {
			return errNotNoted
		}
		return nil
	}
}

func (l *stepLog) uploadSteps() ports.UploadSteps {
	return ports.UploadSteps{
		Announce: func(ctx context.Context, file domain.SentFile) error { return l.step("announce " + file.Name)(ctx) },
		HandOver: l.step("whole"), TurnDown: l.step("turned down"), Accept: l.step("accepted"),
	}
}

// readAll reads the file of a request and says whether all of it came.
func readAll(r *http.Request) bool {
	n, err := io.Copy(io.Discard, r.Body)
	return err == nil && n == r.ContentLength
}

// What the caller has to know when the program dies is noted in time, and only an
// answer lets the client send the same file again.
func TestStepsOfAFile(t *testing.T) {
	lose := func(_ http.ResponseWriter, r *http.Request) { readAll(r); panic(http.ErrAbortHandler) }
	status := func(code int, body string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			readAll(r)
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
		}
	}
	for name, tt := range map[string]struct {
		first func(http.ResponseWriter, *http.Request)
		body  string
		steps string
		want  error
		tries int
	}{
		"accepted":            {nil, "video", "whole, accepted", nil, 1},
		"empty file":          {nil, "", "whole, accepted", nil, 1},
		"answer lost":         {lose, "video", "whole", domain.ErrUploadUnanswered, 1},
		"bad gateway":         {status(502, ""), "video", "whole", domain.ErrUploadUnanswered, 1},
		"gateway timeout":     {status(504, ""), "video", "whole", domain.ErrUploadUnanswered, 1},
		"internal error":      {status(500, ""), "video", "whole, turned down, whole, accepted", nil, 2},
		"busy":                {status(429, ""), "video", "whole, turned down, whole, accepted", nil, 2},
		"no access":           {status(403, ""), "video", "whole, turned down", errNoFurther, 1},
		"redirect":            {status(307, ""), "video", "whole, turned down", errNoFurther, 1},
		"spam with a gateway": {status(502, "<Error><Message>appears to be spam</Message></Error>"), "video", "whole, turned down", domain.ErrArchiveSpam, 1},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeIA(t)
			tries := 0
			fake.putHook = func(w http.ResponseWriter, r *http.Request, attempt int) bool {
				tries = attempt
				if attempt > 1 || tt.first == nil {
					return false
				}
				tt.first(w, r)
				return true
			}
			c, _ := newTestClient(t, fake)
			log := &stepLog{}
			err := c.UploadAnnounced(t.Context(), testItem(t, map[string]string{"a.webm": tt.body}, "a.webm"), true, log.uploadSteps())
			if tt.want == errNoFurther && err == nil || tt.want != errNoFurther && !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			if got := strings.Join(log.steps, ", "); got != "announce a.webm, "+tt.steps || tries != tt.tries {
				t.Errorf("steps = %s in %d tries, want %s in %d", got, tries, tt.steps, tt.tries)
			}
		})
	}
}

// errNoFurther stands for any error in the table above.
var errNoFurther = errors.New("any error")

// The note comes before the last bytes, not after them. Without it they are not sent, so
// the archive never has a file that nobody knows of.
func TestNoLastBytesWithoutTheNote(t *testing.T) {
	const size = 3 << 20
	for _, adding := range []bool{false, true} {
		fake := newFakeIA(t)
		whole := make(chan bool, 2)
		fake.putHook = func(_ http.ResponseWriter, r *http.Request, _ int) bool {
			whole <- readAll(r)
			panic(http.ErrAbortHandler)
		}
		c, _ := newTestClient(t, fake)
		log := &stepLog{fail: "whole"}
		item := testItem(t, map[string]string{"a.webm": strings.Repeat("v", size)}, "a.webm")
		var err error
		if adding {
			err = c.AppendAnnounced(t.Context(), item, log.uploadSteps())
		} else {
			err = c.UploadAnnounced(t.Context(), item, true, log.uploadSteps())
		}
		if !errors.Is(err, errNotNoted) || errors.Is(err, domain.ErrUploadUnanswered) {
			t.Errorf("err = %v", err)
		}
		if <-whole || len(whole) > 0 || fmt.Sprint(log.steps) != "[announce a.webm whole]" {
			t.Errorf("the archive got the whole file or another one, steps = %q", log.steps)
		}
	}
}

// A file is not on its way before its last bytes are.
func TestAFileThatBreaksOffIsSentAgain(t *testing.T) {
	fake := newFakeIA(t)
	fake.putHook = func(_ http.ResponseWriter, r *http.Request, attempt int) bool {
		if attempt == 1 {
			_, _ = io.CopyN(io.Discard, r.Body, 1<<20)
			panic(http.ErrAbortHandler)
		}
		return false
	}
	c, _ := newTestClient(t, fake)
	log := &stepLog{}
	item := testItem(t, map[string]string{"a.webm": strings.Repeat("v", 64<<20)}, "a.webm")
	if err := c.UploadAnnounced(t.Context(), item, true, log.uploadSteps()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(log.steps, ", "); got != "announce a.webm, whole, accepted" {
		t.Errorf("steps = %s", got)
	}
}

// The connection reads the file in a goroutine of its own. When an attempt ends while a
// note is just being made, the note is finished first, and no other one follows. The race
// detector watches the log, which has no lock.
func TestAnEarlyEndWaitsForTheNote(t *testing.T) {
	for name, tt := range map[string]struct {
		answer func(http.ResponseWriter) // nil stops the upload instead
		steps  string
	}{
		"accepted early": {status(http.StatusOK), "announce a.webm, whole, accepted"},
		"refused early":  {status(http.StatusForbidden), "announce a.webm, whole, turned down"},
		"stopped":        {nil, "announce a.webm, whole, turned down"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			fake := newFakeIA(t)
			fake.putHook = func(w http.ResponseWriter, _ *http.Request, _ int) bool {
				if tt.answer == nil {
					stop()
					return true
				}
				tt.answer(w)
				return true
			}
			c, _ := newTestClient(t, fake)
			log := &stepLog{}
			steps := log.uploadSteps()
			steps.HandOver = func(ctx context.Context) error {
				// Long enough for the headers to be sent and answered.
				time.Sleep(500 * time.Millisecond)
				return log.step("whole")(ctx)
			}
			_ = c.UploadAnnounced(ctx, testItem(t, map[string]string{"a.webm": "video"}, "a.webm"), true, steps)
			if got := strings.Join(log.steps, ", "); got != tt.steps {
				t.Errorf("steps = %s, want %s", got, tt.steps)
			}
		})
	}
}
