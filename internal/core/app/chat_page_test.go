package app

import (
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// The page is named after the video, and not after its ID.
func TestChatPageOfAVideoHasItsTitle(t *testing.T) {
	e := newExtrasEnv(t)
	opts := extrasOptions()
	opts.Comments = domain.CommentOptions{}
	if res := e.run(e.archiver(), opts); res.Status != StatusDone {
		t.Fatalf("result = %+v", res)
	}
	if page := e.files["aaaaaaaaaaa.live_chat.html"]; !strings.Contains(page, "<h1>Title aaaaaaaaaaa — live chat</h1>") {
		t.Errorf("page = %s", page)
	}
}

func TestChatPageOfARecordingHasItsTitle(t *testing.T) {
	b := newLiveBench(t)
	b.recorder.plays(func(r *recording) (ports.LiveRecordResult, error) {
		result, err := segments("one")(r)
		result.Files = r.chat(chatLine)
		return result, err
	})
	b.want(b.run(Options{}), StatusDone, nil)
	if page := b.archive.items[liveID]["live1.live_chat.html"]; !strings.Contains(page, "<h1>Title live1 — live chat</h1>") {
		t.Errorf("page = %s", page)
	}
}
