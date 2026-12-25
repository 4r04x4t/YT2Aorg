//go:build journeys && linux

package journeys

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	liveDir      = "live" // inside mediaDir
	liveFragment = 2      // seconds
	liveLength   = 24     // seconds
	liveRate     = 25     // pictures per second
	// liveBehind is how much of the stream exists when a journey begins, so
	// that it shows whether the recording starts at the beginning.
	liveBehind = 4 // fragments
	// The finished video that the page offers after the stream. It has the
	// same content.
	liveVideo = "live-video.mp4"
	liveAudio = "live-audio.m4a"
)

// liveStream is a stream that runs while the journey does. Its media comes in
// numbered fragments, one more every liveFragment seconds.
type liveStream struct {
	began time.Time

	mu sync.Mutex
	// ready fragments were there at the time since. In a pause there is no
	// time, and no fragment is added.
	ready int
	since time.Time
}

// goLive starts a stream. Its page becomes that of the finished video when the
// stream is over.
func (s *site) goLive(id, title string) *liveStream {
	stream := &liveStream{
		began: time.Now().Add(-liveBehind * liveFragment * time.Second),
		ready: liveBehind, since: time.Now(),
	}
	s.publish(video{id: id, title: title, published: stream.began, files: []string{liveVideo, liveAudio}})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.streams[id] = stream
	return stream
}

// pause stops the stream for a while, so that a journey does not depend on how
// fast this computer is.
func (l *liveStream) pause() { l.set(l.fragments(), time.Time{}) }

func (l *liveStream) resume() { l.set(l.fragments(), time.Now()) }

// end makes the rest of the stream pass at once.
func (l *liveStream) end() { l.set(liveLength/liveFragment, time.Time{}) }

func (l *liveStream) set(ready int, since time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ready, l.since = ready, since
}

func (l *liveStream) fragments() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.since.IsZero() {
		return l.ready
	}
	return min(liveLength/liveFragment, l.ready+int(time.Since(l.since)/time.Second)/liveFragment)
}

func (l *liveStream) running() bool { return l.fragments() < liveLength/liveFragment }

func (l *liveStream) status() string {
	if l.running() {
		return "is_live"
	}
	return "was_live"
}

// describe is what the plugin needs to know about the stream.
func (l *liveStream) describe() map[string]any {
	return map[string]any{
		"status": l.status(), "fragment": liveFragment,
		"began": l.began.Unix(),
	}
}

// serveLive serves /live/<id>/dash/<V|A>?sq=<n> and /live/<id>/hls/<file>.
func (s *site) serveLive(w http.ResponseWriter, r *http.Request) {
	s.note("%s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/live/"), "/")
	s.mu.Lock()
	stream := s.streams[parts[0]]
	s.mu.Unlock()
	if stream == nil || len(parts) < 3 {
		http.NotFound(w, r)
		return
	}
	dir := filepath.Join(s.media, liveDir)
	switch {
	case parts[1] == "hls" && filepath.Ext(parts[2]) == ".m3u8":
		stream.servePlaylist(w, filepath.Join(dir, "live.m3u8"))
	case parts[1] == "hls":
		http.ServeFile(w, r, filepath.Join(dir, filepath.Base(parts[2])))
	default:
		stream.serveFragment(w, r, dir, map[string]string{"V": "0", "A": "1"}[parts[2]])
	}
}

// serveFragment sends one fragment with its own file header. Another header
// names the newest fragment.
func (l *liveStream) serveFragment(w http.ResponseWriter, r *http.Request, dir, track string) {
	newest := l.fragments() - 1
	w.Header().Set("X-Head-Seqnum", strconv.Itoa(newest))
	// yt-dlp puts the number into the path or into the query.
	number, err := strconv.Atoi(r.URL.Query().Get("sq"))
	if err != nil {
		return
	}
	header, errHeader := os.ReadFile(filepath.Join(dir, "init-"+track+".m4s"))                              // #nosec G304,G703 -- file of the kit
	fragment, errBody := os.ReadFile(filepath.Join(dir, fmt.Sprintf("chunk-%s-%05d.m4s", track, number+1))) // #nosec G304,G703 -- file of the kit
	if number > newest || errHeader != nil || errBody != nil {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(append(header, fragment...))
}

// servePlaylist sends the HLS playlist up to the newest fragment.
func (l *liveStream) servePlaylist(w http.ResponseWriter, path string) {
	whole, err := os.ReadFile(path) // #nosec G304 -- file of the kit
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	left := l.fragments()
	for line := range strings.Lines(string(whole)) {
		if strings.HasPrefix(line, "#EXTINF") {
			if left == 0 {
				return
			}
			left--
		}
		if !strings.HasPrefix(line, "#EXT-X-PLAYLIST-TYPE") {
			_, _ = w.Write([]byte(line))
		}
	}
}

// makeLiveMedia creates the fragments of a stream, as separate video and
// sound and as HLS, and the finished video.
func makeLiveMedia(dir string) error {
	dir = filepath.Join(dir, liveDir)
	if err := os.Mkdir(dir, 0o755); err != nil { // #nosec G301 -- read by the user of the sandbox
		return err
	}
	source := []string{
		"-f", "lavfi", "-i", numberedPictures(), "-f", "lavfi", "-i", numberedTones(),
		"-t", strconv.Itoa(liveLength), "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast",
		"-g", "50", "-keyint_min", "50", "-sc_threshold", "0", "-bf", "0", "-c:a", "aac",
	}
	fragment := strconv.Itoa(liveFragment)
	dash := join(source, []string{"-output_ts_offset", "100", "-f", "dash", "-seg_duration", fragment,
		"-adaptation_sets", "id=0,streams=v id=1,streams=a", "-init_seg_name", "init-$RepresentationID$.m4s",
		"-media_seg_name", "chunk-$RepresentationID$-$Number%05d$.m4s", "live.mpd"})
	hls := join(source, []string{"-f", "hls", "-hls_time", fragment, "-hls_list_size", "0", "live.m3u8"})
	if err := ffmpeg(dir, dash...); err != nil {
		return err
	}
	if err := ffmpeg(dir, hls...); err != nil {
		return err
	}
	// YouTube's files begin with their header, so they can be read from a pipe.
	fragmented := []string{"-c", "copy", "-movflags", "+frag_keyframe+empty_moov+delay_moov+default_base_moof"}
	return ffmpeg(dir, join([]string{"-i", "live.m3u8", "-map", "0:v"}, fragmented, []string{filepath.Join("..", liveVideo)},
		[]string{"-map", "0:a", "-bsf:a", "aac_adtstoasc"}, fragmented, []string{filepath.Join("..", liveAudio)})...)
}
