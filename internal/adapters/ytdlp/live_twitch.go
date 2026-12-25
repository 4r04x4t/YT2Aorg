package ytdlp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// This file holds what is special about recording Twitch (ADR-0019).
//
// A direct stream is one that Twitch does not keep. It can only be recorded from
// now on, its address shows whatever runs on the channel, and nobody can say
// afterwards what is missing, so the recorder writes that down.

const (
	// twitchSelector is liveSelector without AV1 as long as there is something
	// else: yt-dlp cannot send AV1 through a pipe (ADR-0013).
	twitchSelector = "bv*[vcodec!^=?av01]+ba/b[vcodec!^=?av01]/" + liveSelector

	// adsRemoved and adsUnknown say what happened to Twitch's advertising.
	adsRemoved = "removed"
	adsUnknown = "unknown"

	gapMissing     = "missing"
	gapAdvertising = "advertising"

	// These say what became of the end of the stream.
	endRecorded = "recorded"
	endMissing  = "missing"
	endUnknown  = "unknown"
	// liveEndLag is how long before the channel was offline the last recorded media
	// may have been broadcast. Its playlist is some seconds late, and a channel that
	// stops keeps it for a moment.
	liveEndLag = 2 * time.Minute
)

// direct reports a Twitch stream that is recorded while it runs, and not
// through its past broadcast.
func (r *liveRecorder) direct() bool { return twitch.IsStream(r.request.Info) }

// probeArgs are the arguments that ask for the formats.
func (r *liveRecorder) probeArgs(fromStart, allowNoFormats bool) []string {
	args := liveProbeArgs(fromStart, allowNoFormats)
	if twitch.FromHere(r.request.Info.Extractor) {
		args = append(args, "-f", twitchSelector) // the last one counts
	}
	if at := slices.Index(args, "--print"); r.direct() || r.stored() {
		args[at+1] = strings.ReplaceAll(args[at+1], ",cookies}", ",cookies,url,http_headers}")
	}
	return args
}

// onlyThisStream makes yt-dlp fetch nothing when the channel shows another
// stream by now. Each round starts a new yt-dlp, and the next stream may begin
// between two of them.
func (r *liveRecorder) onlyThisStream() []string {
	if !r.direct() {
		return nil
	}
	return []string{"--match-filters", "id=" + r.request.ID}
}

// probe asks the site what can be recorded. A direct stream counts as over only
// when the channel is still offline some time later: a channel that loses its
// connection for a moment goes on with the same stream, and a recording that is
// marked as ended is never continued.
func (r *liveRecorder) probe(ctx context.Context) (livePlan, error) {
	plan, err := r.ask(ctx)
	if err == nil && r.stored() && !plan.replaced {
		plan = r.readBroadcast(ctx, plan)
	}
	if !r.direct() {
		return plan, err
	}
	first := time.Now()
	if err == nil && !plan.live {
		r.offline = first
	}
	for last := first; err == nil && !plan.live && !plan.replaced && last.Sub(first) < r.limits.offline; {
		if err := sleepContext(ctx, min(r.limits.startPoll, r.limits.offline-last.Sub(first))); err != nil {
			return livePlan{}, err
		}
		last = time.Now()
		plan, err = r.ask(ctx)
	}
	return plan, err
}

// noteOver remembers that a direct stream ended while nobody recorded it.
func (r *liveRecorder) noteOver() error {
	if state := r.ledger.snapshot(); !r.request.Over || !r.direct() || !state.Started || state.Ended {
		return nil
	}
	return r.ledger.update(func(s *liveState) { s.MissedEnd = !s.SawEnd })
}

// endOf says what became of the end of a direct stream.
func (r *liveRecorder) endOf(state liveState) string {
	switch {
	case state.SawEnd:
		return endRecorded
	case state.MissedEnd, !r.offline.IsZero() && r.offline.Sub(state.at(state.End)) > liveEndLag:
		return endMissing
	default:
		return endUnknown
	}
}

// recordingGap is a part of the stream that the recording lacks. Times are seconds
// after the first recorded media.
type recordingGap struct {
	At     float64 `json:"at_seconds"`
	Length float64 `json:"length_seconds"`
	Reason string  `json:"reason"`
}

// missedFrom notes that a direct stream went on without the recorder from the
// media time end until now.
func (r *liveRecorder) missedFrom(end, now float64, reason string) error {
	if !r.direct() || now-end < 1 {
		return nil
	}
	return r.ledger.update(func(s *liveState) { s.addGap(end, now-end, reason) })
}

// beginDirect finds out where the media of a direct stream begins. When the
// round was prepared, the first segment of the stream may have been far away,
// behind advertising.
func (d *liveRound) beginDirect() {
	if !d.rec.direct() {
		return
	}
	d.open = d.rec.elapsed()
	if d.feed != nil {
		if start, ok := d.feed.startsAt(); ok {
			d.open = start.media
		}
	}
	d.offset = d.open
	d.check(d.rec.ledger.update(func(s *liveState) {
		s.AdsRemoved = s.AdsRemoved || d.feed != nil
		s.AdsUnknown = s.AdsUnknown || d.feed == nil
	}))
}

// reason says why there is a gap before this round.
func (d *liveRound) reason() string {
	if d.feed != nil {
		if start, ok := d.feed.startsAt(); ok {
			return start.reason
		}
	}
	return gapMissing
}

// collectGaps notes what the feed has left out since the last time.
func (d *liveRound) collectGaps() {
	if d.feed == nil || !d.begun {
		return
	}
	gaps := d.feed.takeGaps()
	if len(gaps) == 0 {
		return
	}
	d.check(d.rec.ledger.update(func(s *liveState) {
		for _, gap := range gaps {
			s.addGap(d.offset+gap.At, gap.Length, gap.Reason)
		}
	}))
}

func (s *liveState) addGap(media, length float64, reason string) {
	s.Gaps = append(s.Gaps, recordingGap{At: tenths(media - s.Base), Length: tenths(length), Reason: reason})
}

func tenths(seconds float64) float64 { return math.Round(seconds*10) / 10 }

// recordingReport is the file <ID>.recording.json, which is archived with a
// direct recording.
type recordingReport struct {
	StreamStartedAt time.Time `json:"stream_started_at,omitzero"`
	FirstCapturedAt time.Time `json:"first_captured_at,omitzero"`
	FromStart       bool      `json:"from_start"`
	// Advertising is "removed" when advertising that Twitch put into the stream
	// was left out, and "unknown" when it may be in the recording.
	Advertising string         `json:"advertising"`
	Gaps        []recordingGap `json:"gaps"`
	// End is "recorded" when the recording reaches the end of the stream, "missing"
	// when the stream went on after LastCapturedAt, and "unknown" when nobody can
	// tell: the channel was offline before its playlist had an end.
	End            string    `json:"end"`
	LastCapturedAt time.Time `json:"last_captured_at"`
}

func reportName(id string) string { return id + ".recording.json" }

// writeReport says what the recording of a direct stream holds, however it ended:
// the caller may decide later that it is over.
func (r *liveRecorder) writeReport() error {
	state := r.ledger.snapshot()
	if !r.direct() || !state.Started {
		return nil
	}
	report := recordingReport{
		StreamStartedAt: r.streamBegins(livePlan{}), FirstCapturedAt: state.CapturedAt.Truncate(time.Second),
		FromStart: state.Known && state.FromStart, Advertising: adsUnknown, Gaps: state.Gaps,
		End: r.endOf(state), LastCapturedAt: state.at(state.End).Truncate(time.Second),
	}
	if state.AdsRemoved && !state.AdsUnknown {
		report.Advertising = adsRemoved
	}
	if report.Gaps == nil {
		report.Gaps = []recordingGap{}
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("encode recording report: %w", err)
	}
	if err := os.WriteFile(filepath.Join(r.dir, reportName(r.request.ID)), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write recording report: %w", err)
	}
	return nil
}

// reportFiles returns the report of a finished recording, if there is one.
func (r *liveRecorder) reportFiles() ([]domain.File, error) {
	name := reportName(r.request.ID)
	path := filepath.Join(r.dir, name)
	info, err := os.Stat(path)
	switch {
	case !r.direct() || errors.Is(err, os.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("stat recording report: %w", err)
	}
	return []domain.File{{Name: name, Path: path, Size: info.Size()}}, nil
}
