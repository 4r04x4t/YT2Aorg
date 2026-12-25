package ytdlp

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

var playlistBase = &url.URL{Scheme: "https", Host: "media.invalid", Path: "/v1/playlist/x.m3u8"}

// The forms of the marks are those that other programs look for. No real playlist
// with advertising has been seen yet.
func TestParsePlaylistFindsAdvertising(t *testing.T) {
	const at = "2026-12-23T15:39:%02d.%03dZ"
	date := func(second, milli int) string {
		return "#EXT-X-PROGRAM-DATE-TIME:" + fmt.Sprintf(at, second, milli) + "\n"
	}
	head := "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:6\n#EXT-X-MEDIA-SEQUENCE:1040\n#EXT-X-TWITCH-ELAPSED-SECS:2080.0\n"
	segments := func(titles ...string) string {
		var text strings.Builder
		text.WriteString(date(10, 0))
		for i, title := range titles {
			if title == "ad" {
				text.WriteString("#EXT-X-DISCONTINUITY\n")
				title = "live"
			}
			fmt.Fprintf(&text, "#EXTINF:2.000,%s\nseg%d.ts\n", title, i)
		}
		return text.String()
	}
	five := segments("live", "live", "live", "live", "live")
	for name, tc := range map[string]struct {
		text string
		ads  string // one letter per segment
	}{
		"none":              {head + five, "....."},
		"by its class":      {head + `#EXT-X-DATERANGE:ID="x",CLASS="twitch-stitched-ad",START-DATE="2026-12-23T15:39:12.000Z",DURATION=4.000,X-A="a,b=c"` + "\n" + five, ".AA.."},
		"by its ID":         {head + `#EXT-X-DATERANGE:ID="stitched-ad-17",START-DATE="2026-12-23T15:39:18Z",END-DATE="2026-12-23T15:39:30Z"` + "\n" + five, "....A"},
		"times are rounded": {head + `#EXT-X-DATERANGE:ID="stitched-ad-17",START-DATE="2026-12-23T15:39:12.040Z",DURATION=3.970` + "\n" + five, ".AA.."},
		"by the title":      {head + segments("live", "Amazon|123", "live"), ".A."},
		"by the title, without times": {
			head + "#EXTINF:2.000,Amazon\na.ts\n#EXTINF:2.0,live\nb.ts\n", "A.",
		},
		"two breaks": {head + `#EXT-X-DATERANGE:ID="stitched-ad-1",START-DATE="2026-12-23T15:39:10Z",DURATION=2` + "\n" +
			`#EXT-X-DATERANGE:ID="stitched-ad-2",START-DATE="2026-12-23T15:39:18Z",DURATION=2` + "\n" + five, "A...A"},
		"another range":  {head + `#EXT-X-DATERANGE:ID="playlist-session",CLASS="twitch-session",START-DATE="2026-12-23T15:39:00Z",END-ON-NEXT=YES` + "\n" + five, "....."},
		"a source range": {head + `#EXT-X-DATERANGE:ID="source-1",CLASS="twitch-stream-source",START-DATE="2026-12-23T15:39:00Z",DURATION=90.0` + "\n" + five, "....."},
	} {
		list, err := parsePlaylist(playlistBase, strings.ReplaceAll(tc.text, "\n", "\r\n"))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		ads := ""
		for i, segment := range list.segments {
			ads += map[bool]string{true: "A", false: "."}[segment.ad]
			if segment.number != 1040+i || segment.length != 2 || !strings.HasPrefix(segment.url, "https://media.invalid/v1/playlist/") {
				t.Errorf("%s: segment %+v", name, segment)
			}
		}
		if ads != tc.ads || list.ended {
			t.Errorf("%s: %s, want %s", name, ads, tc.ads)
		}
	}
	list, err := parsePlaylist(playlistBase, head+five+"#EXT-X-ENDLIST\n")
	if err != nil || !list.ended || !list.segments[2].date.Equal(time.Date(2026, 12, 23, 15, 39, 14, 0, time.UTC)) {
		t.Errorf("%+v %v", list, err)
	}
}

// Whatever is not understood goes through yt-dlp: guessing could leave out a part
// of the stream.
func TestParsePlaylistRefusesOtherForms(t *testing.T) {
	const segment = "#EXTINF:2.0,\na.ts\n"
	for name, text := range map[string]string{
		"a page":           "<html></html>",
		"nothing":          "",
		"list of formats":  "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\na.m3u8\n",
		"encrypted":        "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"k\"\n" + segment,
		"fragmented MP4":   "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:2.0,\na.mp4\n",
		"MP4":              "#EXTM3U\n#EXTINF:2.0,\na.mp4\n",
		"parts of a file":  "#EXTM3U\n#EXTINF:2.0,\n#EXT-X-BYTERANGE:5@0\na.ts\n",
		"a hole":           "#EXTM3U\n#EXTINF:2.0,\n#EXT-X-GAP\na.ts\n",
		"no length":        "#EXTM3U\na.ts\n",
		"odd length":       "#EXTM3U\n#EXTINF:x,\na.ts\n",
		"huge length":      "#EXTM3U\n#EXTINF:1e300,\na.ts\n",
		"odd number":       "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:x\n" + segment,
		"odd time":         "#EXTM3U\n#EXT-X-PROGRAM-DATE-TIME:yesterday\n" + segment,
		"a file":           "#EXTM3U\n#EXTINF:2.0,\nfile:///etc/passwd.ts\n",
		"ad without end":   "#EXTM3U\n#EXT-X-DATERANGE:ID=\"stitched-ad-1\",START-DATE=\"2026-12-23T15:39:12Z\"\n" + segment,
		"ad without start": "#EXTM3U\n#EXT-X-DATERANGE:ID=\"stitched-ad-1\",DURATION=5\n" + segment,
		"ad, no times":     "#EXTM3U\n#EXT-X-DATERANGE:ID=\"stitched-ad-1\",START-DATE=\"2026-12-23T15:39:12Z\",DURATION=5\n" + segment,
	} {
		if list, err := parsePlaylist(playlistBase, text); !errors.Is(err, errPlaylistForm) {
			t.Errorf("%s: %+v, %v", name, list, err)
		}
	}
	if _, err := parsePlaylist(playlistBase, "#EXTM3U\n#EXT-X-KEY:METHOD=NONE\n"+segment); err != nil {
		t.Errorf("not encrypted: %v", err)
	}
}

func TestAttributes(t *testing.T) {
	got := attributes(`ID="a,b=c",N=5, CLASS="x",LAST=y`)
	if want := map[string]string{"ID": "a,b=c", "N": "5", "CLASS": "x", "LAST": "y"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	for _, odd := range []string{"", "x", `A="unfinished`, "=", ",,,"} {
		_ = attributes(odd) // must end
	}
}

// transportStream makes a segment that begins at the given times, in seconds.
func transportStream(video, audio float64) []byte {
	packet := func(kind byte, at float64, padded bool) []byte {
		p := make([]byte, tsPacket)
		p[0], p[1], p[3] = 0x47, 0x40, 0x10
		header := p[4:]
		if padded {
			p[3], p[4] = 0x30, 20
			header = p[25:]
		}
		clock := uint64(math.Round(at * 90000))
		bits := func(shift, mask uint64) byte { return byte(clock >> shift & mask) } //nolint:gosec // G115: mask fits a byte
		copy(header, []byte{0, 0, 1, kind, 0, 0, 0x80, 0x80, 5,
			0x21 | bits(30, 7)<<1, bits(22, 0xff), 1 | bits(15, 0x7f)<<1, bits(7, 0xff), 1 | bits(0, 0x7f)<<1})
		return p
	}
	table := make([]byte, tsPacket) // tables come first
	table[0], table[1], table[3] = 0x47, 0x40, 0x10
	data := table
	if audio >= 0 {
		data = append(data, packet(0xC0, audio, false)...)
	}
	if video >= 0 {
		data = append(data, packet(0xE0, video, true)...)
	}
	return append(data, table...)
}

func TestFirstTime(t *testing.T) {
	for name, tc := range map[string]struct {
		data []byte
		want float64
		ok   bool
	}{
		"picture":         {transportStream(1234.5, 1234.4), 1234.5, true},
		"only sound":      {transportStream(-1, 77.25), 77.25, true},
		"beyond 32 bits":  {transportStream(90000, 90000), 90000, true},
		"at the very end": {transportStream(95443.7, 1), 95443.7, true},
		"no media":        {transportStream(-1, -1), 0, false},
		"no stream":       {[]byte("<html>"), 0, false},
		"nothing":         {nil, 0, false},
	} {
		got, ok := firstTime(tc.data)
		if ok != tc.ok || math.Abs(got-tc.want) > 0.001 {
			t.Errorf("%s: %v %v, want %v", name, got, ok, tc.want)
		}
	}
	if !isTransportStream(transportStream(1, 1)) || isTransportStream([]byte(strings.Repeat("<html>", 100))) || isTransportStream(nil) {
		t.Error("isTransportStream")
	}
	// A header that says its extra field is longer than the packet.
	broken := transportStream(5, 5)
	broken[2*tsPacket+4] = 255
	if got, ok := firstTime(broken); !ok || got != 5 {
		t.Errorf("broken packet: %v %v", got, ok)
	}
}

func TestFollows(t *testing.T) {
	for name, tc := range map[string]struct {
		end, time, skipped float64
		gap                float64
		same               bool
	}{
		"next segment":                     {100, 100, 0, 0, true},
		"rounded":                          {100, 100.04, 0, 0, true},
		"after an ad":                      {100, 130, 30, 30, true},
		"ad that hides a bit more":         {100, 134, 30, 34, true},
		"ad in a pause of the stream":      {100, 100, 30, 0, true},
		"the stream itself has a hiccup":   {100, 104, 0, 4, true},
		"new clock, later":                 {100, 5000, 0, 0, false},
		"new clock, from 0":                {5000, 0.5, 30, 0, false},
		"a little back":                    {100, 97, 0, 0, false},
		"the clock starts again":           {ptsWrap - 1, 1, 0, 2, true},
		"the clock starts again, in an ad": {ptsWrap - 10, 20, 30, 30, true},
	} {
		if gap, same := follows(tc.end, tc.time, tc.skipped); same != tc.same || math.Abs(gap-tc.gap) > 0.001 {
			t.Errorf("%s: gap %v, same clock %v", name, gap, same)
		}
	}
}
