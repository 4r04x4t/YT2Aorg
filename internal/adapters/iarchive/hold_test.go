package iarchive

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// heldMemory is a memory that knows no refusal of the item itself. It holds the uploads
// after so many looks.
type heldMemory struct {
	looks atomic.Int32
	open  int32
	err   error
}

func (*heldMemory) Refusal(context.Context, string) (domain.Refusal, bool, error) {
	return domain.Refusal{}, false, nil
}
func (*heldMemory) RememberRefusal(context.Context, domain.Refusal) error { return nil }

func (m *heldMemory) UploadHold(context.Context) (domain.UploadHold, error) {
	if m.looks.Add(1) <= m.open {
		return domain.UploadHold{}, nil
	}
	return domain.UploadHold{Item: "youtube-other"}, m.err
}

// Nothing is sent while the refusal of another upload waits for the owner. Neither is
// anything when nobody can tell.
func TestNothingIsSentDuringAHold(t *testing.T) {
	broken := errors.New("the database is locked")
	for name, tt := range map[string]struct{ err, want error }{
		"held": {nil, domain.ErrUploadsHeld}, "unknown": {broken, broken},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeIA(t)
			c, _ := newTestClient(t, fake, WithRefusalMemory(&heldMemory{err: tt.err}))
			item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
			err := c.Upload(t.Context(), item)
			if !errors.Is(err, tt.want) || !errors.Is(err, domain.ErrNothingUploaded) {
				t.Errorf("upload: %v", err)
			}
			fake.setItem(item.Identifier, `{"metadata":{"identifier":"`+item.Identifier+`"},"files":[]}`)
			if err := c.Append(t.Context(), item); !errors.Is(err, tt.want) {
				t.Errorf("append: %v", err)
			}
			if puts := fake.recordedPuts(); len(puts) != 0 {
				t.Errorf("sent %v", puts)
			}
		})
	}
}

// A hold that begins during an upload stops it at the next moment that counts: before
// another try, before the next file, and before the last bytes of a file.
func TestAHoldThatBeginsDuringAnUpload(t *testing.T) {
	big := strings.Repeat("v", 3<<20)
	t.Run("before another try", func(t *testing.T) {
		fake := newFakeIA(t)
		fake.putHook = func(w http.ResponseWriter, r *http.Request, _ int) bool {
			readAll(r)
			w.WriteHeader(http.StatusInternalServerError)
			return true
		}
		// The looks: before the upload, the try, its last bytes.
		c, _ := newTestClient(t, fake, WithRefusalMemory(&heldMemory{open: 3}))
		log := &stepLog{}
		err := c.UploadAnnounced(t.Context(), testItem(t, map[string]string{"a.webm": "video"}, "a.webm"), true, log.uploadSteps())
		if !errors.Is(err, domain.ErrUploadsHeld) || strings.Join(log.steps, ", ") != "announce a.webm, whole, turned down" {
			t.Errorf("err = %v, steps = %q", err, log.steps)
		}
	})
	t.Run("before the next file", func(t *testing.T) {
		fake := newFakeIA(t)
		c, _ := newTestClient(t, fake, WithRefusalMemory(&heldMemory{open: 3}))
		log := &stepLog{}
		item := testItem(t, map[string]string{"a.json": "{}", "b.webm": "video"}, "a.json", "b.webm")
		err := c.UploadAnnounced(t.Context(), item, true, log.uploadSteps())
		if puts := fake.recordedPuts(); !errors.Is(err, domain.ErrUploadsHeld) || len(puts) != 1 {
			t.Errorf("err = %v, sent %v", err, puts)
		}
	})
	t.Run("before the last bytes", func(t *testing.T) {
		fake := newFakeIA(t)
		whole := make(chan bool, 2)
		fake.putHook = func(_ http.ResponseWriter, r *http.Request, _ int) bool {
			n, _ := io.Copy(io.Discard, r.Body)
			whole <- n == r.ContentLength
			panic(http.ErrAbortHandler)
		}
		c, _ := newTestClient(t, fake, WithRefusalMemory(&heldMemory{open: 2}))
		log := &stepLog{}
		err := c.UploadAnnounced(t.Context(), testItem(t, map[string]string{"a.webm": big}, "a.webm"), true, log.uploadSteps())
		if !errors.Is(err, domain.ErrUploadsHeld) || errors.Is(err, domain.ErrUploadUnanswered) {
			t.Errorf("err = %v", err)
		}
		if <-whole || len(whole) > 0 || strings.Join(log.steps, ", ") != "announce a.webm" {
			t.Errorf("the archive got the whole file or another one, steps = %q", log.steps)
		}
	})
}
