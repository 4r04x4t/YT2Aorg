//go:build journeys && linux

package journeys

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// twitchWindow is how many pieces the playlist of a direct stream shows.
	twitchWindow = 6
	// twitchStoredAfter is how long after the end Twitch shows the preview picture
	// of the past broadcast. Until then yt-dlp takes it for a running one.
	twitchStoredAfter = 10 * time.Second
)

// twitchLive is the stream that runs now. Its pieces appear one after the other,
// and it is over after the last one.
type twitchLive struct {
	broadcast *twitchBroadcast
	// breaks are pieces of the film that nobody gets to see, because Twitch shows
	// advertising instead.
	breaks []span

	// began is when the first piece was broadcast, by the clock of the stream. That
	// clock stops while the stream stands still.
	began time.Time
	// ready pieces were there at the time since. While the stream stands still there
	// is no time.
	ready int
	since time.Time
	ended time.Time
}

// goLiveOnTwitch starts a stream of which some pieces have been shown already.
func (w *world) goLiveOnTwitch(b twitchBroadcast, ready int, breaks ...span) *twitchLive {
	w.t.Helper()
	now := time.Now()
	live := &twitchLive{
		broadcast: w.twitch.show(b), breaks: breaks, began: now.Add(-time.Duration(ready*twitchPiece) * time.Second), ready: ready, since: now,
	}
	w.twitch.change(func() { w.twitch.live = live })
	return live
}

// standStill stops the stream for a while, so that a journey does not depend on
// how fast this computer is. The channel stays online.
func (w *world) standStill(live *twitchLive) {
	w.twitch.change(func() { live.ready, live.since = live.shown(), time.Time{} })
}

func (w *world) goOn(live *twitchLive) {
	w.twitch.change(func() { live.since = time.Now() })
}

// endOnTwitch makes the rest of the stream pass at once.
func (w *world) endOnTwitch(live *twitchLive) {
	w.twitch.change(func() {
		live.ready, live.since = live.broadcast.shows.to-live.broadcast.shows.from, time.Time{}
		live.ended = time.Now()
	})
}

func (l *twitchLive) shown() int {
	all := l.broadcast.shows.to - l.broadcast.shows.from
	shown := l.ready
	if !l.since.IsZero() {
		shown = min(all, l.ready+int(time.Since(l.since).Seconds())/twitchPiece)
	}
	if shown == all && l.ended.IsZero() {
		l.ended = l.since.Add(time.Duration((all-l.ready)*twitchPiece) * time.Second)
	}
	return shown
}

func (l *twitchLive) over() bool { return l.broadcast.shows.from+l.shown() == l.broadcast.shows.to }

// stored reports that Twitch has finished the past broadcast.
func (l *twitchLive) stored() bool { return l.over() && time.Since(l.ended) > twitchStoredAfter }

// interrupted reports whether there is advertising instead of a piece.
func (l *twitchLive) interrupted(piece int) bool {
	return slices.ContainsFunc(l.breaks, func(b span) bool { return b.from <= piece && piece < b.to })
}

// stream is what Twitch says about the running stream, or nothing.
func (s *twitchSite) stream() any {
	if s.live == nil || s.live.over() {
		return nil
	}
	b := s.live.broadcast
	return map[string]any{"id": b.stream, "type": "live", "createdAt": b.started.UTC().Format(time.RFC3339)}
}

// serveLiveStream sends the playlist and the pieces of the direct stream.
func (s *twitchSite) serveLiveStream(w http.ResponseWriter, r *http.Request, name string) {
	if name != "index-dvr.m3u8" {
		s.note("GET live %s", name)
		http.ServeFile(w, r, filepath.Join(s.media, name))
		return
	}
	s.note("GET live playlist")
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	_, _ = fmt.Fprint(w, s.live.playlist())
}

// playlist shows the newest pieces. Advertising is marked in the way that other
// programs look for; nobody of this project has seen a real break yet.
func (l *twitchLive) playlist() string {
	begin := l.broadcast.shows.from
	end := begin + l.shown()
	first := max(end-twitchWindow, begin)
	var text strings.Builder
	line := func(format string, args ...any) { _, _ = fmt.Fprintf(&text, format+"\n", args...) }
	line("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:%d", twitchPiece, first)
	for _, b := range l.breaks {
		if b.from < end && b.to > first {
			line(`#EXT-X-DATERANGE:ID="stitched-ad-%d",CLASS="twitch-stitched-ad",START-DATE=%q,DURATION=%d.000,X-TV-TWITCH-AD-ROLL-TYPE="MIDROLL"`,
				b.from, l.sentAt(b.from), b.length())
		}
	}
	for piece := first; piece < end; piece++ {
		name := fmt.Sprintf("piece%d.ts", piece)
		if l.interrupted(piece) {
			name = fmt.Sprintf("ad%d.ts", piece%twitchAdPieces)
		}
		if l.interrupted(piece) != l.interrupted(piece-1) {
			line("#EXT-X-DISCONTINUITY")
		}
		line("#EXT-X-PROGRAM-DATE-TIME:%s\n#EXTINF:%d.000,live\nhttps://%s/live/%s", l.sentAt(piece), twitchPiece, twitchMediaHost, name)
	}
	if l.over() {
		line("#EXT-X-ENDLIST")
	}
	return text.String()
}

// sentAt is when a piece was broadcast.
func (l *twitchLive) sentAt(piece int) string {
	return l.began.Add(time.Duration((piece-l.broadcast.shows.from)*twitchPiece) * time.Second).UTC().Format("2006-01-02T15:04:05.000Z")
}

// fetched returns the pieces of the direct stream that were fetched after the first
// lines of the history.
func (s *twitchSite) fetched(after int) (pieces, ads []int) {
	for _, line := range s.history()[after:] {
		var piece int
		_, name, _ := strings.Cut(line, "GET live ")
		if _, err := fmt.Sscanf(name, "piece%d.ts", &piece); err == nil && !slices.Contains(pieces, piece) {
			pieces = append(pieces, piece)
		} else if _, err := fmt.Sscanf(name, "ad%d.ts", &piece); err == nil {
			ads = append(ads, piece)
		}
	}
	slices.Sort(pieces)
	return pieces, ads
}
