package links

import (
	"errors"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	vid       = "jNQXAC9IVRw"
	watchURL  = "https://www.youtube.com/watch?v=" + vid
	listID    = "PLBCF2DAC6FFB574DE"
	listURL   = "https://www.youtube.com/playlist?list=" + listID
	channelID = "UC4QobU6STFB0P71PMvOGN5A"
)

type parseCase struct {
	name string
	in   string
	want Target
}

func runParseCases(t *testing.T, tests []parseCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.in)
			if err != nil {
				t.Fatalf("Parse(%q) error: %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("Parse(%q)\n got  %+v\n want %+v", tt.in, got, tt.want)
			}
		})
	}
}

func video(id string) Target {
	return Target{Kind: KindVideo, VideoID: id, Canonical: "https://www.youtube.com/watch?v=" + id}
}

func videoAt(start int) Target {
	t := video(vid)
	t.StartSeconds = start
	return t
}

func videoInList(id, list string) Target {
	t := video(id)
	t.PlaylistID = list
	return t
}

func TestParseVideo(t *testing.T) {
	runParseCases(t, []parseCase{
		{"watch", watchURL, video(vid)},
		{"watch without www", "https://youtube.com/watch?v=" + vid, video(vid)},
		{"watch http", "http://www.youtube.com/watch?v=" + vid, video(vid)},
		{"mobile", "https://m.youtube.com/watch?v=" + vid, video(vid)},
		{"music", "https://music.youtube.com/watch?v=" + vid, video(vid)},
		{"no scheme", "youtube.com/watch?v=" + vid, video(vid)},
		{"no scheme www", "www.youtube.com/watch?v=" + vid, video(vid)},
		{"protocol relative", "//www.youtube.com/watch?v=" + vid, video(vid)},
		{"uppercase host and scheme", "HTTPS://WWW.YOUTUBE.COM/watch?v=" + vid, video(vid)},
		{"host with port", "https://www.youtube.com:443/watch?v=" + vid, video(vid)},
		{"host with trailing dot", "https://www.youtube.com./watch?v=" + vid, video(vid)},
		{"surrounding spaces", "  " + watchURL + "\n", video(vid)},
		{"tracking params", watchURL + "&feature=share&si=abc123&pp=ygUF", video(vid)},
		{"v not first", "https://www.youtube.com/watch?app=desktop&v=" + vid, video(vid)},
		{"trailing slash on watch", "https://www.youtube.com/watch/?v=" + vid, video(vid)},
		{"with list", watchURL + "&list=" + listID + "&index=3", videoInList(vid, listID)},
		{"youtu.be", "https://youtu.be/" + vid, video(vid)},
		{"youtu.be www", "https://www.youtu.be/" + vid, video(vid)},
		{"youtu.be no scheme", "youtu.be/" + vid, video(vid)},
		{"youtu.be si", "https://youtu.be/" + vid + "?si=AbCdEf", video(vid)},
		{"youtu.be trailing slash", "https://youtu.be/" + vid + "/", video(vid)},
		{"youtu.be list", "https://youtu.be/" + vid + "?list=" + listID, videoInList(vid, listID)},
		{"youtu.be t", "https://youtu.be/" + vid + "?t=90", videoAt(90)},
		{"shorts", "https://www.youtube.com/shorts/" + vid, video(vid)},
		{"shorts feature", "https://youtube.com/shorts/" + vid + "?feature=share", video(vid)},
		{"shorts trailing slash", "https://www.youtube.com/shorts/" + vid + "/", video(vid)},
		{"live", "https://www.youtube.com/live/" + vid + "?si=x", video(vid)},
		{"embed", "https://www.youtube.com/embed/" + vid, video(vid)},
		{"embed start", "https://www.youtube.com/embed/" + vid + "?start=30", videoAt(30)},
		{"nocookie embed", "https://www.youtube-nocookie.com/embed/" + vid, video(vid)},
		{"nocookie embed no www", "youtube-nocookie.com/embed/" + vid + "?rel=0", video(vid)},
		{"v", "https://www.youtube.com/v/" + vid + "?version=3", video(vid)},
		{"e", "https://www.youtube.com/e/" + vid, video(vid)},
		{"v legacy ampersand params", "https://www.youtube.com/v/" + vid + "&hl=en_US&fs=1", video(vid)},
		{"e legacy ampersand start", "https://www.youtube.com/e/" + vid + "&start=30", videoAt(30)},
		{"v legacy params query wins", "https://www.youtube.com/v/" + vid + "&start=30?start=42", videoAt(42)},
		{"embed legacy ampersand params", "https://www.youtube.com/embed/" + vid + "&rel=0", video(vid)},
		{"t seconds", watchURL + "&t=90", videoAt(90)},
		{"t with s", watchURL + "&t=90s", videoAt(90)},
		{"t hms", watchURL + "&t=1h2m3s", videoAt(3723)},
		{"t fragment", watchURL + "#t=1m30s", videoAt(90)},
		{"t fragment among others", watchURL + "#foo=1&t=15", videoAt(15)},
		{"start param", watchURL + "&start=42", videoAt(42)},
		{"bad t ignored", watchURL + "&t=soon", video(vid)},
		{"bare id", vid, video(vid)},
		{"bare id with dash and underscore", "a-B_c9D0eF1", video("a-B_c9D0eF1")},
		{
			"attribution link",
			"https://www.youtube.com/attribution_link?a=x&u=%2Fwatch%3Fv%3D" + vid + "%26feature%3Dshare",
			video(vid),
		},
	})
}

func TestParseVideoErrors(t *testing.T) {
	tests := []string{
		"",
		"   ",
		"https://www.youtube.com/watch",
		"https://www.youtube.com/watch?v=short",
		"https://www.youtube.com/watch?v=" + vid + "x",
		"https://www.youtube.com/watch?v=jNQXAC9IVR!",
		"https://youtu.be/",
		"https://youtu.be/short",
		"https://youtu.be/" + vid + "/extra",
		"https://www.youtube.com/shorts/",
		"https://www.youtube.com/shorts/short",
		"https://www.youtube.com/embed/" + vid + "/extra",
		"https://www.youtube.com/shorts/" + vid + "&feature=share",
		"https://www.youtube.com/v/short&hl=en_US",
		"https://www.youtube.com/v/" + vid + "x&hl=en_US",
		"https://www.youtube.com/attribution_link",
		"https://www.youtube.com/attribution_link?u=%2Fattribution_link%3Fu%3D%252Fwatch",
		"https://www.youtube.com/attribution_link?u=https%3A%2F%2Fevil.example%2Fwatch%3Fv%3D" + vid,
	}
	for _, in := range tests {
		t.Run(in, func(t *testing.T) {
			got, err := Parse(in)
			if !errors.Is(err, domain.ErrUnsupportedURL) {
				t.Fatalf("Parse(%q) = %+v, %v; want ErrUnsupportedURL", in, got, err)
			}
		})
	}
}
