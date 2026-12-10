package ytdlp

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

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
			want: []string{"--ignore-config", "--no-colors", "--flat-playlist", "-J", "--no-warnings", "--", "https://www.youtube.com/@jawed"},
		},
		{
			name:  "cookies proxy and extra args",
			opts:  domain.FetchOptions{CookiesFile: "/c/cookies.txt", Proxy: "socks5://u:p@h:1"},
			extra: []string{"--js-runtimes", "deno"},
			want: []string{"--ignore-config", "--no-colors", "--flat-playlist", "-J", "--no-warnings",
				"--cookies", "/c/cookies.txt", "--config-locations", "<cfg>", "--js-runtimes", "deno",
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
	want := []ports.Entry{{ID: "jNQXAC9IVRw", Extractor: "youtube", URL: "https://www.youtube.com/watch?v=jNQXAC9IVRw", Title: "Me at the zoo"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Entries = %+v, want %+v", got, want)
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
		{ID: "v1", Extractor: "twitchvod", URL: "https://www.twitch.tv/videos/1"},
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
		domain.FetchOptions{CookiesFile: "c.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != "jNQXAC9IVRw" || info.Extractor != "youtube" || len(info.Raw) == 0 {
		t.Errorf("info = %+v", info)
	}
	want := []string{"--ignore-config", "--no-colors", "-J", "--no-playlist", "--no-warnings",
		"--cookies", "c.txt", "--js-runtimes", "deno", "--", "https://www.youtube.com/watch?v=jNQXAC9IVRw"}
	if got := f.calls(); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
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
