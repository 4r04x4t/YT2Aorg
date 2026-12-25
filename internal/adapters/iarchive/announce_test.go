package iarchive

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func announcedItem(t *testing.T) domain.Item {
	return testItem(t, map[string]string{"a.info.json": "{}", "a.webp": "image", "a.webm": "video"},
		"a.info.json", "a.webp", "a.webm")
}

func TestUploadAnnouncedNamesEveryFileBeforeItIsSent(t *testing.T) {
	for _, create := range []bool{true, false} {
		item := announcedItem(t)
		fake := newFakeIA(t)
		c, _ := newTestClient(t, fake)
		var announced []domain.SentFile
		accepted := 0
		err := c.UploadAnnounced(t.Context(), item, create, ports.UploadSteps{Announce: func(_ context.Context, file domain.SentFile) error {
			if sent := len(fake.recordedPuts()); sent != len(announced) {
				t.Errorf("%s was announced after %d uploads, want %d", file.Name, sent, len(announced))
			}
			announced = append(announced, file)
			return nil
		}, HandOver: noted, TurnDown: noted, Accept: func(context.Context) error {
			// Each file is confirmed before anything is done for the next one.
			if sent := len(fake.recordedPuts()); sent != len(announced) {
				t.Errorf("accepted after %d uploads, %d announced", sent, len(announced))
			}
			accepted++
			return nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		want := []domain.SentFile{
			{Name: "a.info.json", Size: 2, MD5: md5hex("{}")},
			{Name: "a.webp", Size: 5, MD5: md5hex("image")},
			{Name: "a.webm", Size: 5, MD5: md5hex("video")},
		}
		if accepted != len(want) {
			t.Errorf("accepted %d files, want %d", accepted, len(want))
		}
		if !slices.Equal(announced, want) {
			t.Errorf("announced %+v, want %+v", announced, want)
		}
		for i, put := range fake.recordedPuts() {
			first, last := create && i == 0, i == len(want)-1
			checkHeader(t, put.header, "X-Amz-Auto-Make-Bucket", first, "1")
			checkHeader(t, put.header, "X-Archive-Meta-Mediatype", first, "movies")
			checkHeader(t, put.header, "X-Archive-Queue-Derive", !last, "0")
		}
	}
}

func TestUploadAnnouncedStopsWhenTheAnnouncementFails(t *testing.T) {
	lost := errors.New("job belongs to another worker")
	for allowed, nothingSent := range map[int]bool{0: true, 1: false} {
		fake := newFakeIA(t)
		c, _ := newTestClient(t, fake)
		calls := 0
		err := c.UploadAnnounced(t.Context(), announcedItem(t), true, ports.UploadSteps{Announce: func(context.Context, domain.SentFile) error {
			if calls++; calls > allowed {
				return lost
			}
			return nil
		}, HandOver: noted, TurnDown: noted, Accept: noted})
		if !errors.Is(err, lost) || errors.Is(err, domain.ErrNothingUploaded) != nothingSent {
			t.Errorf("after %d files: %v", allowed, err)
		}
		if sent := len(fake.recordedPuts()); sent != allowed || calls != allowed+1 {
			t.Errorf("%d files sent, %d announced, want %d and %d", sent, calls, allowed, allowed+1)
		}
	}
	c, _ := newTestClient(t, newFakeIA(t))
	if err := c.UploadAnnounced(t.Context(), announcedItem(t), true, ports.UploadSteps{}); err == nil {
		t.Error("an upload without announcements was accepted")
	}
}

func noted(context.Context) error { return nil }

// A repeated request is still the same file, so it is charged but not
// announced again.
func TestUploadAnnouncedChargesRetries(t *testing.T) {
	fake := newFakeIA(t)
	fake.putHook = func(w http.ResponseWriter, r *http.Request, attempt int) bool {
		if attempt == 1 {
			// Only what the refused attempt read is charged again. Refusing before
			// the file has arrived would leave that amount to chance.
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		return attempt == 1
	}
	c, _ := newTestClient(t, fake)
	var charged int64
	announced := 0
	err := c.UploadAnnounced(t.Context(), announcedItem(t), true, ports.UploadSteps{
		Announce: func(context.Context, domain.SentFile) error { announced++; return nil },
		HandOver: noted, TurnDown: noted, Accept: noted,
		Charge: func(_ context.Context, n int64) error { charged += n; return nil },
	})
	if err != nil || announced != 3 || charged != 12 {
		t.Fatalf("announced=%d charged=%d err=%v", announced, charged, err)
	}
}
