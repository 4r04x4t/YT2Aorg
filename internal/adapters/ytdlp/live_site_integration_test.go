//go:build integration

package ytdlp

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

const (
	siteFragment = 2  // seconds
	siteLength   = 60 // seconds
	// siteShift is where the clock of the stream starts. Players of the real
	// site rely on a common clock of both formats, and so does the recorder.
	siteShift = 100
)

// liveSite is a loopback server that behaves like the media servers of a live
// stream: numbered fragments that appear one after the other, each with its
// own file header, and a header that names the newest one.
type liveSite struct {
	*httptest.Server
	media string

	mu      sync.Mutex
	began   time.Time
	backlog int // fragments that exist at the beginning
	total   int
	age     time.Duration // how much longer the stream is said to be running
	over    bool
	pauseAt int           // no new fragment after this one ...
	pause   time.Duration // ... for so long
	formats []string
	gone    map[string]bool // "format/number" of fragments that are missing
	ends    map[string]int  // number of fragments of a format that is shorter than total
	latency time.Duration   // before every answer with media
	says    float64         // announced seconds per fragment, if not the real ones
	hls     bool
	// rendition is the format ID of the sound when the HLS stream has video and
	// audio in two playlists.
	rendition string
	chat      bool
	requests  []string
	chats     int
}

func newLiveSite(t *testing.T, media string) *liveSite {
	t.Helper()
	site := &liveSite{media: media, began: time.Now(), formats: []string{"V", "A"}, gone: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", site.serveState)
	mux.HandleFunc("GET /media/{format}", site.serveMedia)
	mux.HandleFunc("GET /hls/{name}", site.serveHLS)
	mux.HandleFunc("GET /chatpage", site.serveChatPage)
	mux.HandleFunc("/live_chat", site.serveChat)
	mux.HandleFunc("/youtubei/", site.serveChat)
	site.Server = httptest.NewServer(mux)
	t.Cleanup(site.Close)
	return site
}

// head is the number of fragments that exist now. The lock is held.
func (s *liveSite) head() int {
	elapsed := time.Since(s.began)
	if s.pause > 0 {
		reach := time.Duration(s.pauseAt-s.backlog) * siteFragment * time.Second
		if elapsed > reach {
			elapsed = max(reach, elapsed-s.pause)
		}
	}
	return min(s.total, s.backlog+int(elapsed.Seconds())/siteFragment)
}

// live also holds the end back until the chat was read a few times, because the
// tools may need longer to start than the stream lasts.
func (s *liveSite) live() bool {
	return !s.over && (s.head() < s.total || s.chat && s.chats < 3)
}

func (s *liveSite) serveState(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := "post_live"
	if s.live() {
		status = "is_live"
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": status, "began": s.began.Add(-s.age).Unix() - int64(s.backlog*siteFragment),
		"fragment": cmp.Or(s.says, siteFragment), "formats": s.formats, "hls": s.hls, "rendition": s.rendition, "chat": s.chat,
	})
}

func (s *liveSite) serveMedia(w http.ResponseWriter, r *http.Request) {
	format := r.PathValue("format")
	s.mu.Lock()
	head := s.head()
	if end, ok := s.ends[format]; ok {
		head = min(head, end)
	}
	name := format + "/" + r.URL.Query().Get("sq")
	gone := s.gone[name]
	if r.Method == http.MethodGet {
		s.requests = append(s.requests, name)
	}
	s.mu.Unlock()
	time.Sleep(s.latency)
	w.Header().Set("X-Head-Seqnum", strconv.Itoa(head-1))
	number, err := strconv.Atoi(r.URL.Query().Get("sq"))
	if err != nil {
		return // only the header was wanted
	}
	if gone || number >= head {
		http.NotFound(w, r)
		return
	}
	stream := map[string]string{"V": "0", "A": "1", "B": "1"}[format]
	header, errH := os.ReadFile(filepath.Join(s.media, "init-"+stream+".m4s"))
	fragment, errF := os.ReadFile(filepath.Join(s.media, fmt.Sprintf("chunk-%s-%05d.m4s", stream, number+1)))
	if errH != nil || errF != nil {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(append(header, fragment...))
}

// serveHLS ends the stream with the last segment of the playlist.
func (s *liveSite) serveHLS(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == fmt.Sprintf("live%d.ts", s.total-1) || name == fmt.Sprintf("v%d.ts", s.total-1) {
		s.mu.Lock()
		s.over = true
		s.mu.Unlock()
	}
	http.ServeFile(w, r, filepath.Join(s.media, "hls", filepath.Base(name)))
}

// firstRequests returns the first fragment number of each download of format.
func (s *liveSite) firstRequests(format string) []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var firsts []int
	last := -2
	for _, name := range s.requests {
		var number int
		if _, err := fmt.Sscanf(name, format+"/%d", &number); err != nil {
			continue
		}
		if number != last+1 && number != last {
			firsts = append(firsts, number)
		}
		last = number
	}
	return firsts
}

// requested counts the requests for one fragment, named "format/number".
func (s *liveSite) requested(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(slices.DeleteFunc(slices.Clone(s.requests), func(request string) bool { return request != name }))
}

func (s *liveSite) serveChatPage(w http.ResponseWriter, _ *http.Request) {
	const page = `<html><script>var ytInitialData = {"contents":{"twoColumnWatchNextResults":{"conversationBar":` +
		`{"liveChatRenderer":{"continuations":[{"reloadContinuationData":{"continuation":"c0"}}]}}}}};</script>` +
		`<script>ytcfg.set({"INNERTUBE_API_KEY":"k","INNERTUBE_CONTEXT":{"client":{"visitorData":"v","clientName":"WEB","clientVersion":"2.0"}}});</script></html>`
	w.Header().Set("Content-Type", "text/html")
	_, _ = w.Write([]byte(page))
}

func (s *liveSite) serveChat(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.chats++
	number, live := s.chats, s.live()
	s.mu.Unlock()
	message := map[string]any{"addChatItemAction": map[string]any{"item": map[string]any{"liveChatTextMessageRenderer": map[string]any{
		"timestampUsec": strconv.FormatInt(time.Now().UnixMicro(), 10),
		"message":       map[string]any{"runs": []any{map[string]any{"text": fmt.Sprintf("message %d", number)}}},
	}}}}
	chat := map[string]any{"actions": []any{message}}
	if live {
		chat["continuations"] = []any{map[string]any{"timedContinuationData": map[string]any{"continuation": "next", "timeoutMs": 500}}}
	}
	body, _ := json.Marshal(map[string]any{"continuationContents": map[string]any{"liveChatContinuation": chat}})
	if r.URL.Path == "/live_chat" {
		w.Header().Set("Content-Type", "text/html")
		body = slices.Concat([]byte(`<script>window["ytInitialData"] = `), body, []byte(`;</script>`))
	}
	_, _ = w.Write(body)
}

// makeLiveMedia creates a stream with a flash and a beep at the same moment
// every 5 seconds, as fragments with separate video and audio and as HLS.
func makeLiveMedia(t *testing.T, seconds int) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "hls"), 0o700); err != nil {
		t.Fatal(err)
	}
	source := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin", "-y",
		"-f", "lavfi", "-i", "color=c=black:s=160x90:r=25,drawbox=c=white:t=fill:enable='lt(mod(t,5),0.4)',format=yuv420p",
		"-f", "lavfi", "-i", "sine=frequency=1000:sample_rate=48000,volume='if(lt(mod(t,5),0.4),1,0)':eval=frame",
		"-t", strconv.Itoa(seconds), "-c:v", "libx264", "-preset", "ultrafast", "-g", "50", "-keyint_min", "50",
		"-sc_threshold", "0", "-bf", "0", "-c:a", "aac",
	}
	runFFmpeg(t, dir, append(slices.Clone(source), "-output_ts_offset", strconv.Itoa(siteShift),
		"-f", "dash", "-seg_duration", strconv.Itoa(siteFragment), "-adaptation_sets", "id=0,streams=v id=1,streams=a",
		"-init_seg_name", "init-$RepresentationID$.m4s", "-media_seg_name", "chunk-$RepresentationID$-$Number%05d$.m4s", "out.mpd")...)
	playlist := []string{"-f", "hls", "-hls_time", "2", "-hls_list_size", "0"}
	runFFmpeg(t, filepath.Join(dir, "hls"), slices.Concat(source, playlist, []string{"live.m3u8"})...)
	runFFmpeg(t, filepath.Join(dir, "hls"), slices.Concat(
		[]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-i", "live.m3u8"},
		[]string{"-map", "0:v", "-c", "copy"}, playlist, []string{"v.m3u8"},
		[]string{"-map", "0:a", "-c", "copy"}, playlist, []string{"a.m3u8"})...)
	return dir
}

func runFFmpeg(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "ffmpeg", args...) //nolint:gosec // G204: generated arguments
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, output)
	}
	return string(output)
}
