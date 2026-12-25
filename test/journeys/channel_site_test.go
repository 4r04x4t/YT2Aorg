//go:build journeys && linux

package journeys

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"time"
)

// channelID is the permanent ID of the channel that owns every video.
const channelID = "UCjourneys0000000000000A"

// openChannel gives the channel its videos, newest first.
func (s *site) openChannel(handle string, videos ...string) *channel {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := &channel{id: channelID, handle: handle, title: "Journey Channel", videos: videos}
	s.channels[handle], s.channels[channelID] = c, c
	return c
}

// serveTab lists one tab of a channel for the plugin. The channel has videos
// but no Shorts or Live tab, like many real ones.
func (s *site) serveTab(w http.ResponseWriter, name, tab string) {
	s.note("GET tab %s/%s", name, tab)
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.channels[name]
	answer := map[string]any{"problem": "This channel does not have a " + tab + " tab"}
	switch {
	case c == nil:
		answer = map[string]any{"problem": "Unable to download API page: HTTP Error 404: Not Found"}
	case tab == "videos" || tab == "":
		entries := []any{}
		for _, id := range c.videos {
			entries = append(entries, map[string]any{"id": id, "title": s.videos[id].title, "url": watchURL(id)})
		}
		answer = map[string]any{"id": c.id, "title": c.title, "handle": c.handle, "entries": entries}
	}
	_ = json.NewEncoder(w).Encode(answer)
}

// serveFeed is the channel's Atom feed.
func (s *site) serveFeed(w http.ResponseWriter, r *http.Request) {
	s.note("GET feed")
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.channels[r.URL.Query().Get("channel_id")]
	if c == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/xml; charset=UTF-8")
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" xmlns:media="http://search.yahoo.com/mrss/" xmlns="http://www.w3.org/2005/Atom">
 <id>yt:channel:%[1]s</id><yt:channelId>%[1]s</yt:channelId><title>%[2]s</title>`, c.id, c.title)
	for _, id := range c.videos {
		v := s.videos[id]
		_, _ = fmt.Fprintf(w, `
 <entry><id>yt:video:%[1]s</id><yt:videoId>%[1]s</yt:videoId><yt:channelId>%[2]s</yt:channelId><title>`, id, c.id)
		_ = xml.EscapeText(w, []byte(v.title))
		_, _ = fmt.Fprintf(w, `</title><link rel="alternate" href="https://www.youtube.com/watch?v=%s"/>
  <published>%[2]s</published><updated>%[2]s</updated></entry>`, id, v.published.Format(time.RFC3339))
	}
	_, _ = fmt.Fprint(w, "\n</feed>\n")
}
