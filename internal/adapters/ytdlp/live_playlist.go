package ytdlp

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

// This file reads the playlist of a direct Twitch stream (ADR-0019). Twitch puts
// advertising into it in place of the stream and marks it. Only what is marked is
// left out. A playlist of any other form than expected is not read at all.

// errPlaylistForm means that yt-dlp has to read this playlist.
var errPlaylistForm = errors.New("the playlist of the stream has an unexpected form")

// hlsSegment is one entry of a playlist.
type hlsSegment struct {
	number int
	url    string
	length float64   // seconds
	date   time.Time // when it was broadcast, or zero
	title  string
	ad     bool
}

// hlsPlaylist lists the newest segments of a stream.
type hlsPlaylist struct {
	segments []hlsSegment
	ended    bool
}

// adRange is a time for which Twitch announces advertising.
type adRange struct{ from, to time.Time }

// playlistReader collects what the lines of a playlist say.
type playlistReader struct {
	base   *url.URL
	list   hlsPlaylist
	ads    []adRange
	number int
	date   time.Time   // of the next segment
	next   *hlsSegment // announced, but its address has not come yet
}

// parsePlaylist reads a playlist of MPEG-TS segments. base is its address.
func parsePlaylist(base *url.URL, text string) (hlsPlaylist, error) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if strings.TrimSpace(lines[0]) != "#EXTM3U" {
		return hlsPlaylist{}, fmt.Errorf("%w: it is no playlist", errPlaylistForm)
	}
	reader := playlistReader{base: base}
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		var err error
		switch {
		case line == "":
		case strings.HasPrefix(line, "#"):
			err = reader.tag(line)
		default:
			err = reader.address(line)
		}
		if err != nil {
			return hlsPlaylist{}, err
		}
	}
	return reader.list, reader.markAds()
}

func (r *playlistReader) tag(line string) (err error) {
	name, value, _ := strings.Cut(line, ":")
	switch name {
	case "#EXT-X-MEDIA-SEQUENCE":
		if r.number, err = strconv.Atoi(value); err != nil || len(r.list.segments) > 0 {
			return fmt.Errorf("%w: number of the first segment", errPlaylistForm)
		}
	case "#EXTINF":
		length, title, _ := strings.Cut(value, ",")
		seconds, err := strconv.ParseFloat(length, 64)
		if err != nil || seconds < 0 || seconds > 60 {
			return fmt.Errorf("%w: length of a segment", errPlaylistForm)
		}
		r.next = &hlsSegment{length: seconds, title: title}
	case "#EXT-X-PROGRAM-DATE-TIME":
		if r.date, err = time.Parse(time.RFC3339, value); err != nil {
			return fmt.Errorf("%w: time of a segment", errPlaylistForm)
		}
	case "#EXT-X-DATERANGE":
		return r.dateRange(attributes(value))
	case "#EXT-X-ENDLIST":
		r.list.ended = true
	case "#EXT-X-KEY":
		if attributes(value)["METHOD"] != "NONE" {
			return fmt.Errorf("%w: it is encrypted", errPlaylistForm)
		}
	case "#EXT-X-MAP", "#EXT-X-BYTERANGE", "#EXT-X-GAP", "#EXT-X-STREAM-INF", "#EXT-X-I-FRAMES-ONLY":
		return fmt.Errorf("%w: %s", errPlaylistForm, name)
	}
	return nil // Twitch has tags of its own, which do not matter here
}

// dateRange notes a time of advertising. Without an end it could swallow the rest
// of the stream.
func (r *playlistReader) dateRange(values map[string]string) error {
	if values["CLASS"] != "twitch-stitched-ad" && !strings.HasPrefix(values["ID"], "stitched-ad-") {
		return nil
	}
	from, err := time.Parse(time.RFC3339, values["START-DATE"])
	if err != nil {
		return fmt.Errorf("%w: beginning of advertising", errPlaylistForm)
	}
	to, err := time.Parse(time.RFC3339, values["END-DATE"])
	if err != nil {
		seconds, err := strconv.ParseFloat(values["DURATION"], 64)
		if err != nil || seconds <= 0 {
			return fmt.Errorf("%w: end of advertising", errPlaylistForm)
		}
		to = from.Add(time.Duration(seconds * float64(time.Second)))
	}
	r.ads = append(r.ads, adRange{from: from, to: to})
	return nil
}

func (r *playlistReader) address(line string) error {
	target, err := r.base.Parse(line)
	switch {
	case r.next == nil:
		return fmt.Errorf("%w: segment without a length", errPlaylistForm)
	case err != nil || target.Scheme != "https" && target.Scheme != "http":
		return fmt.Errorf("%w: address of a segment", errPlaylistForm)
	case path.Ext(target.Path) != ".ts":
		return fmt.Errorf("%w: segments of the kind %.10q", errPlaylistForm, path.Ext(target.Path))
	}
	segment := *r.next
	segment.number, segment.url, segment.date = r.number, target.String(), r.date
	r.list.segments = append(r.list.segments, segment)
	r.number, r.next = r.number+1, nil
	if !r.date.IsZero() {
		r.date = r.date.Add(time.Duration(segment.length * float64(time.Second)))
	}
	return nil
}

// markAds marks the segments that Twitch calls advertising. The middle of a
// segment counts, because the times are rounded.
func (r *playlistReader) markAds() error {
	for i := range r.list.segments {
		segment := &r.list.segments[i]
		segment.ad = strings.Contains(segment.title, "Amazon")
		if len(r.ads) > 0 && segment.date.IsZero() && !segment.ad {
			return fmt.Errorf("%w: advertising, but segments without a time", errPlaylistForm)
		}
		middle := segment.date.Add(time.Duration(segment.length / 2 * float64(time.Second)))
		for _, ad := range r.ads {
			segment.ad = segment.ad || !middle.Before(ad.from) && middle.Before(ad.to)
		}
	}
	return nil
}

// attributes splits NAME=VALUE,NAME="VALUE" lists.
func attributes(list string) map[string]string {
	values := map[string]string{}
	for list != "" {
		name, rest, found := strings.Cut(list, "=")
		if !found {
			break
		}
		value := ""
		if quoted, ok := strings.CutPrefix(rest, `"`); ok {
			value, rest, _ = strings.Cut(quoted, `"`)
			_, list, _ = strings.Cut(rest, ",")
		} else {
			value, list, _ = strings.Cut(rest, ",")
		}
		values[strings.TrimSpace(name)] = value
	}
	return values
}

const (
	tsPacket = 188
	// ptsWrap is where the 33-bit clock of MPEG-TS starts again, after 26.5 hours.
	ptsWrap = float64(1<<33) / 90000

	// clockJitter is how much the clock of a segment may differ from the end of the
	// one before, in seconds.
	clockJitter = 1.0
	// clockHiccup is how long the stream itself may pause without beginning a new
	// clock. ffmpeg draws the same line.
	clockHiccup = 10.0
)

// isTransportStream reports whether data is made of MPEG-TS packets.
func isTransportStream(data []byte) bool {
	return len(data) >= 2*tsPacket && len(data)%tsPacket == 0 && data[0] == 0x47 && data[tsPacket] == 0x47
}

// firstTime returns the time of the first picture, or of the first sound when
// there is no picture, on the clock of the stream.
func firstTime(data []byte) (seconds float64, ok bool) {
	sound := false
	for ; len(data) >= tsPacket && data[0] == 0x47; data = data[tsPacket:] {
		packet := data[:tsPacket]
		body := 4
		if packet[3]&0x20 != 0 {
			body += 1 + int(packet[4])
		}
		// The packet has to begin a part of the media, and there must be room for
		// its header.
		if packet[1]&0x40 == 0 || packet[3]&0x10 == 0 || body+14 > tsPacket {
			continue
		}
		header := packet[body:]
		video, audio := header[3]&0xF0 == 0xE0, header[3]&0xE0 == 0xC0
		if header[0] != 0 || header[1] != 0 || header[2] != 1 || !video && !audio || header[7]&0x80 == 0 {
			continue
		}
		clock := uint64(header[9]>>1&7)<<30 | uint64(header[10])<<22 | uint64(header[11]>>1)<<15 |
			uint64(header[12])<<7 | uint64(header[13]>>1)
		if video {
			return float64(clock) / 90000, true
		}
		if !sound {
			seconds, sound = float64(clock)/90000, true
		}
	}
	return seconds, sound
}

// clockAfter returns by how much time is later than the other one. The clock may
// have started again in between.
func clockAfter(time, other float64) float64 {
	after := time - other
	switch {
	case after > ptsWrap/2:
		return after - ptsWrap
	case after < -ptsWrap/2:
		return after + ptsWrap
	}
	return after
}

// follows says how a segment that begins at time continues the recording, which
// ends at end. skipped is the length of what was left out between them. gap is
// what the recording lacks. same is false when the segment has another clock;
// then ffmpeg has to begin anew.
func follows(end, time, skipped float64) (gap float64, same bool) {
	switch after := clockAfter(time, end); {
	case after < -clockJitter, after > skipped+clockHiccup:
		return 0, false
	case after <= clockJitter:
		return 0, true
	default:
		return after, true
	}
}
