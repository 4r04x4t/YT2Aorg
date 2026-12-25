//go:build journeys && linux

package journeys

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// visitorAddress is what the video site thinks the user's address is. Like
// YouTube it writes it into every media link, so it must never be published.
const visitorAddress = "203.0.113.77"

//go:embed testdata/plugins
var plugins embed.FS

// installPlugin gives yt-dlp the extractor that reads YouTube pages from this
// site instead of running YouTube's player. Everything after the metadata is
// the real yt-dlp.
func (w *world) installPlugin() {
	w.t.Helper()
	source, err := fs.Sub(plugins, "testdata/plugins")
	if err == nil {
		err = os.CopyFS(filepath.Join(w.home, ".config", "yt-dlp", "plugins"), source)
	}
	if err != nil {
		w.t.Fatalf("install the yt-dlp plugin: %v", err)
	}
}

// video is a page of the fake YouTube.
type video struct {
	id    string
	title string
	// problem is the error that yt-dlp reports for the page.
	problem string
	// availability is "public" unless set. "-" leaves it out, as most sites do.
	availability string
	// liveStatus is what YouTube says about streams, for example "is_live".
	liveStatus string
	published  time.Time
	// files are the formats: one with sound, or video and sound separately.
	files []string
	// size is what the site announces for the first format; 0 is the truth and
	// -1 nothing.
	size int64
	// chat is the chat replay of a finished stream. nil means that there is none.
	chat []chatMessage
}

// site is YouTube and videos.example.
type site struct {
	media string

	mu       sync.Mutex
	videos   map[string]*video
	channels map[string]*channel
	streams  map[string]*liveStream
	// pages of videos.example: a path and what it answers.
	pages map[string]http.HandlerFunc
	// onMedia is called for each request of a media file.
	onMedia func(id string)
	// suspects are the addresses that YouTube takes for a robot.
	suspects map[string]bool
	log      []string
}

// channel is a YouTube channel.
type channel struct {
	id, handle, title string
	videos            []string // newest first
}

func newSite(media string) *site {
	return &site{
		media: media, videos: map[string]*video{}, channels: map[string]*channel{},
		streams: map[string]*liveStream{}, pages: map[string]http.HandlerFunc{},
	}
}

// publish puts videos on the site. The files default to a video and a sound
// track of their own, like YouTube's best quality.
func (s *site) publish(videos ...video) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range videos {
		if len(v.files) == 0 {
			v.files = []string{videoOnly, audioOnly}
		}
		if v.published.IsZero() {
			v.published = time.Date(2024, 5, 17, 10, 0, 0, 0, time.UTC)
		}
		s.videos[v.id] = &v
	}
}

// rename gives a video another title.
func (s *site) rename(id, title string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.videos[id].title = title
}

func watchURL(id string) string { return "https://" + youtubeHost + "/watch?v=" + id }

func (s *site) note(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = append(s.log, time.Now().Format("15:04:05.000 ")+fmt.Sprintf(format, args...))
}

func (s *site) history() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.log)
}

// count returns how many lines of the history contain text.
func (s *site) count(text string) int {
	n := 0
	for _, line := range s.history() {
		if strings.Contains(line, text) {
			n++
		}
	}
	return n
}

func (s *site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Host {
	case mediaHost:
		if strings.HasPrefix(r.URL.Path, "/live/") {
			s.serveLive(w, r)
			return
		}
		s.serveMedia(w, r)
	case imageHost:
		s.note("GET thumbnail %s", r.URL.Path)
		http.ServeFile(w, r, filepath.Join(s.media, thumbnail))
	case siteHost:
		s.servePage(w, r)
	default:
		s.serveYouTube(w, r)
	}
}

func (s *site) servePage(w http.ResponseWriter, r *http.Request) {
	s.note("%s %s%s", r.Method, r.Host, r.URL.Path)
	s.mu.Lock()
	page := s.pages[r.URL.Path]
	s.mu.Unlock()
	if page == nil {
		http.NotFound(w, r)
		return
	}
	page(w, r)
}

func (s *site) serveYouTube(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/journeys/video/"):
		if id := strings.TrimPrefix(r.URL.Path, "/journeys/video/"); s.suspicious(r) {
			s.note("GET metadata of %s by a suspect", id)
			_ = json.NewEncoder(w).Encode(map[string]any{"problem": robot})
		} else {
			s.servePlayer(w, id)
		}
	case r.URL.Path == "/journeys/tab":
		s.serveTab(w, r.URL.Query().Get("channel"), r.URL.Query().Get("tab"))
	case strings.HasPrefix(r.URL.Path, "/journeys/subtitle/"):
		s.note("GET subtitle")
		_, _ = fmt.Fprint(w, "WEBVTT\n\n00:00.000 --> 00:02.000\nHello\n")
	case strings.HasPrefix(r.URL.Path, chatPage), r.URL.Path == "/live_chat_replay":
		s.serveChat(w, r)
	case r.URL.Path == "/feeds/videos.xml":
		s.serveFeed(w, r)
	default:
		s.note("%s %s%s -> 404", r.Method, r.Host, r.URL.Path)
		http.NotFound(w, r)
	}
}

func (s *site) suspicious(r *http.Request) bool {
	from, _, _ := net.SplitHostPort(r.RemoteAddr)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.suspects[from]
}

// servePlayer answers the plugin with a yt-dlp info document.
func (s *site) servePlayer(w http.ResponseWriter, id string) {
	s.note("GET metadata of %s", id)
	s.mu.Lock()
	v, stream := s.videos[id], s.streams[id]
	s.mu.Unlock()
	answer := map[string]any{"problem": "Video unavailable"}
	switch {
	case v == nil:
	case v.problem != "":
		answer = map[string]any{"problem": v.problem}
	default:
		info := s.info(v)
		answer = map[string]any{"info": info}
		if stream != nil {
			info["live_status"], info["release_timestamp"] = stream.status(), v.published.Unix()
			info["duration"] = liveLength
			if stream.running() {
				delete(info, "duration")
			}
			// A download that began while the stream ran asks again at its end.
			answer["live"] = stream.describe()
		}
	}
	_ = json.NewEncoder(w).Encode(answer)
}

func (s *site) info(v *video) map[string]any {
	info := map[string]any{
		"id": v.id, "title": v.title, "description": "About " + v.title + ".\nSecond line, visit https://example.org/",
		"uploader": "Journey Channel", "uploader_id": "@journeys", "uploader_url": "https://www.youtube.com/@journeys",
		"channel": "Journey Channel", "channel_id": channelID, "channel_url": "https://www.youtube.com/channel/" + channelID,
		"upload_date": v.published.Format("20060102"), "timestamp": v.published.Unix(),
		"duration": 6, "categories": []string{"Education"}, "tags": []string{"journey", "árvíztűrő"},
		"thumbnail": "https://" + imageHost + "/vi/" + v.id + "/hq720.jpg",
		"subtitles": map[string]any{"en": []any{map[string]any{"ext": "vtt", "url": "https://" + youtubeHost + "/journeys/subtitle/" + v.id}}},
		"formats":   s.formats(v),
	}
	switch v.availability {
	case "-":
	case "":
		info["availability"] = "public"
	default:
		info["availability"] = v.availability
	}
	if v.liveStatus != "" {
		info["live_status"] = v.liveStatus
	}
	if v.chat != nil {
		info["subtitles"].(map[string]any)["live_chat"] = v.chatReplay()
	}
	return info
}

func (s *site) formats(v *video) []any {
	var formats []any
	for i, file := range v.files {
		format := map[string]any{
			"format_id": fmt.Sprint(137 + i), "ext": strings.TrimPrefix(filepath.Ext(file), "."),
			// The link holds the visitor's address, as YouTube's links do.
			"url": fmt.Sprintf("https://%s/videoplayback?expire=1765000000&ip=%s&id=%s&file=%s&sig=AJfQdSswRQIhAJ",
				mediaHost, visitorAddress, v.id, file),
			"protocol": "https", "vcodec": "avc1.4d400c", "acodec": "mp4a.40.2", "width": 160, "height": 90,
		}
		switch file {
		case videoOnly, liveVideo:
			format["acodec"] = "none"
		case audioOnly, liveAudio:
			format["vcodec"] = "none"
			delete(format, "width")
			delete(format, "height")
		}
		if stat, err := os.Stat(filepath.Join(s.media, file)); err == nil && v.size == 0 {
			format["filesize"] = stat.Size()
		}
		if v.size > 0 && i == 0 {
			format["filesize"] = v.size
		}
		formats = append(formats, format)
	}
	return formats
}

func (s *site) serveMedia(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	id, file := query.Get("id"), filepath.Base(query.Get("file"))
	s.note("%s media %s %s", r.Method, id, file)
	s.mu.Lock()
	observe := s.onMedia
	s.mu.Unlock()
	if observe != nil {
		observe(id)
	}
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeFile(w, r, filepath.Join(s.media, file))
}
