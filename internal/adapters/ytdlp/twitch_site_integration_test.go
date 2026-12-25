//go:build integration

package ytdlp

import (
	"cmp"
	"crypto/sha1" //nolint:gosec // G505: the name of a folder, as on the real site
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

//go:embed testdata/twitch_plugins
var twitchPlugins embed.FS

const localLogin = "example_streamer"

// localTwitch is a loopback server that answers like Twitch, as seen on
// 2026-12-23. Its stream has 2-second segments that appear one after the other.
type localTwitch struct {
	*httptest.Server
	media  string
	folder string // of the segments below media, hls if empty
	// started is when the stream of irregularStream began.
	started time.Time

	mu     sync.Mutex
	stream *localStream // what the channel shows now, or nil
	videos []*localVideo
	log    []string
}

// localStream is one broadcast.
type localStream struct {
	id      string
	kind    string // live or rerun
	started time.Time
	clock   time.Time // when segment backlog appeared
	backlog int
	waiting bool // the clock begins with the first look at the playlist
	total   int  // after so many segments the stream is over
	next    *localStream
	// The channel is offline from segment away on and goes on with segment back.
	away, back int
	// ads are the segments that show advertising instead of the stream.
	ads map[int]bool
	// window is the number of segments in the playlist, localWindow if 0.
	window int
	// newClock is the segment with which the encoder of the streamer starts again.
	newClock int
	odd      string // a line that the recorder does not expect
}

// localVideo is one stored broadcast. Its playlist grows as long as its stream runs.
type localVideo struct {
	id          string
	stream      *localStream
	streamID    string
	started     time.Time
	length      int // seconds
	picture     bool
	subscribers bool
}

func newLocalTwitch(t *testing.T, media string) *localTwitch {
	t.Helper()
	site := &localTwitch{media: media}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /gql", site.serveQuestions)
	mux.HandleFunc("GET /usher/api/channel/hls/{name}", site.serveChannel)
	mux.HandleFunc("GET /usher/vod/{name}", site.serveVideo)
	mux.HandleFunc("GET /live/{stream}/{name}", site.serveLive)
	mux.HandleFunc("GET /cf/{folder}/chunked/{name}", site.serveStored)
	site.Server = httptest.NewServer(mux)
	t.Cleanup(site.Close)
	return site
}

// runner is the real yt-dlp with its Twitch part pointed at the site. If the
// plugin did not load, every request to the real site would end at a proxy that
// does not exist.
func (s *localTwitch) runner(t *testing.T) *Runner {
	t.Helper()
	plugins := t.TempDir()
	if err := os.CopyFS(plugins, twitchPlugins); err != nil {
		t.Fatal(err)
	}
	return realRunner(t, Options{
		FFmpegBinary: os.Getenv("YT2AORG_FFMPEG"),
		ExtraArgs:    []string{"--plugin-dirs", filepath.Join(plugins, "testdata", "twitch_plugins")},
		Env:          []string{"YT2AORG_LOCAL_TWITCH=" + s.URL, "https_proxy=http://127.0.0.1:9", "HTTPS_PROXY=http://127.0.0.1:9"},
	})
}

func (s *localTwitch) asked(prefix string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(slices.DeleteFunc(slices.Clone(s.log), func(entry string) bool { return !strings.HasPrefix(entry, prefix) }))
}

// head is the number of segments that exist now.
func (s *localStream) head() int {
	if s.waiting {
		return s.backlog
	}
	return min(s.total, s.backlog+int(time.Since(s.clock).Seconds())/siteFragment)
}

func (s *localStream) live() bool { return s.head() < s.total }

// offline reports that the channel has lost its connection.
func (s *localStream) offline() bool { return s.head() >= s.away && s.head() < s.back }

// listed are the segments that the playlist shows: the last ones, but none from
// before an interruption.
func (s *localStream) listed() (first, end int) {
	localWindow := cmp.Or(s.window, localWindow)
	switch head := s.head(); {
	case s.offline():
		return max(s.away-localWindow, 0), s.away
	case s.back > 0 && head >= s.back:
		return max(head-localWindow, s.back), head
	default:
		return max(head-localWindow, 0), head
	}
}

// now returns the running stream; the next one begins when it is over. The lock
// is held.
func (s *localTwitch) now() *localStream {
	for s.stream != nil && !s.stream.live() {
		if s.stream = s.stream.next; s.stream != nil {
			s.stream.clock = time.Now()
		}
	}
	return s.stream
}

func (v *localVideo) folder() string {
	name := fmt.Sprintf("%s_%s_%d", localLogin, v.streamID, v.started.Unix())
	return fmt.Sprintf("%x", sha1.Sum([]byte(name)))[:20] + "_" + name //nolint:gosec // G401: a name
}

func (v *localVideo) seconds() int {
	if v.stream != nil {
		return v.stream.head() * siteFragment
	}
	return v.length
}

type object = map[string]any

func (v *localVideo) describe() object {
	picture := "https://static-cdn.jtvnw.net/cf_vods/d3stzm2eumvgb4/" + v.folder() + "//thumb/thumb0-320x180.jpg"
	if !v.picture {
		picture = "https://vod-secure.twitch.tv/_404/404_processing_320x180.png"
	}
	return object{
		"__typename": "Video", "id": v.id, "title": "Invented title " + v.id, "description": nil, "lengthSeconds": v.seconds(),
		"previewThumbnailURL": picture, "owner": object{"displayName": "Example_Streamer", "login": localLogin},
		"publishedAt": v.started.Add(7 * time.Second).UTC().Format(time.RFC3339), "viewCount": 7, "broadcastType": "ARCHIVE",
		"game": object{"displayName": "Just Chatting"},
	}
}

func (s *localTwitch) serveQuestions(w http.ResponseWriter, r *http.Request) {
	var body json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var several []struct {
		Name      string         `json:"operationName"`
		Variables map[string]any `json:"variables"`
	}
	if json.Unmarshal(body, &several) != nil {
		kind := "videoPlaybackAccessToken"
		if strings.Contains(string(body), "streamPlaybackAccessToken") {
			kind = "streamPlaybackAccessToken"
		}
		_ = json.NewEncoder(w).Encode(object{"data": object{kind: object{"value": "{}", "signature": "x"}}})
		return
	}
	answers := make([]object, len(several))
	for i, question := range several {
		s.log = append(s.log, "gql "+question.Name)
		answers[i] = object{"data": s.answer(question.Name, question.Variables)}
	}
	_ = json.NewEncoder(w).Encode(answers)
}

func (s *localTwitch) video(id any) *localVideo {
	for _, video := range s.videos {
		if video.id == id {
			return video
		}
	}
	return nil
}

func (s *localTwitch) answer(name string, variables map[string]any) object {
	switch name {
	case "VideoMetadata":
		if video := s.video(variables["videoID"]); video != nil {
			return object{"video": video.describe()}
		}
		return object{"video": nil}
	case "VideoPlayer_ChapterSelectButtonVideo":
		if s.video(variables["videoID"]) == nil {
			return object{"video": nil}
		}
		return object{"video": object{"moments": object{"edges": []object{
			{"node": object{"positionMilliseconds": 0, "durationMilliseconds": 20000, "description": "Just Chatting"}},
			{"node": object{"positionMilliseconds": 20000, "durationMilliseconds": 40000, "description": "Art"}},
		}}}}
	case "VideoPlayer_VODSeekbarPreviewVideo":
		return object{"video": nil}
	case "ShareClipRenderStatus":
		return object{"clip": object{
			"id": "3207364882", "title": "A clip", "durationSeconds": 30, "createdAt": "2026-12-16T18:55:20Z",
			"broadcaster": object{"id": "9", "displayName": "Example_Streamer"}, "curator": object{"id": "8", "displayName": "Cutter"},
			"playbackAccessToken": object{"signature": "s", "value": "v"},
			"assets":              []object{{"aspectRatio": 1.77, "videoQualities": []object{{"sourceURL": s.URL + "/clip.mp4", "quality": "1080", "frameRate": 60}}}},
		}}
	case "StreamMetadata":
		if variables["channelLogin"] != localLogin {
			return object{"user": nil}
		}
		stream := s.now()
		if stream == nil || stream.offline() {
			return object{"user": object{"stream": nil}}
		}
		return object{"user": object{"stream": object{
			"id": stream.id, "type": stream.kind, "createdAt": stream.started.UTC().Format(time.RFC3339), "viewers": 3,
		}}}
	case "ComscoreStreamingQuery":
		return object{"user": object{"displayName": "Example_Streamer", "broadcastSettings": object{"title": "What the stream is called"}}}
	case "VideoPreviewOverlay":
		return object{"user": object{"stream": object{"previewImageURL": "https://static-cdn.jtvnw.net/previews-ttv/live_user_x-320x180.jpg"}}}
	}
	return s.list(name, variables)
}

// list answers the questions for the videos, clips and collections of the channel.
func (s *localTwitch) list(name string, variables map[string]any) object {
	edges := func(kind string, nodes ...object) object {
		list := make([]object, len(nodes))
		for i, node := range nodes {
			list[i] = object{"__typename": kind, "cursor": fmt.Sprint("c", i), "node": node}
		}
		if variables["cursor"] != nil {
			list = []object{}
		}
		return object{"edges": list}
	}
	switch name {
	case "FilterableVideoTower_Videos":
		if variables["channelOwnerLogin"] != localLogin {
			return object{"user": object{"id": "", "videos": nil}}
		}
		nodes := make([]object, len(s.videos))
		for i, video := range s.videos {
			nodes[i] = video.describe()
		}
		return object{"user": object{"id": "1", "videos": edges("VideoEdge", nodes...)}}
	case "ClipsCards__User":
		return object{"user": object{"id": "1", "clips": edges("ClipEdge", object{
			"__typename": "Clip", "id": "3207364882", "url": "https://clips.twitch.tv/BraveKudu-TiZ_-ix", "title": "A clip",
			"durationSeconds": 30, "createdAt": "2026-12-16T18:55:20Z",
		})}}
	case "ChannelCollectionsContent":
		return object{"user": object{"id": "1", "collections": edges("CollectionsItemEdge",
			object{"__typename": "Collection", "id": "o9zZer3IQBhTJw", "title": "Coll"})}}
	case "CollectionSideBar":
		return object{"collection": object{"title": "Coll", "items": object{"edges": []object{{"node": s.videos[len(s.videos)-1].describe()}}}}}
	}
	return object{}
}

func master(address string) string {
	return "#EXTM3U\n" +
		"#EXT-X-MEDIA:TYPE=VIDEO,GROUP-ID=\"chunked\",NAME=\"1080p60\",AUTOSELECT=YES,DEFAULT=YES\n" +
		"#EXT-X-STREAM-INF:BANDWIDTH=7625450,RESOLUTION=160x90,CODECS=\"avc1.4D402A,mp4a.40.2\",VIDEO=\"chunked\",FRAME-RATE=25.000\n" +
		address + "\n"
}

func (s *localTwitch) serveChannel(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stream := s.now()
	if stream == nil || r.PathValue("name") != localLogin+".m3u8" {
		http.NotFound(w, r)
		return
	}
	fmt.Fprint(w, master(s.URL+"/live/"+stream.id+"/index.m3u8"))
}

func (s *localTwitch) serveVideo(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	video := s.video(strings.TrimSuffix(r.PathValue("name"), ".m3u8"))
	switch {
	case video == nil:
		http.NotFound(w, r)
	case video.subscribers:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `[{"error":"Manifest is restricted","error_code":"vod_manifest_restricted"}]`)
	default:
		fmt.Fprint(w, master(s.URL+"/cf/"+video.folder()+"/chunked/index-dvr.m3u8"))
	}
}

// liveWindow of Twitch: only the last segments are in the list.
const localWindow = 6

func (s *localTwitch) serveLive(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("stream"), r.PathValue("name")
	s.mu.Lock()
	s.log = append(s.log, "live "+id+"/"+name)
	stream := s.stream
	if stream != nil && stream.waiting && name == "index.m3u8" && stream.id == id {
		stream.waiting, stream.clock = false, time.Now()
	}
	s.mu.Unlock()
	switch {
	case name != "index.m3u8":
		s.serveSegment(w, r, name)
	case stream == nil || stream.id != id:
		http.NotFound(w, r)
	default:
		first, head := stream.listed()
		fmt.Fprintf(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:3\n#EXT-X-MEDIA-SEQUENCE:%d\n", first)
		if stream.odd != "" {
			fmt.Fprintln(w, stream.odd)
		}
		stream.writeSegments(w, first, head)
		if !stream.live() || stream.offline() {
			fmt.Fprint(w, "#EXT-X-ENDLIST\n")
		}
	}
}

// writeSegments marks advertising in the way that other programs look for.
func (s *localStream) writeSegments(w io.Writer, first, head int) {
	at := func(number int) string {
		return s.started.Add(time.Duration(number*siteFragment) * time.Second).UTC().Format("2006-01-02T15:04:05.000Z")
	}
	for number := range s.total {
		if s.ads[number] && !s.ads[number-1] {
			length := 0
			for s.ads[number+length/siteFragment] {
				length += siteFragment
			}
			fmt.Fprintf(w, "#EXT-X-DATERANGE:ID=\"stitched-ad-%d\",CLASS=\"twitch-stitched-ad\",START-DATE=%q,DURATION=%d.000,X-TV-TWITCH-AD-URL=\"https://ads.invalid/?a=1,b=2\"\n",
				number, at(number), length)
		}
	}
	for number := first; number < head; number++ {
		if s.ads[number] != s.ads[number-1] {
			fmt.Fprintln(w, "#EXT-X-DISCONTINUITY")
		}
		name := fmt.Sprintf("%d.ts", number)
		if s.ads[number] {
			name = "ad" + name
		} else if s.newClock > 0 && number >= s.newClock {
			name = "again" + name
		}
		fmt.Fprintf(w, "#EXT-X-PROGRAM-DATE-TIME:%s\n#EXTINF:2.000,live\n%s\n", at(number), name)
	}
}

func (s *localTwitch) serveSegment(w http.ResponseWriter, r *http.Request, name string) {
	http.ServeFile(w, r, filepath.Join(s.media, cmp.Or(s.folder, "hls"), "live"+filepath.Base(name)))
}

func (s *localTwitch) serveStored(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	s.mu.Lock()
	s.log = append(s.log, "stored "+name)
	at := slices.IndexFunc(s.videos, func(video *localVideo) bool { return video.folder() == r.PathValue("folder") })
	s.mu.Unlock()
	switch {
	case at < 0:
		http.NotFound(w, r)
	case name != "index-dvr.m3u8":
		s.serveSegment(w, r, name)
	default:
		video := s.videos[at]
		kind := "EVENT"
		if video.stream == nil {
			kind = "VOD"
		}
		fmt.Fprintf(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:3\n#EXT-X-PLAYLIST-TYPE:%s\n#EXT-X-MEDIA-SEQUENCE:0\n", kind)
		for number := range video.seconds() / siteFragment {
			fmt.Fprintf(w, "#EXTINF:2.000,\n%d.ts\n", number)
		}
		if video.stream == nil || !video.stream.live() {
			fmt.Fprint(w, "#EXT-X-ENDLIST\n")
		}
	}
}
