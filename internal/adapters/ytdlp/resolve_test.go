package ytdlp

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name) //nolint:gosec // fixed test file
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestEntriesArguments(t *testing.T) {
	tests := []struct {
		name  string
		opts  domain.FetchOptions
		extra []string
		want  []string
	}{
		{
			name: "plain",
			want: []string{"--ignore-config", "--no-colors", "--encoding", "utf-8", "--flat-playlist", "-J", "--no-warnings", "--", "https://www.youtube.com/@jawed"},
		},
		{
			name:  "cookies proxy and extra args",
			opts:  domain.FetchOptions{CookiesFile: writeCookies(t), Proxy: "socks5://u:p@h:1"},
			extra: []string{"--js-runtimes", "deno"},
			want: []string{"--ignore-config", "--no-colors", "--encoding", "utf-8", "--flat-playlist", "-J", "--no-warnings",
				"--cookies", "<cookies>", "--config-locations", "<cfg>", "--js-runtimes", "deno",
				"--", "https://www.youtube.com/@jawed"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: `{"_type":"playlist","entries":[]}`}},
				Options{ExtraArgs: tt.extra})
			if _, err := r.Entries(context.Background(), "https://www.youtube.com/@jawed", tt.opts); err != nil {
				t.Fatal(err)
			}
			if got := f.calls(); len(got) != 1 || !reflect.DeepEqual(withCfgPlaceholder(got[0]), tt.want) {
				t.Errorf("args = %q\nwant   %q", got, tt.want)
			}
		})
	}
}

func TestEntriesRealChannelListing(t *testing.T) {
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stdout: readTestdata(t, "channel-videos.flat.json")}}, Options{})
	got, err := r.Entries(context.Background(), "https://www.youtube.com/@jawed", domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []ports.Entry{{
		ID: "jNQXAC9IVRw", Extractor: "youtube", URL: "https://www.youtube.com/watch?v=jNQXAC9IVRw", Title: "Me at the zoo",
		Duration: 19 * time.Second,
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Entries = %+v, want %+v", got, want)
	}
}

// A listing is worth more than the length of one of its videos.
func TestEntriesTolerateStrangeLengths(t *testing.T) {
	lengths := map[string]time.Duration{`90.5`: 90*time.Second + 500*time.Millisecond, `null`: 0, `"1:30"`: 0, `-1`: 0, `1e300`: 0, `{}`: 0}
	var listed []string
	var want []time.Duration
	for raw, length := range lengths {
		listed = append(listed, `{"_type":"url","id":"v`+strconv.Itoa(len(listed))+`","url":"https://videos.example/`+strconv.Itoa(len(listed))+`","duration":`+raw+`}`)
		want = append(want, length)
	}
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stdout: `{"_type":"playlist","entries":[` + strings.Join(listed, ",") + `]}`}}, Options{})
	got, err := r.Entries(context.Background(), "https://videos.example/list", domain.FetchOptions{})
	if err != nil || len(got) != len(want) {
		t.Fatalf("Entries = %+v, %v", got, err)
	}
	for i, entry := range got {
		if entry.Duration != want[i] {
			t.Errorf("length of %s = %s, want %s", listed[i], entry.Duration, want[i])
		}
	}
}

func video(id string) string {
	return `{"_type":"url","ie_key":"Youtube","id":"` + id + `","url":"https://www.youtube.com/watch?v=` + id + `","title":"T ` + id + `"}`
}

func entry(id string) ports.Entry {
	return ports.Entry{ID: id, Extractor: "youtube", URL: "https://www.youtube.com/watch?v=" + id, Title: "T " + id}
}

func TestEntriesNestedAndRecursive(t *testing.T) {
	const (
		root = "https://www.youtube.com/@x/playlists"
		pl1  = "https://www.youtube.com/playlist?list=PL1"
		pl2  = "https://www.youtube.com/playlist?list=PL2"
	)
	cfg := fakeConfig{ByURL: map[string]fakeResponse{
		root: {Stdout: `{"_type":"playlist","extractor":"youtube:tab","entries":[
			{"_type":"url","ie_key":"YoutubeTab","id":"PL1","url":"` + pl1 + `"},
			{"_type":"playlist","id":"inline","entries":[` + video("aaaaaaaaaaa") + `,null,{"_type":"url","ie_key":"Youtube"}]},
			{"_type":"url","ie_key":"YoutubeTab","id":"PL2","url":"` + pl2 + `"},
			{"_type":"url","ie_key":"YoutubeTab","id":"PL1","url":"` + pl1 + `"}
		]}`},
		pl1: {Stdout: `{"_type":"playlist","entries":[` + video("bbbbbbbbbbb") + `,` + video("aaaaaaaaaaa") + `]}`},
		pl2: {Stdout: `{"_type":"playlist","entries":[{"_type":"url","url":"https://www.youtube.com/playlist?list=PL3","ie_key":"YoutubePlaylist"},` + video("ccccccccccc") + `]}`},
		"https://www.youtube.com/playlist?list=PL3": {Stdout: `{"_type":"playlist","entries":[` + video("ddddddddddd") + `]}`},
	}}
	r, f := newFake(t, cfg, Options{})
	got, err := r.Entries(context.Background(), root, domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []ports.Entry{entry("bbbbbbbbbbb"), entry("aaaaaaaaaaa"), entry("ddddddddddd"), entry("ccccccccccc")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Entries =\n%+v\nwant\n%+v", got, want)
	}
	if n := len(f.calls()); n != 4 {
		t.Errorf("yt-dlp calls = %d, want 4 (each playlist once)", n)
	}
}

func TestEntriesTooDeep(t *testing.T) {
	// Every playlist links to the next one: nesting must stop.
	cfg := fakeConfig{Default: fakeResponse{Stdout: `{"_type":"playlist","entries":[{"_type":"url","ie_key":"YoutubeTab","url":"next"}]}`}}
	cfg.ByURL = map[string]fakeResponse{}
	for i, u := range []string{"u0", "u1", "u2", "u3", "u4"} {
		next := []string{"u1", "u2", "u3", "u4", "u5"}[i]
		cfg.ByURL[u] = fakeResponse{Stdout: `{"_type":"playlist","entries":[{"_type":"url","ie_key":"YoutubeTab","url":"` + next + `"}]}`}
	}
	r, _ := newFake(t, cfg, Options{})
	_, err := r.Entries(context.Background(), "u0", domain.FetchOptions{})
	if !errors.Is(err, domain.ErrUnsupportedURL) || !strings.Contains(err.Error(), "nested") {
		t.Fatalf("err = %v, want nesting error", err)
	}
}

func TestEntriesSingleVideo(t *testing.T) {
	info := `{"id":"jNQXAC9IVRw","extractor":"youtube","webpage_url":"https://www.youtube.com/watch?v=jNQXAC9IVRw","title":"Me at the zoo","_type":"video","formats":[]}`
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stdout: info}}, Options{})
	got, err := r.Entries(context.Background(), "https://youtu.be/jNQXAC9IVRw", domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// The page was read, so nobody has to read it again.
	if len(got) != 1 || got[0].Info == nil || string(got[0].Info.Raw) != info || got[0].Info.Title != "Me at the zoo" {
		t.Fatalf("Entries = %+v, want the metadata too", got)
	}
	got[0].Info = nil
	want := []ports.Entry{{ID: "jNQXAC9IVRw", Extractor: "youtube", URL: "https://www.youtube.com/watch?v=jNQXAC9IVRw", Title: "Me at the zoo"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Entries = %+v, want %+v", got, want)
	}
}

func TestEntriesOtherSiteFallbacks(t *testing.T) {
	listing := `{"_type":"playlist","extractor":"twitch:videos","entries":[
		{"_type":"url_transparent","ie_key":"TwitchVod","id":"v1","original_url":"https://www.twitch.tv/videos/1"},
		{"_type":"url","id":"x9","url":"https://vimeo.com/9","extractor":"vimeo"},
		{"_type":"video","id":"v3","url":"https://www.twitch.tv/videos/3","extractor":"twitch:vod"},
		{"_type":"playlist","id":"sub","url":"https://www.twitch.tv/x/collections"}
	]}`
	cfg := fakeConfig{Default: fakeResponse{Stdout: listing}, ByURL: map[string]fakeResponse{
		"https://www.twitch.tv/x/collections": {Stdout: `{"_type":"playlist","entries":[{"_type":"url","id":"v1","ie_key":"TwitchVod","url":"https://www.twitch.tv/videos/1"}]}`},
	}}
	r, _ := newFake(t, cfg, Options{})
	got, err := r.Entries(context.Background(), "https://www.twitch.tv/x/videos", domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []ports.Entry{
		{ID: "v1", Extractor: "twitch:vod", URL: "https://www.twitch.tv/videos/1"},
		{ID: "x9", Extractor: "vimeo", URL: "https://vimeo.com/9"},
		{ID: "v3", Extractor: "twitch:vod", URL: "https://www.twitch.tv/videos/3"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Entries = %+v, want %+v", got, want)
	}
}

func TestEntriesErrors(t *testing.T) {
	tests := []struct {
		name string
		resp fakeResponse
		want error
	}{
		{"bot check", fakeResponse{Stderr: "ERROR: [youtube:tab] x: Sign in to confirm you're not a bot", Exit: 1}, domain.ErrBotCheck},
		{"bad json", fakeResponse{Stdout: "not json"}, domain.ErrInvalidInfo},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := newFake(t, fakeConfig{Default: tt.resp}, Options{})
			_, err := r.Entries(context.Background(), "u", domain.FetchOptions{})
			if !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestEntriesNestedError(t *testing.T) {
	cfg := fakeConfig{ByURL: map[string]fakeResponse{
		"root": {Stdout: `{"_type":"playlist","entries":[{"_type":"url","ie_key":"YoutubeTab","url":"pl"}]}`},
		"pl":   {Stderr: "ERROR: [youtube:tab] pl: The playlist does not exist", Exit: 1},
	}}
	r, _ := newFake(t, cfg, Options{})
	if _, err := r.Entries(context.Background(), "root", domain.FetchOptions{}); err == nil {
		t.Fatal("want error from nested playlist")
	}
}

func TestProbeArguments(t *testing.T) {
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: readTestdata(t, "jNQXAC9IVRw.info.json")}},
		Options{ExtraArgs: []string{"--js-runtimes", "deno"}})
	info, err := r.Probe(context.Background(), "https://www.youtube.com/watch?v=jNQXAC9IVRw",
		domain.FetchOptions{CookiesFile: writeCookies(t)})
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != "jNQXAC9IVRw" || info.Extractor != "youtube" || len(info.Raw) == 0 {
		t.Errorf("info = %+v", info)
	}
	want := []string{"--ignore-config", "--no-colors", "--encoding", "utf-8", "-J", "--no-playlist", "--no-warnings",
		"--cookies", "<cookies>", "--js-runtimes", "deno", "--", "https://www.youtube.com/watch?v=jNQXAC9IVRw"}
	if got := f.calls(); len(got) != 1 || !reflect.DeepEqual(withCfgPlaceholder(got[0]), want) {
		t.Errorf("args = %q\nwant   %q", got, want)
	}
}

func TestProbeErrors(t *testing.T) {
	tests := []struct {
		name string
		resp fakeResponse
		want error
	}{
		{"age gate", fakeResponse{Stderr: "ERROR: [youtube] x: Sign in to confirm your age. This video may be inappropriate for some users.", Exit: 1}, domain.ErrAgeRestricted},
		{"invalid info", fakeResponse{Stdout: `{"id":"x"}`}, domain.ErrInvalidInfo},
		{"playlist", fakeResponse{Stdout: `{"_type":"playlist","id":"PL","extractor":"youtube:tab","webpage_url":"u","entries":[]}`}, domain.ErrUnsupportedURL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := newFake(t, fakeConfig{Default: tt.resp}, Options{})
			_, err := r.Probe(context.Background(), "u", domain.FetchOptions{})
			if !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestEntriesMissingSection(t *testing.T) {
	missing := fakeResponse{Stderr: "ERROR: [youtube:tab] @chan: This channel does not have a shorts tab\n", Exit: 1}
	cfg := fakeConfig{ByURL: map[string]fakeResponse{
		"shorts": missing,
		"root": {Stdout: `{"_type":"playlist","entries":[` + video("aaaaaaaaaaa") + `,
			{"_type":"url","ie_key":"YoutubeTab","url":"shorts"},` + video("bbbbbbbbbbb") + `]}`},
	}}
	r, _ := newFake(t, cfg, Options{})
	if got, err := r.Entries(t.Context(), "shorts", domain.FetchOptions{}); !errors.Is(err, domain.ErrSectionMissing) || got != nil {
		t.Errorf("Entries = %+v, %v; want ErrSectionMissing", got, err)
	}
	// Below another listing, the videos around the missing section count.
	got, err := r.Entries(t.Context(), "root", domain.FetchOptions{})
	if want := []ports.Entry{entry("aaaaaaaaaaa"), entry("bbbbbbbbbbb")}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Entries = %+v, %v; want %+v", got, err, want)
	}
}

func TestEntriesWithoutID(t *testing.T) {
	listing := `{"_type":"playlist","entries":[
		{"_type":"url","ie_key":"Niconico","url":"https://www.nicovideo.jp/watch/so123"},
		{"_type":"url","ie_key":"Niconico","url":"https://www.nicovideo.jp/watch/so456","title":"Two"},
		{"_type":"url","ie_key":"Niconico","url":"https://www.nicovideo.jp/watch/so123"},
		{"_type":"url_transparent","url":"https://a.example/1/index.html"},
		{"_type":"url_transparent","url":"https://a.example/2/index.html"}
	]}`
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stdout: listing}}, Options{})
	first, err := r.Entries(t.Context(), "u", domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var urls []string
	ids := map[string]bool{}
	for _, e := range first {
		urls = append(urls, e.URL)
		ids[e.Extractor+e.ID] = true
		if e.ID == "" {
			t.Errorf("entry %+v has no ID", e)
		}
	}
	want := []string{"https://www.nicovideo.jp/watch/so123", "https://www.nicovideo.jp/watch/so456",
		"https://a.example/1/index.html", "https://a.example/2/index.html"}
	if !reflect.DeepEqual(urls, want) || len(ids) != len(want) {
		t.Errorf("URLs = %q with %d distinct IDs, want %q", urls, len(ids), want)
	}
	if again, err := r.Entries(t.Context(), "u", domain.FetchOptions{}); err != nil || !reflect.DeepEqual(again, first) {
		t.Errorf("second listing = %+v, %v; want the same IDs as %+v", again, err, first)
	}
}

// The generic extractors name a video after the file in its link, so only the
// link tells two of them apart.
func TestEntriesNamedAfterFiles(t *testing.T) {
	listing := `{"_type":"playlist","entries":[
		{"_type":"video","extractor":"generic","id":"video","webpage_url":"https://a.example/1/video.mp4"},
		{"_type":"video","extractor":"generic","id":"video","webpage_url":"https://a.example/2/video.mp4"},
		{"_type":"video","extractor":"generic","id":"video","webpage_url":"https://a.example/1/video.mp4"},
		{"_type":"url","ie_key":"HTML5MediaEmbed","id":"video","url":"https://a.example/3/video.mp4"},
		{"_type":"url","ie_key":"HTML5MediaEmbed","id":"video","url":"https://a.example/4/video.mp4"},
		{"_type":"video","extractor":"vimeo","id":"9","webpage_url":"https://vimeo.com/9"},
		{"_type":"video","extractor":"vimeo","id":"9","webpage_url":"https://vimeo.com/channels/x/9"}
	]}`
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stdout: listing}}, Options{})
	entries, err := r.Entries(t.Context(), "u", domain.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.URL)
	}
	want := []string{"https://a.example/1/video.mp4", "https://a.example/2/video.mp4",
		"https://a.example/3/video.mp4", "https://a.example/4/video.mp4", "https://vimeo.com/9"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("URLs = %q, want %q", got, want)
	}
}

func TestEntriesWithoutURL(t *testing.T) {
	var warnings []string
	opts := Options{OnWarning: func(s string) { warnings = append(warnings, s) }}
	cfg := fakeConfig{ByURL: map[string]fakeResponse{
		"some": {Stdout: `{"_type":"playlist","entries":[{"_type":"url","id":"x"},` + video("aaaaaaaaaaa") + `]}`},
		"none": {Stdout: `{"_type":"playlist","entries":[{"_type":"url","id":"x"},{"_type":"url","id":"y"}]}`},
	}}
	r, _ := newFake(t, cfg, opts)
	got, err := r.Entries(t.Context(), "some", domain.FetchOptions{})
	if err != nil || !reflect.DeepEqual(got, []ports.Entry{entry("aaaaaaaaaaa")}) {
		t.Errorf("Entries = %+v, %v", got, err)
	}
	if len(warnings) != 1 || !strings.HasSuffix(warnings[0], "without a link, which cannot be archived: 1") {
		t.Errorf("warnings = %q, want one about the entry without a link", warnings)
	}
	if got, err := r.Entries(t.Context(), "none", domain.FetchOptions{}); !errors.Is(err, domain.ErrInvalidInfo) {
		t.Errorf("Entries = %+v, %v; want ErrInvalidInfo", got, err)
	}
}

const upcomingInfo = `{"id":"x","extractor":"youtube","webpage_url":"https://www.youtube.com/watch?v=x",
	"live_status":"is_upcoming","release_timestamp":1798761600,"formats":[]}`

// upcomingFake answers the strict call with stderr and the call that ignores
// missing formats with again.
func upcomingFake(t *testing.T, stderr string, again fakeResponse) (*Runner, *fake) {
	t.Helper()
	return newFake(t, fakeConfig{
		Default:   fakeResponse{Stderr: stderr, Exit: 1},
		NoFormats: &again,
	}, Options{})
}

func TestUpcomingStream(t *testing.T) {
	for _, text := range []string{
		"This live event will begin in 3 days.",
		"Premieres in 10 hours",
		"Premiere will begin shortly",
		"This livestream has not yet started",
		"This event has not started yet",
		"This event will start at 2027-01-01",
	} {
		t.Run(text, func(t *testing.T) {
			r, f := upcomingFake(t, "ERROR: [youtube] x: "+text+"\n", fakeResponse{Stdout: upcomingInfo})
			info, err := r.Probe(t.Context(), videoURL, domain.FetchOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if info.LiveStatus != "is_upcoming" || info.ReleaseTimestamp != 1798761600 {
				t.Errorf("status %q, release %d", info.LiveStatus, info.ReleaseTimestamp)
			}
			if n := len(f.calls()); n != 2 {
				t.Errorf("yt-dlp calls = %d, want 2", n)
			}
			entries, err := r.Entries(t.Context(), videoURL, domain.FetchOptions{})
			if err != nil || len(entries) != 1 || entries[0].ID != "x" {
				t.Errorf("Entries = %+v, %v; want the stream", entries, err)
			}
		})
	}
}

// The lenient second call hides bot checks and access errors, so it must
// happen only for streams that have not begun, and must say so itself.
func TestUpcomingStreamKeepsRealErrors(t *testing.T) {
	public := fakeResponse{Stdout: `{"id":"x","extractor":"youtube","webpage_url":"u","live_status":"is_live","availability":"public","formats":[]}`}
	tests := []struct {
		name   string
		stderr string
		again  fakeResponse
		want   error
		calls  int
	}{
		{"bot check", "ERROR: [youtube] x: Sign in to confirm you’re not a bot.", public, domain.ErrBotCheck, 1},
		{"private", "ERROR: [youtube] x: Private video. Sign in if you've been granted access to this video.", public, domain.ErrUnavailable, 1},
		{"removed", "ERROR: [youtube] x: Video unavailable. This video has been removed by the uploader", public, domain.ErrUnavailable, 1},
		{"members only", "ERROR: [youtube] x: Join this channel to get access to members-only content like this video", public, domain.ErrMembersOnly, 1},
		{"age restricted", "ERROR: [youtube] x: Sign in to confirm your age. This video may be inappropriate for some users.", public, domain.ErrAgeRestricted, 1},
		{"began meanwhile without formats", "ERROR: [youtube] x: This live event will begin in a few moments.", public, domain.ErrUnavailable, 2},
		{"second call is blocked", "ERROR: [youtube] x: This live event will begin in 3 days.",
			fakeResponse{Stderr: "ERROR: [youtube] x: HTTP Error 429: Too Many Requests", Exit: 1}, domain.ErrBotCheck, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, f := upcomingFake(t, tt.stderr+"\n", tt.again)
			if info, err := r.Probe(t.Context(), videoURL, domain.FetchOptions{}); !errors.Is(err, tt.want) {
				t.Errorf("Probe = %+v, %v; want %v", info, err, tt.want)
			}
			if n := len(f.calls()); n != tt.calls {
				t.Errorf("yt-dlp calls = %d, want %d", n, tt.calls)
			}
		})
	}
}
