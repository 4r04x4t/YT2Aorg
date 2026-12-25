package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// maxPlaylist and maxLiveSegment limit one answer of the media server.
	maxPlaylist    = 4 << 20
	maxLiveSegment = 128 << 20
	// feedTimeout ends one request.
	feedTimeout = 20 * time.Second
	// feedTries is how often a segment is asked for while the playlist shows it.
	feedTries = 10
	// feedRestart is how many segments from the end a recording goes on after a
	// restart, like a player, when no dates tell how much of them it has already.
	feedRestart = 3
	// feedLate is how much later, in seconds, than the clock on the wall says a
	// stream may go on after an interruption.
	feedLate = 60.0
	// feedRepeat is how far back, in seconds, a new playlist may begin.
	feedRepeat = 300.0
)

// errFeedGone means that the media server no longer has what was asked for.
var errFeedGone = errors.New("the media server does not have it any more")

// feedClock is where the recording has come to on the clock of the stream.
type feedClock struct {
	end   float64
	known bool
	at    time.Time // on the wall
}

// feedPiece is one segment on its way to ffmpeg.
type feedPiece struct {
	data   []byte
	length float64
	time   float64 // of its first picture, on the clock of the stream
	timed  bool
	date   time.Time // when it was broadcast, or zero
	// skipped is the length of what was left out before it: advertising, or
	// segments that were lost.
	skipped   float64
	ads, lost bool
}

func (p *feedPiece) reason() string {
	if p.ads && !p.lost {
		return gapAdvertising
	}
	return gapMissing
}

// liveFeed reads the playlist of a direct stream. When the stream only begins a
// new clock, the next round of ffmpeg goes on with the same one, because every new
// address may begin with advertising.
type liveFeed struct {
	client  *http.Client
	address string // secret: it holds the access token
	base    *url.URL
	agent   string
	limits  liveLimits
	restart bool // the program has started again since the recording began
	// recorded is until when the recording holds the stream then, by the dates in
	// the playlist, or zero.
	recorded time.Time

	list  hlsPlaylist
	began bool
	next  int       // number of the next segment
	tries int       // for that segment
	alive time.Time // when something new came last
	held  *feedPiece
	again bool // the stream goes on with held, but ffmpeg has to begin anew

	mu     sync.Mutex
	start  *feedStart
	gaps   []recordingGap // At counts from the beginning of the round
	played float64        // length of the round until now
}

// feedStart is where a round begins on the media clock of the recording.
type feedStart struct {
	media  float64
	reason string    // for the gap before it
	date   time.Time // when it was broadcast, or zero
}

// openFeed returns the playlist reader for a round, or nil when yt-dlp has to
// fetch the media.
func (r *liveRecorder) openFeed(ctx context.Context, plan livePlan) *liveFeed {
	if !r.direct() || r.noFeed || !plan.live || len(plan.formats) != 1 || plan.formats[0].Address == "" {
		r.feed = nil
		return nil
	}
	format := plan.formats[0]
	if r.feed != nil && r.feed.again && r.feed.address == format.Address {
		return r.feed
	}
	feed, err := newLiveFeed(format, r.request.Fetch, r.limits)
	if err == nil {
		err = r.runner.route(feed, r.request.URL, r.request.Fetch)
	}
	if err == nil {
		feed.restart, feed.recorded = r.ledger.snapshot().Started && !r.clock.known, r.recordedUntil()
		err = feed.load(ctx)
	}
	if errors.Is(err, errPlaylistForm) {
		r.log.Warn("yt-dlp records this stream, so advertising may be included", "reason", err)
		r.noFeed, r.feed = true, nil
		return nil
	}
	r.feed = feed // any other problem shows again and ends the round
	return feed
}

// feedGoesOn reports that the round ended only because the stream begins a new
// clock: the next one reads the same address.
func (r *liveRecorder) feedGoesOn(out liveOutcome) bool {
	return r.feed != nil && r.feed.again && out.failure == nil
}

func newLiveFeed(format liveFormat, fetch domain.FetchOptions, limits liveLimits) (*liveFeed, error) {
	base, err := url.Parse(format.Address)
	if err != nil || base.Scheme != "https" && base.Scheme != "http" {
		return nil, fmt.Errorf("%w: its address", errPlaylistForm)
	}
	shared, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("%w: no HTTP client", errPlaylistForm)
	}
	transport := shared.Clone()
	if fetch.Proxy != "" {
		proxy, err := url.Parse(fetch.Proxy)
		if err != nil {
			return nil, fmt.Errorf("%w: the proxy", errPlaylistForm) // err would show its password
		}
		switch proxy.Scheme {
		case "http", "https", "socks5", "socks5h":
		default:
			return nil, fmt.Errorf("%w: a proxy of the kind %.10q", errPlaylistForm, proxy.Scheme)
		}
		transport.Proxy = http.ProxyURL(proxy)
	}
	return &liveFeed{
		client:  &http.Client{Transport: transport, Timeout: feedTimeout},
		address: format.Address, base: base, agent: format.Headers["User-Agent"], limits: limits, alive: time.Now(),
	}, nil
}

// fetch returns one answer. Its errors never show the address.
func (f *liveFeed) fetch(ctx context.Context, address string, limit int64) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("prepare request to the media server")
	}
	if f.agent != "" {
		request.Header.Set("User-Agent", f.agent)
	}
	response, err := f.client.Do(request)
	if err != nil {
		var detail *url.Error
		if errors.As(err, &detail) {
			err = detail.Err
		}
		return nil, fmt.Errorf("ask the media server: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return nil, fmt.Errorf("%w: status %d", errFeedGone, response.StatusCode)
	default:
		return nil, fmt.Errorf("the media server answered with status %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("read from the media server: %w", err)
	case int64(len(data)) > limit:
		return nil, fmt.Errorf("%w: more than %d bytes at once", errPlaylistForm, limit)
	}
	return data, nil
}

// load reads the playlist again.
func (f *liveFeed) load(ctx context.Context) error {
	text, err := f.fetch(ctx, f.address, maxPlaylist)
	if err != nil {
		return err
	}
	list, err := parsePlaylist(f.base, string(text))
	if err != nil {
		return err
	}
	f.list = list
	if !f.began && len(list.segments) > 0 {
		f.began, f.next = true, f.beginsWith(list.segments)
	}
	return nil
}

// beginsWith returns the number of the first segment that the recording needs.
func (f *liveFeed) beginsWith(segments []hlsSegment) int {
	newest := segments[len(segments)-1]
	switch {
	case !f.restart:
		return segments[0].number
	case f.recorded.IsZero() || !isRecent(newest.date):
		return segments[max(len(segments)-feedRestart, 0)].number
	}
	for _, segment := range segments {
		end := segment.date.Add(time.Duration(segment.length * float64(time.Second)))
		if end.Sub(f.recorded).Seconds() > clockJitter/2 {
			return segment.number
		}
	}
	return newest.number + 1
}

// wanted returns the next segment of the stream that the playlist shows. What it
// passes is noted in piece.
func (f *liveFeed) wanted(piece *feedPiece) (hlsSegment, bool) {
	for _, segment := range f.list.segments {
		if segment.number < f.next {
			continue
		}
		if missed := segment.number - f.next; missed > 0 {
			piece.lost = true
			piece.skipped += float64(missed) * segment.length
			f.next, f.tries = segment.number, 0
		}
		if !segment.ad {
			return segment, true
		}
		piece.ads = true
		piece.skipped += segment.length
		f.next, f.tries, f.alive = segment.number+1, 0, time.Now()
	}
	return hlsSegment{}, false
}

// piece waits for the next segment. io.EOF means that there will not be another
// one at this address; whether the stream is over is another question.
func (f *liveFeed) piece(ctx context.Context) (*feedPiece, error) {
	if held := f.held; held != nil {
		f.held = nil
		return held, nil
	}
	piece := &feedPiece{}
	for {
		segment, found := f.wanted(piece)
		switch {
		case found:
			data, err := f.fetch(ctx, segment.url, maxLiveSegment)
			if err == nil {
				return piece, f.take(piece, segment, data)
			}
			if errors.Is(err, errPlaylistForm) || ctx.Err() != nil {
				return nil, errors.Join(ctx.Err(), err)
			}
			if f.givesUp(piece, segment, err) {
				continue
			}
		case f.list.ended:
			return nil, io.EOF
		}
		if time.Since(f.alive) > f.limits.stale {
			return nil, io.EOF
		}
		if err := sleepContext(ctx, f.pause()); err != nil {
			return nil, err
		}
		switch err := f.load(ctx); {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(err, errPlaylistForm):
			return nil, err
		case errors.Is(err, errFeedGone):
			return nil, io.EOF
		}
	}
}

// givesUp decides after a failed request whether the stream goes on without the
// segment.
func (f *liveFeed) givesUp(piece *feedPiece, segment hlsSegment, err error) bool {
	f.tries++
	if gone := errors.Is(err, errFeedGone) && f.tries > 1; !gone && f.tries < feedTries {
		return false
	}
	piece.lost = true
	piece.skipped += segment.length
	f.next, f.tries = segment.number+1, 0
	return true
}

func (f *liveFeed) take(piece *feedPiece, segment hlsSegment, data []byte) error {
	if !isTransportStream(data) {
		return fmt.Errorf("%w: the segments are no MPEG-TS", errPlaylistForm)
	}
	piece.data, piece.length, piece.date = data, segment.length, segment.date
	piece.time, piece.timed = firstTime(data)
	f.next, f.tries, f.alive = segment.number+1, 0, time.Now()
	return nil
}

// pause is half a segment, so that no new one waits for long.
func (f *liveFeed) pause() time.Duration {
	half := time.Second
	if count := len(f.list.segments); count > 0 {
		half = time.Duration(f.list.segments[count-1].length / 2 * float64(time.Second))
	}
	return min(max(half, 500*time.Millisecond), f.limits.playlist)
}

// beginRound forgets what belonged to the ffmpeg before.
func (f *liveFeed) beginRound() {
	f.again = false
	f.mu.Lock()
	defer f.mu.Unlock()
	f.start, f.gaps, f.played = nil, nil, 0
}

// startsAt returns where the round begins, once its first segment has come.
func (f *liveFeed) startsAt() (start feedStart, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.start == nil {
		return feedStart{}, false
	}
	return *f.start, true
}

// takeGaps returns the gaps since the last call.
func (f *liveFeed) takeGaps() []recordingGap {
	f.mu.Lock()
	defer f.mu.Unlock()
	gaps := f.gaps
	f.gaps = nil
	return gaps
}

func (f *liveFeed) setStart(start feedStart) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.start = &start
}

// advance counts a segment that went to ffmpeg, and the gap before it.
func (f *liveFeed) advance(piece *feedPiece, gap float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if gap > 0 {
		f.gaps = append(f.gaps, recordingGap{At: f.played, Length: gap, Reason: piece.reason()})
	}
	f.played += gap + piece.length
}

// nextPiece returns the next segment that the recording does not have yet, or nil
// at the end of the round.
func (s *liveSource) nextPiece(ctx context.Context, first bool) (*feedPiece, error) {
	piece, err := s.feed.piece(ctx)
	for first && err == nil && s.rec.clock.holds(piece) {
		piece, err = s.feed.piece(ctx) // recorded before the interruption
	}
	switch {
	case errors.Is(err, errPlaylistForm):
		s.rec.noFeed = true // the next round goes through yt-dlp
		s.rec.log.Warn("yt-dlp records the rest of this stream, so advertising may be included", "reason", err)
		return nil, nil
	case errors.Is(err, io.EOF):
		if s.feed.list.ended {
			err = s.rec.ledger.update(func(s *liveState) { s.SawEnd = true })
			return nil, err
		}
		return nil, nil
	case err != nil:
		return nil, err
	}
	if piece.lost {
		s.notes.skipped.Store(true)
	}
	return piece, nil
}

// fromPlaylist feeds ffmpeg with the segments of the stream itself.
func (s *liveSource) fromPlaylist(ctx context.Context, w io.Writer) error {
	feed, rec := s.feed, s.rec
	feed.beginRound()
	for first := true; ; first = false {
		piece, err := s.nextPiece(ctx, first)
		if err != nil || piece == nil {
			return err
		}
		gap := 0.0
		if first {
			feed.setStart(feedStart{media: rec.resumeAt(piece), reason: piece.reason(), date: piece.date})
		} else if piece.timed && rec.clock.known {
			same := false
			if gap, same = follows(rec.clock.end, piece.time, piece.skipped); !same {
				feed.held, feed.again = piece, true
				if piece.ads {
					return nil
				}
				// The encoder of the streamer has started again, or this is advertising
				// without a mark.
				return rec.ledger.update(func(s *liveState) { s.AdsUnknown = true })
			}
		}
		for data := piece.data; len(data) > 0; data = data[min(len(data), liveBuffer):] {
			if err := s.forward(ctx, w, data[:min(len(data), liveBuffer)]); err != nil {
				return err
			}
		}
		feed.advance(piece, gap)
		rec.clock = feedClock{end: piece.time + piece.length, known: piece.timed, at: time.Now()}
	}
}

// feedDelay is how old the first segment of a playlist may be.
const feedDelay = 5 * time.Minute

// isRecent reports whether a date in a playlist can be right.
func isRecent(date time.Time) bool { return time.Since(date).Abs() < feedDelay }

// mediaBegan returns when the first media of the recording was broadcast. dated
// reports that the playlist of a direct stream tells it. Otherwise it is now.
func (r *liveRecorder) mediaBegan() (began time.Time, dated bool) {
	if r.feed != nil {
		if start, ok := r.feed.startsAt(); ok && isRecent(start.date) {
			return start.date.UTC(), true
		}
	}
	return time.Now().UTC(), false
}

// recordedUntil returns when the last recorded media was broadcast, by the dates in
// the playlist, or zero.
func (r *liveRecorder) recordedUntil() time.Time {
	if state := r.ledger.snapshot(); state.Started && state.Dated {
		return state.at(state.End)
	}
	return time.Time{}
}

// holds reports whether the recording has this segment already.
func (c feedClock) holds(piece *feedPiece) bool {
	if !c.known || !piece.timed {
		return false
	}
	after := clockAfter(piece.time+piece.length, c.end)
	return after <= clockJitter/2 && after > -feedRepeat
}

// resumeAt returns the media time at which the recording goes on with a segment.
// The clock of the stream tells it exactly, unless it has started again or is not
// known any more. Then the date of the segment does.
func (r *liveRecorder) resumeAt(piece *feedPiece) float64 {
	state := r.ledger.snapshot()
	if state.Started && r.clock.known && piece.timed {
		after := clockAfter(piece.time, r.clock.end)
		if after > -piece.length-clockJitter && after <= time.Since(r.clock.at).Seconds()+feedLate {
			return state.End + max(after, 0)
		}
	}
	if until := r.recordedUntil(); !until.IsZero() && isRecent(piece.date) {
		return state.End + max(piece.date.Sub(until).Seconds(), 0)
	}
	return r.elapsed()
}
