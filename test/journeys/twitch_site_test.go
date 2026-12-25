//go:build journeys && linux

package journeys

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The addresses that yt-dlp's own Twitch extractor asks. No plugin is involved,
// so an update of yt-dlp that no longer understands these answers is noticed.
const (
	gqlHost         = "gql.twitch.tv"
	usherHost       = "usher.ttvnw.net"
	twitchImageHost = "static-cdn.jtvnw.net"
	twitchMediaHost = "vod-journeys.ttvnw.net"

	twitchLogin   = "examplestreamer"
	twitchName    = "ExampleStreamer"
	twitchAddress = "https://www.twitch.tv/" + twitchLogin
	twitchTitle   = "An invented évening"
	// twitchTicket stands for the signature of a playlist address. It belongs to
	// the visitor and must never be published.
	twitchTicket = "AJfQdSswRQIhAJ"
)

func twitchHosts() []string { return []string{gqlHost, usherHost, twitchImageHost, twitchMediaHost} }

func twitchVideoURL(id int) string { return "https://www.twitch.tv/videos/" + strconv.Itoa(id) }

// twitchBroadcast is a stream and, unless it is hidden, its past broadcast.
type twitchBroadcast struct {
	id      int // of the past broadcast
	stream  string
	started time.Time
	// shows are the pieces of the film that make up the broadcast.
	shows span
	// hidden reports that the channel keeps no past broadcast, or has deleted it.
	hidden bool
	// messages is the size of its chat.
	messages int

	// early means that the preview picture is there although the stream runs, and late
	// that it never appears.
	early, late bool
	// dropouts means that Twitch counts only what is stored: the stream lost its
	// connection for a while.
	dropouts bool
	// cut, when set, is how many pieces its playlist shows, without an end.
	cut int
}

// twitchSite is one Twitch channel.
type twitchSite struct {
	media string // the directory with the film
	// hold, when set, is asked before a piece of a past broadcast is sent.
	hold func(b *twitchBroadcast, piece string)
	// fault, when set, may answer a request instead of the site. body is empty for a
	// file.
	fault func(w http.ResponseWriter, r *http.Request, body string) bool

	mu         sync.Mutex
	broadcasts []*twitchBroadcast // newest first, as Twitch lists them
	live       *twitchLive
	log        []string
}

func newTwitchSite(media string) *twitchSite {
	return &twitchSite{media: filepath.Join(media, twitchDir)}
}

// show adds a broadcast to the channel, as its newest one.
func (s *twitchSite) show(b twitchBroadcast) *twitchBroadcast {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.broadcasts = slices.Insert(s.broadcasts, 0, &b)
	return &b
}

// change edits what the site answers from now on.
func (s *twitchSite) change(edit func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	edit()
}

func (s *twitchSite) history() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.log)
}

// asked counts the requests whose line in the history contains text.
func (s *twitchSite) asked(text string) int {
	n := 0
	for _, line := range s.history() {
		if strings.Contains(line, text) {
			n++
		}
	}
	return n
}

func (s *twitchSite) note(format string, args ...any) {
	s.log = append(s.log, time.Now().Format("15:04:05.000 ")+fmt.Sprintf(format, args...))
}

func (s *twitchSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.failsNow(w, r) {
		return
	}
	if r.Host == twitchMediaHost {
		s.serveTwitchMedia(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.Host {
	case gqlHost:
		s.serveQuery(w, r)
	case usherHost:
		s.serveMaster(w, r)
	default:
		s.note("GET picture %s", r.URL.Path)
		http.ServeFile(w, r, filepath.Join(filepath.Dir(s.media), thumbnail))
	}
}

// failsNow answers a request with a fault, if there is one.
func (s *twitchSite) failsNow(w http.ResponseWriter, r *http.Request) bool {
	s.mu.Lock()
	fault := s.fault
	s.mu.Unlock()
	if fault == nil {
		return false
	}
	body, err := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil || !fault(w, r, string(body)) {
		return false
	}
	s.change(func() { s.note("FAULT %s %s", r.Method, r.URL.Path) })
	return true
}

// twitchQuery is one operation in a request. The request for a ticket has only a
// text.
type twitchQuery struct {
	Name      string         `json:"operationName"`
	Text      string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

func (s *twitchSite) serveQuery(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	var queries []twitchQuery
	single := err == nil && len(body) > 0 && body[0] == '{'
	if single {
		queries = make([]twitchQuery, 1)
		err = json.Unmarshal(body, &queries[0])
	} else if err == nil {
		err = json.Unmarshal(body, &queries)
	}
	if err != nil {
		s.note("POST query that is no JSON: %v", err)
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if auth := r.Header.Get("Authorization"); auth != "" {
		s.note("POST query with a login")
	}
	answers := make([]any, len(queries))
	for i, query := range queries {
		answers[i] = map[string]any{"data": s.answer(query)}
	}
	w.Header().Set("Content-Type", "application/json")
	if single {
		_ = json.NewEncoder(w).Encode(answers[0])
		return
	}
	_ = json.NewEncoder(w).Encode(answers)
}

func (s *twitchSite) answer(query twitchQuery) map[string]any {
	text := func(name string) string { value, _ := query.Variables[name].(string); return value }
	s.note("POST %s %s%s%s", query.Name, text("videoID"), text("channelOwnerLogin"), text("channelLogin"))
	switch query.Name {
	case "":
		return s.ticket(query.Text)
	case "FilterableVideoTower_Videos":
		return map[string]any{"user": map[string]any{"id": "77", "videos": map[string]any{"edges": s.edges(text("broadcastType"))}}}
	case "VideoMetadata", "VideoPlayer_ChapterSelectButtonVideo", "VideoPlayer_VODSeekbarPreviewVideo":
		return map[string]any{"video": s.video(query.Name, text("videoID"))}
	case "StreamMetadata":
		return map[string]any{"user": map[string]any{"id": "77", "stream": s.stream()}}
	case "ComscoreStreamingQuery":
		return map[string]any{"user": map[string]any{"displayName": twitchName, "broadcastSettings": map[string]any{"title": twitchTitle}}}
	case "VideoPreviewOverlay":
		return map[string]any{"user": map[string]any{"stream": nil}}
	case "VideoCommentsByOffsetOrCursor":
		return map[string]any{"video": s.chat(query)}
	}
	return map[string]any{}
}

// ticket answers the request for access to a playlist. Like the real one it holds
// the visitor's address.
func (s *twitchSite) ticket(text string) map[string]any {
	kind := "video"
	if strings.Contains(text, "streamPlaybackAccessToken") {
		kind = "stream"
	}
	return map[string]any{kind + "PlaybackAccessToken": map[string]any{
		"value": fmt.Sprintf(`{"user_ip":%q}`, visitorAddress), "signature": twitchTicket,
	}}
}

func (s *twitchSite) find(id string) *twitchBroadcast {
	for _, b := range s.broadcasts {
		if strconv.Itoa(b.id) == id && !b.hidden {
			return b
		}
	}
	return nil
}

// storage is the directory of a broadcast on Twitch's media servers. Its name
// holds the number of the stream and its start.
func (b *twitchBroadcast) storage() string {
	return fmt.Sprintf("%020x_%s_%s_%d", b.id, twitchLogin, b.stream, b.started.Unix())
}

// written returns the pieces of a broadcast that Twitch has stored so far.
func (s *twitchSite) written(b *twitchBroadcast) span {
	if s.live != nil && s.live.broadcast == b {
		return span{b.shows.from, b.shows.from + s.live.shown()}
	}
	return b.shows
}

// growing reports that Twitch has not finished the past broadcast yet.
func (s *twitchSite) growing(b *twitchBroadcast) bool {
	return s.live != nil && s.live.broadcast == b && !s.live.stored()
}

func (s *twitchSite) picture(b *twitchBroadcast) string {
	if b.late || s.growing(b) && !b.early {
		return "https://" + twitchImageHost + "/_404/404_processing_320x180.png"
	}
	return "https://" + twitchImageHost + "/cf_vods/journeys/" + b.storage() + "//thumb/thumb0-320x180.jpg"
}

// length is what Twitch says about the length. That of a running broadcast is the
// time since its start.
func (s *twitchSite) length(b *twitchBroadcast) int {
	if b.dropouts {
		return s.written(b).length()
	}
	if s.growing(b) {
		return int(time.Since(b.started).Seconds())
	}
	return b.shows.length()
}

func (s *twitchSite) node(b *twitchBroadcast) map[string]any {
	return map[string]any{
		"__typename": "Video", "id": strconv.Itoa(b.id), "title": twitchTitle, "previewThumbnailURL": s.picture(b),
		"lengthSeconds": s.length(b), "viewCount": 12, "publishedAt": b.started.Add(7 * time.Second).UTC().Format(time.RFC3339),
	}
}

func (s *twitchSite) edges(kind string) []any {
	edges := []any{}
	for _, b := range s.broadcasts {
		if !b.hidden && (kind == "ARCHIVE" || kind == "") {
			edges = append(edges, map[string]any{"__typename": "VideoEdge", "cursor": nil, "node": s.node(b)})
		}
	}
	return edges
}

func (s *twitchSite) video(part, id string) any {
	b := s.find(id)
	if b == nil {
		return nil
	}
	switch part {
	case "VideoPlayer_ChapterSelectButtonVideo":
		half := s.length(b) * 1000 / 2
		moment := func(game string, start int) any {
			return map[string]any{"node": map[string]any{"description": game, "positionMilliseconds": start, "durationMilliseconds": half}}
		}
		return map[string]any{"moments": map[string]any{"edges": []any{moment("Just Chatting", 0), moment("Invented Game", half)}}}
	case "VideoPlayer_VODSeekbarPreviewVideo":
		return map[string]any{"seekPreviewsURL": nil}
	}
	node := s.node(b)
	node["broadcastType"], node["description"] = "ARCHIVE", nil
	node["owner"] = map[string]any{"displayName": twitchName, "login": twitchLogin}
	return node
}

// twitchChatPage is how many messages one answer holds.
const twitchChatPage = 40

// chat answers with a page of messages after the cursor, which is the number of
// the last message.
func (s *twitchSite) chat(query twitchQuery) any {
	id, _ := query.Variables["videoID"].(string)
	b := s.find(id)
	if b == nil {
		return nil
	}
	next := 0
	if cursor, ok := query.Variables["cursor"].(string); ok {
		last, _ := strconv.Atoi(cursor)
		next = last + 1
	}
	edges := []any{}
	for ; next < b.messages && len(edges) < twitchChatPage; next++ {
		edges = append(edges, b.message(next))
	}
	return map[string]any{"id": id, "comments": map[string]any{
		"edges": edges, "pageInfo": map[string]any{"hasNextPage": next < b.messages, "hasPreviousPage": false},
	}}
}

// message is one message of the chat as Twitch sends it.
func (b *twitchBroadcast) message(number int) map[string]any {
	return map[string]any{"cursor": strconv.Itoa(number), "__typename": "VideoCommentEdge", "node": map[string]any{
		"id": fmt.Sprintf("message-%d", number), "contentOffsetSeconds": number * b.shows.length() / b.messages,
		"createdAt": b.started.Add(time.Second).UTC().Format(time.RFC3339),
		"commenter": map[string]any{"id": "9", "login": "viewer", "displayName": "Viewer"},
		"message": map[string]any{"userColor": "#00FF7F", "userBadges": []any{}, "fragments": []any{
			map[string]any{"text": b.words(number), "emote": nil},
		}},
	}}
}

func (b *twitchBroadcast) words(number int) string {
	return fmt.Sprintf("message number %d <of> broadcast %d", number, b.id)
}

// serveMaster answers with the qualities of a broadcast or of the running stream.
func (s *twitchSite) serveMaster(w http.ResponseWriter, r *http.Request) {
	s.note("GET qualities %s", r.URL.Path)
	directory := ""
	if id, ok := strings.CutPrefix(r.URL.Path, "/vod/"); ok {
		if b := s.find(strings.TrimSuffix(id, ".m3u8")); b != nil {
			directory = b.storage()
		}
	} else if s.live != nil && !s.live.over() {
		directory = "live"
	}
	if directory == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	_, _ = fmt.Fprintf(w, `#EXTM3U
#EXT-X-MEDIA:TYPE=VIDEO,GROUP-ID="chunked",NAME="1080p60 (source)",AUTOSELECT=YES,DEFAULT=YES
#EXT-X-STREAM-INF:BANDWIDTH=900000,CODECS="avc1.4D400C,mp4a.40.2",RESOLUTION=160x90,VIDEO="chunked",FRAME-RATE=25.000
https://%s/%s/chunked/index-dvr.m3u8?sig=%s&ip=%s
`, twitchMediaHost, directory, twitchTicket, visitorAddress)
}

// serveTwitchMedia sends playlists and pieces.
func (s *twitchSite) serveTwitchMedia(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.URL.Path)
	s.mu.Lock()
	if strings.HasPrefix(r.URL.Path, "/live/") && s.live != nil {
		defer s.mu.Unlock()
		s.serveLiveStream(w, r, name)
		return
	}
	i := slices.IndexFunc(s.broadcasts, func(b *twitchBroadcast) bool {
		return !b.hidden && strings.HasPrefix(r.URL.Path, "/"+b.storage()+"/")
	})
	if i < 0 {
		s.note("GET %s -> 404", r.URL.Path)
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	broadcast, hold := s.broadcasts[i], s.hold
	s.note("GET %s of v%d", name, broadcast.id)
	if name == "index-dvr.m3u8" {
		defer s.mu.Unlock()
		s.serveStored(w, broadcast)
		return
	}
	s.mu.Unlock()
	if hold != nil {
		hold(broadcast, name)
	}
	http.ServeFile(w, r, filepath.Join(s.media, name))
}

// serveStored sends the playlist of a past broadcast. That of a running one has no
// end yet.
func (s *twitchSite) serveStored(w http.ResponseWriter, b *twitchBroadcast) {
	kind, pieces := "EVENT", s.written(b)
	complete := pieces == b.shows
	if b.cut > 0 {
		pieces.to, complete = pieces.from+b.cut, false
	}
	if complete {
		kind = "VOD"
	}
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	_, _ = fmt.Fprintf(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:%d\n#EXT-X-PLAYLIST-TYPE:%s\n#EXT-X-MEDIA-SEQUENCE:0\n", twitchPiece, kind)
	for piece := pieces.from; piece < pieces.to; piece++ {
		_, _ = fmt.Fprintf(w, "#EXTINF:%d.000,\npiece%d.ts\n", twitchPiece, piece)
	}
	if complete {
		_, _ = fmt.Fprintln(w, "#EXT-X-ENDLIST")
	}
}
