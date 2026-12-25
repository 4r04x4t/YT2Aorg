//go:build integration

package ytdlp

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// These tests run the real yt-dlp and ffmpeg against a server on the loopback
// interface, with media made by ffmpeg. They need no network:
//
//	go test -tags integration -run IntegrationLoopback ./internal/adapters/ytdlp/

const dashManifest = `<?xml version="1.0"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static" mediaPresentationDuration="PT8S" minBufferTime="PT2S" profiles="urn:mpeg:dash:profile:isoff-on-demand:2011"><Period>
<AdaptationSet mimeType="video/mp4" contentType="video"><Representation id="v" codecs="avc1.64000c" width="320" height="180" bandwidth="200"><BaseURL>v.mp4</BaseURL></Representation></AdaptationSet>
<AdaptationSet mimeType="audio/mp4" contentType="audio"><Representation id="a" codecs="mp4a.40.2" audioSamplingRate="44100" bandwidth="100"><BaseURL>a.m4a</BaseURL></Representation></AdaptationSet>
</Period></MPD>`

const masterPlaylist = `#EXTM3U
#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="s",NAME="English",LANGUAGE="en",DEFAULT=YES,URI="subs.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=200000,RESOLUTION=320x180,CODECS="avc1.64000c,mp4a.40.2",SUBTITLES="s"
index.m3u8
`

const subtitlePlaylist = `#EXTM3U
#EXT-X-VERSION:3
#EXT-X-TARGETDURATION:4
#EXT-X-PLAYLIST-TYPE:VOD
#EXTINF:4.0,
good.vtt
#EXTINF:4.0,
gone.vtt
#EXT-X-ENDLIST
`

const podcastFeed = `<?xml version="1.0"?><rss version="2.0"><channel><title>Podcast</title><link>http://127.0.0.1/</link>
<item><title>One</title><link>http://127.0.0.1/1/index.html</link></item>
<item><title>Two</title><link>http://127.0.0.1/2/index.html</link></item>
</channel></rss>`

// mediaSite serves a directory of media. Files named in status are answered
// with that HTTP status instead, and segments are sent after a delay.
type mediaSite struct {
	*httptest.Server
	dir string

	mu       sync.Mutex
	delay    time.Duration
	status   map[string]int
	requests map[string]int
	cookies  []string
}

func (s *mediaSite) set(delay time.Duration, status map[string]int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delay, s.status = delay, status
}

func (s *mediaSite) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	name := filepath.Base(req.URL.Path)
	s.mu.Lock()
	s.requests[name]++
	s.cookies = append(s.cookies, req.Header.Get("Cookie"))
	delay, status := s.delay, s.status[name]
	s.mu.Unlock()
	if status != 0 {
		http.Error(w, http.StatusText(status), status)
		return
	}
	if filepath.Ext(name) == ".ts" {
		time.Sleep(delay)
	}
	http.SetCookie(w, &http.Cookie{Name: "rotated", Value: "yes", Path: "/", MaxAge: 3600}) // #nosec G124 -- plain HTTP on loopback
	if kind, ok := map[string]string{
		".m3u8": "application/vnd.apple.mpegurl", ".mpd": "application/dash+xml", ".vtt": "text/vtt",
		".ts": "video/mp2t", ".xml": "application/rss+xml", ".gif": "image/gif",
	}[filepath.Ext(name)]; ok {
		w.Header().Set("Content-Type", kind)
	}
	http.ServeFile(w, req, filepath.Join(s.dir, name))
}

func (s *mediaSite) count(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[name]
}

// newMediaSite makes eight seconds of video and serves them as one file, as
// HLS and as DASH with separate streams.
func newMediaSite(t *testing.T) *mediaSite {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	dir := t.TempDir()
	video := []string{"-f", "lavfi", "-i", "testsrc=s=320x180:r=10:d=8"}
	audio := []string{"-f", "lavfi", "-i", "sine=d=8"}
	encode := []string{"-c:v", "libx264", "-g", "10", "-pix_fmt", "yuv420p", "-c:a", "aac"}
	for _, args := range [][]string{
		append(append(append([]string{}, video...), encode...), "v.mp4"),
		append(append(append([]string{}, audio...), encode...), "a.m4a"),
		append(append(append(append([]string{}, video...), audio...), encode...),
			"-f", "hls", "-hls_time", "2", "-hls_playlist_type", "vod", "-hls_segment_filename", "seg%d.ts", "index.m3u8"),
	} {
		cmd := exec.CommandContext(t.Context(), ffmpeg, append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}, args...)...) //nolint:gosec // test media
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("make test media: %v: %s", err, out)
		}
	}
	for name, content := range map[string]string{
		"dash.mpd": dashManifest, "master.m3u8": masterPlaylist, "subs.m3u8": subtitlePlaylist, "feed.xml": podcastFeed,
		"good.vtt":   "WEBVTT\n\n00:00.000 --> 00:01.000\nhello\n",
		"poster.gif": "GIF89a",
		"page.html":  `<html><title>t</title><video poster="poster.gif"><source src="v.mp4" type="video/mp4"></video></html>`,
		"tracks.html": `<html><title>t</title><video><source src="v.mp4" type="video/mp4">` +
			`<track kind="subtitles" srclang="en" src="gone.vtt"><track kind="subtitles" srclang="de" src="busy.vtt">` +
			`<track kind="subtitles" srclang="hu" src="good.vtt"></video></html>`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	site := &mediaSite{dir: dir, requests: map[string]int{}}
	site.Server = httptest.NewServer(site)
	t.Cleanup(site.Close)
	return site
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// TestIntegrationLoopbackFragments: a video with a hole must never pass, and
// a fragment lost in the middle is not a bot check.
func TestIntegrationLoopbackFragments(t *testing.T) {
	tests := []struct {
		name   string
		status map[string]int
		extra  []string
		want   error
	}{
		{"complete", nil, nil, nil},
		{"gone", map[string]int{"seg2.ts": 404}, nil, domain.ErrIncompleteDownload},
		{"expired URLs", map[string]int{"seg2.ts": 403, "seg3.ts": 403}, nil, domain.ErrIncompleteDownload},
		{"expired URLs, concurrent", map[string]int{"seg2.ts": 403, "seg3.ts": 403}, []string{"--concurrent-fragments", "4"}, domain.ErrIncompleteDownload},
		{"gone for good", map[string]int{"seg2.ts": 410}, nil, domain.ErrIncompleteDownload},
		{"blocked from the start", map[string]int{"seg0.ts": 403, "seg1.ts": 403, "seg2.ts": 403, "seg3.ts": 403}, nil, domain.ErrBotCheck},
	}
	site := newMediaSite(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			site.set(0, tt.status)
			r := realRunner(t, Options{ExtraArgs: tt.extra})
			dl, err := r.Download(t.Context(), site.URL+"/index.m3u8", t.TempDir(), domain.FetchOptions{})
			if tt.want == nil {
				if err != nil || !hasFile(dl.Files, "index.mp4") {
					t.Fatalf("Download = %+v, %v", dl.Files, err)
				}
				return
			}
			if !errors.Is(err, tt.want) || tt.want != domain.ErrBotCheck && errors.Is(err, domain.ErrBotCheck) {
				t.Errorf("Download = %+v, %v; want %v", dl.Files, err, tt.want)
			}
		})
	}
}

// TestIntegrationLoopbackSizeLimit: yt-dlp ignores --max-filesize for HLS, so
// the runner has to stop it.
func TestIntegrationLoopbackSizeLimit(t *testing.T) {
	site := newMediaSite(t)
	var total int64
	for i := range 4 {
		total += fileSize(t, filepath.Join(site.dir, fmt.Sprintf("seg%d.ts", i)))
	}
	r := realRunner(t, Options{})
	info, err := r.Probe(t.Context(), site.URL+"/index.m3u8", domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if size, err := info.EstimatedSize(); err != nil || size != 0 {
		t.Fatalf("estimated size = %d, %v; the test needs an unknown size", size, err)
	}
	if _, err := r.Download(t.Context(), site.URL+"/index.m3u8", t.TempDir(), domain.FetchOptions{MaxFilesize: total}); err != nil {
		t.Errorf("Download within the limit: %v", err)
	}
	before := site.count("seg3.ts")
	site.set(2*time.Second, nil)
	// Every fragment is smaller than the limit; the second of four passes it.
	_, err = r.Download(t.Context(), site.URL+"/index.m3u8", t.TempDir(), domain.FetchOptions{MaxFilesize: total * 2 / 5})
	if !errors.Is(err, domain.ErrNeedsSpace) {
		t.Errorf("err = %v, want ErrNeedsSpace", err)
	}
	if site.count("seg3.ts") != before {
		t.Error("yt-dlp went on to the last fragment, want it stopped")
	}
}

// TestIntegrationLoopbackMissingStream: yt-dlp exits with status 0 after it
// skipped a stream or could not join the streams.
func TestIntegrationLoopbackMissingStream(t *testing.T) {
	site := newMediaSite(t)
	video, audio := fileSize(t, filepath.Join(site.dir, "v.mp4")), fileSize(t, filepath.Join(site.dir, "a.m4a"))
	between := (video + audio) / 2 // more than one stream, less than the other
	tests := []struct {
		name  string
		page  string
		extra []string
		opts  domain.FetchOptions
		want  error
	}{
		{"joined", "/dash.mpd", nil, domain.FetchOptions{}, nil},
		{"separate", "/dash.mpd", nil, domain.FetchOptions{Streams: domain.StreamsSeparate}, nil},
		{"one stream over the limit, joined", "/dash.mpd", nil, domain.FetchOptions{MaxFilesize: between}, domain.ErrNeedsSpace},
		{"one stream over the limit, separate", "/dash.mpd", nil, domain.FetchOptions{MaxFilesize: between, Streams: domain.StreamsSeparate}, domain.ErrNeedsSpace},
		{"only the poster fits", "/page.html", nil, domain.FetchOptions{MaxFilesize: 100}, domain.ErrNeedsSpace},
		{"no ffmpeg", "/dash.mpd", []string{"--ffmpeg-location", filepath.Join(site.dir, "none")}, domain.FetchOptions{}, domain.ErrIncompleteDownload},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := realRunner(t, Options{ExtraArgs: tt.extra})
			dl, err := r.Download(t.Context(), site.URL+tt.page, t.TempDir(), tt.opts)
			if !errors.Is(err, tt.want) {
				t.Fatalf("Download = %+v, %v; want %v", dl.Files, err, tt.want)
			}
			if tt.want != nil {
				return
			}
			want := []string{"dash.mp4"}
			if tt.opts.Streams == domain.StreamsSeparate {
				want = []string{"dash.fa.m4a", "dash.fv.mp4"}
			}
			for _, name := range append(want, "dash.info.json") {
				if !hasFile(dl.Files, name) {
					t.Errorf("files %+v lack %s", dl.Files, name)
				}
			}
		})
	}
}

// TestIntegrationLoopbackSideFiles: subtitles and thumbnails that fail do not
// stop the video and do not explain its failure.
func TestIntegrationLoopbackSideFiles(t *testing.T) {
	site := newMediaSite(t)
	for _, tt := range []struct {
		page, wantFile string
		gone           int // HTTP status of gone.vtt
	}{
		{"/tracks.html", "tracks-1.hu.vtt", 404},
		{"/master.m3u8", "master.mp4", 404},
		{"/master.m3u8", "master.mp4", 403},
		{"/master.m3u8", "master.mp4", 429},
	} {
		t.Run(fmt.Sprint(tt.page, " ", tt.gone), func(t *testing.T) {
			site.set(0, map[string]int{"poster.gif": 403, "gone.vtt": tt.gone, "busy.vtt": 429})
			var log warningLog
			r := realRunner(t, Options{OnWarning: log.add})
			dl, err := r.Download(t.Context(), site.URL+tt.page, t.TempDir(), domain.FetchOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !hasFile(dl.Files, tt.wantFile) {
				t.Errorf("files %+v lack %s", dl.Files, tt.wantFile)
			}
			if !strings.Contains(log.joined(), "subtitle") {
				t.Errorf("warnings = %q, want one about the subtitles", log.joined())
			}
		})
	}
	site.set(0, map[string]int{"poster.gif": 403, "v.mp4": 404})
	_, err := realRunner(t, Options{}).Download(t.Context(), site.URL+"/page.html", t.TempDir(), domain.FetchOptions{})
	if err == nil || errors.Is(err, domain.ErrBotCheck) {
		t.Errorf("err = %v, want a failure that is not a bot check", err)
	}
}

func TestIntegrationLoopbackEntriesWithoutID(t *testing.T) {
	site := newMediaSite(t)
	entries, err := realRunner(t, Options{}).Entries(t.Context(), site.URL+"/feed.xml", domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].ID == "" || entries[0].ID == entries[1].ID {
		t.Errorf("entries = %+v, want two with different IDs", entries)
	}
}

// TestIntegrationLoopbackCookies: the site gets the user's cookies, and the
// user's file stays as it is, even when it is read-only.
func TestIntegrationLoopbackCookies(t *testing.T) {
	site := newMediaSite(t)
	content := "# Netscape HTTP Cookie File\n127.0.0.1\tFALSE\t/\tFALSE\t0\tSID\tmarker\n"
	path := filepath.Join(t.TempDir(), "cookies.txt")
	if err := os.WriteFile(path, []byte(content), 0o400); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	r := realRunner(t, Options{TempDir: tmp})
	if _, err := r.Download(t.Context(), site.URL+"/page.html", t.TempDir(), domain.FetchOptions{CookiesFile: path}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(site.cookies, "\n"), "SID=marker") {
		t.Errorf("cookies sent = %q, want the user's", site.cookies)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != content { //nolint:gosec // test file
		t.Errorf("user's file = %q, %v; want it unchanged", got, err)
	}
	assertNoEntries(t, tmp)
}

// refusingPlugin is a yt-dlp extractor that refuses every video the way the
// YouTube extractor does: with raise_no_formats, which
// --ignore-no-formats-error turns into a warning.
const refusingPlugin = `from yt_dlp.extractor.common import InfoExtractor

REASONS = {
    'upcoming': 'This live event will begin in 3 days.',
    'bot': 'Sign in to confirm you\u2019re not a bot',
    'private': 'Private video. Sign in if you\u2019ve been granted access to this video',
    'removed': 'Video unavailable. This video has been removed by the uploader',
    'members': 'Join this channel to get access to members-only content like this video',
    'age': 'Sign in to confirm your age. This video may be inappropriate for some users.',
}


class RefusingIE(InfoExtractor):
    _VALID_URL = r'https?://refusing\.invalid/(?P<id>\w+)'

    def _real_extract(self, url):
        video_id = self._match_id(url)
        self.raise_no_formats(REASONS[video_id], expected=True)
        return {
            'id': video_id, 'title': video_id, 'formats': [], 'availability': 'public',
            'live_status': 'is_upcoming' if video_id == 'upcoming' else 'is_live',
            'release_timestamp': 1798761600,
        }
`

// TestIntegrationLoopbackRefusals: only a stream that has not begun may be
// read without formats, in every output encoding.
func TestIntegrationLoopbackRefusals(t *testing.T) {
	plugins := t.TempDir()
	dir := filepath.Join(plugins, "refusing", "yt_dlp_plugins", "extractor")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "refusing.py"), []byte(refusingPlugin), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, encoding := range []string{"cp1250", "iso8859-2"} {
		r := realRunner(t, Options{
			ExtraArgs: []string{"--plugin-dirs", plugins},
			Env:       []string{"PYTHONIOENCODING=" + encoding},
		})
		for id, want := range map[string]error{
			"bot": domain.ErrBotCheck, "private": domain.ErrUnavailable, "removed": domain.ErrUnavailable,
			"members": domain.ErrMembersOnly, "age": domain.ErrAgeRestricted,
		} {
			if _, err := r.Probe(t.Context(), "https://refusing.invalid/"+id, domain.FetchOptions{}); !errors.Is(err, want) {
				t.Errorf("%s: Probe(%s) = %v, want %v", encoding, id, err, want)
			}
		}
		info, err := r.Probe(t.Context(), "https://refusing.invalid/upcoming", domain.FetchOptions{})
		if err != nil || info.LiveStatus != "is_upcoming" || info.ReleaseTimestamp != 1798761600 {
			t.Errorf("%s: upcoming stream = %q at %d, %v", encoding, info.LiveStatus, info.ReleaseTimestamp, err)
		}
	}
}
