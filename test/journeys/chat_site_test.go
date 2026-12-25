//go:build journeys && linux

package journeys

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// chatPage is where yt-dlp begins to read a chat replay; the ID follows.
const chatPage = "/journeys/chat/"

// chatMessage is one message of a chat replay.
type chatMessage struct {
	author string
	// at is when it was written, counted from the start of the stream.
	at time.Duration
	// parts are texts, and emojis as emoji returns them.
	parts []any
}

// emoji is an emoji as YouTube describes it: by the character, or by a number
// when a channel made it. Both have a name.
func emoji(id, name string, custom bool) map[string]any {
	return map[string]any{"emoji": map[string]any{"emojiId": id, "shortcuts": []string{name}, "isCustomEmoji": custom}}
}

// event is the message in YouTube's format. All messages from before the start
// are at the beginning of the video, and only the shown time tells the truth.
func (m chatMessage) event() map[string]any {
	var runs []any
	for _, part := range m.parts {
		if text, ok := part.(string); ok {
			part = map[string]any{"text": text}
		}
		runs = append(runs, part)
	}
	sign, at := "", m.at
	if at < 0 {
		sign, at = "-", -at
	}
	return map[string]any{"replayChatItemAction": map[string]any{
		"videoOffsetTimeMsec": strconv.FormatInt(max(m.at, 0).Milliseconds(), 10),
		"actions": []any{map[string]any{"addChatItemAction": map[string]any{"item": map[string]any{
			"liveChatTextMessageRenderer": map[string]any{
				"message": map[string]any{"runs": runs}, "authorName": map[string]any{"simpleText": m.author},
				"authorExternalChannelId": "UC" + strings.TrimPrefix(m.author, "@"),
				"timestampText":           map[string]any{"simpleText": fmt.Sprintf("%s%d:%02d", sign, at/time.Minute, at/time.Second%60)},
			}}}}},
	}}
}

// chatReplay is how yt-dlp's YouTube extractor lists the replay.
func (v *video) chatReplay() []any {
	return []any{map[string]any{
		"url": "https://" + youtubeHost + chatPage + v.id, "video_id": v.id, "ext": "json", "protocol": "youtube_live_chat_replay",
	}}
}

// serveChat serves the page of the video as far as yt-dlp reads it, and the
// replay in one piece.
func (s *site) serveChat(w http.ResponseWriter, r *http.Request) {
	s.note("GET chat %s?%s", r.URL.Path, r.URL.RawQuery)
	if id, found := strings.CutPrefix(r.URL.Path, chatPage); found {
		// #nosec G705 -- %q quotes the ID, and only yt-dlp reads the page
		_, _ = fmt.Fprintf(w, `<html><script>var ytInitialData = {"contents":{"twoColumnWatchNextResults":{"conversationBar":`+
			`{"liveChatRenderer":{"continuations":[{"reloadContinuationData":{"continuation":%q}}]}}}}};</script>`+
			`<script>ytcfg.set({"INNERTUBE_API_KEY":"key","INNERTUBE_CONTEXT":{"client":{"clientName":"WEB","clientVersion":"1"}}});</script></html>`, id)
		return
	}
	s.mu.Lock()
	v := s.videos[r.URL.Query().Get("continuation")]
	s.mu.Unlock()
	if v == nil {
		http.NotFound(w, r)
		return
	}
	var events []any
	for _, message := range v.chat {
		events = append(events, message.event())
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"continuationContents": map[string]any{"liveChatContinuation": map[string]any{"actions": events}},
	})
}
