//go:build journeys && linux

package journeys

import (
	"strings"
	"testing"
	"time"
)

// TestChatReplay archives a finished stream with its chat and opens the page of
// the chat, as a visitor of archive.org would.
func TestChatReplay(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const id = "chatStream1"
		w.site.publish(video{id: id, title: "Esti <adás>", liveStatus: "was_live", chat: []chatMessage{
			{"@early", -90 * time.Second, []any{"is it on?"}},
			{"@viewer", 3 * time.Second, []any{"hello ", emoji("😎", ":smiling_face_with_sunglasses:", false)}},
			{"@member", 65 * time.Second, []any{emoji("UCjourneys/x1", ":journeycat:", true), " <b>bold</b>"}},
		}})
		w.saveKeys(secretKey)
		w.expect("archive", w.must(0, "archive", "--chat", "messages", watchURL(id)), "1 done", "chat replay")
		checkVideo(w, "youtube-"+id, id+".mp4")

		found := w.archive.items["youtube-"+id]
		page := found.file(id + ".live_chat.html")
		if page == nil || found.file(id+".live_chat.json") == nil {
			t.Fatalf("archive.org has only %v", found.names())
		}
		text := string(page.body)
		w.expect("the page of the chat", text, "<h1>Esti &lt;adás&gt; — live chat</h1>",
			"<time>-0:01:30</time>", "is it on?", "<time>0:00:03</time>", "hello 😎", "<time>0:01:05</time>",
			":journeycat: &lt;b&gt;bold&lt;/b&gt;", "default-src 'none'")
		for _, unwanted := range []string{":smiling_face_with_sunglasses:", "<time>0:00:00</time>", "<script", "http://", "https://", "<b>"} {
			if strings.Contains(text, unwanted) {
				t.Errorf("the page of the chat contains %q:\n%s", unwanted, text)
			}
		}
	})
}
