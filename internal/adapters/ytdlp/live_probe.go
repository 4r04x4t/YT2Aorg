package ytdlp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	liveUpcoming = "is_upcoming"

	protocolGenerator = "http_dash_segments_generator"
	protocolFragments = "http_dash_segments"
)

// liveFormat is one format that yt-dlp selected.
type liveFormat struct {
	ID       string  `json:"format_id"`
	Protocol string  `json:"protocol"`
	Video    string  `json:"vcodec"`
	Audio    string  `json:"acodec"`
	Fragment float64 `json:"target_duration"` // seconds per fragment
	Start    bool    `json:"is_from_start"`
	Cookies  string  `json:"cookies"` // secret: the cookies its server gets
	// Address and Headers are only asked for when the recorder fetches the media
	// itself. The address holds an access token and must never be shown.
	Address string            `json:"url"`
	Headers map[string]string `json:"http_headers"`
}

// fragments reports whether the format is a list of numbered fragments, which
// share the clock of the stream.
func (f liveFormat) fragments() bool {
	return f.Protocol == protocolGenerator || f.Protocol == protocolFragments
}

// livePlan says what can be recorded right now.
type livePlan struct {
	formats []liveFormat
	live    bool // the site reports the stream as live
	start   bool // the formats reach back to the beginning
	chat    bool
	// replaced means that the link shows the next broadcast already.
	replaced bool
	// replay is the length in seconds of the video the site made of an ended
	// stream, or 0.
	replay float64
	begins time.Time // when the stream began, if the site tells
	// shown is the length in seconds of a running past broadcast of Twitch until
	// now, or 0. once means that yt-dlp fetches only that and does not wait for more.
	shown float64
	once  bool
}

// separate reports whether each format needs its own yt-dlp process, because
// yt-dlp cannot send two such formats through one pipe. Everything else, such
// as live HLS, is merged by yt-dlp itself.
func (p livePlan) separate() bool { return len(p.formats) == 2 && p.ownClock() }

// ownClock reports whether the media carries the clock of the stream.
func (p livePlan) ownClock() bool {
	return !slices.ContainsFunc(p.formats, func(f liveFormat) bool {
		return !f.fragments() && (p.live || f.Protocol != "https" && f.Protocol != "http")
	})
}

// rewindable reports whether media before the present can still be fetched.
// Such sources may also be paused.
func (p livePlan) rewindable() bool { return p.start || !p.live }

// streams returns what the site announced. A codec of "none" means that the
// stream does not exist; an unknown codec announces nothing.
func (p livePlan) streams() liveStreams {
	streams := liveStreams{Separate: p.separate()}
	for _, format := range p.formats {
		streams.Video = streams.Video || announced(format.Video)
		streams.Audio = streams.Audio || announced(format.Audio)
	}
	return streams
}

func announced(codec string) bool { return codec != "" && codec != "none" }

// maps returns ffmpeg's stream selection. Announced streams are mandatory:
// ffmpeg fails when one is missing instead of recording without it.
func (p livePlan) maps() []string {
	if !p.separate() {
		var format liveFormat
		for _, f := range p.formats { // merged into one input
			format.Video = mergedCodec(format.Video, f.Video, len(p.formats))
			format.Audio = mergedCodec(format.Audio, f.Audio, len(p.formats))
		}
		return streamMaps(0, format)
	}
	var maps []string
	for index, format := range p.formats {
		maps = append(maps, streamMaps(index, format)...)
	}
	return maps
}

func mergedCodec(a, b string, formats int) string {
	if formats == 1 || announced(b) {
		return b
	}
	return a
}

func streamMaps(input int, format liveFormat) []string {
	var maps []string
	for _, stream := range []struct{ letter, codec string }{{"v", format.Video}, {"a", format.Audio}} {
		switch stream.codec {
		case "none":
		case "":
			maps = append(maps, fmt.Sprintf("%d:%s:0?", input, stream.letter))
		default:
			maps = append(maps, fmt.Sprintf("%d:%s:0", input, stream.letter))
		}
	}
	return maps
}

// liveProbeResult is the line that liveProbeArgs make yt-dlp print.
type liveProbeResult struct {
	Info struct {
		liveFormat
		ID       string  `json:"id"`
		Status   string  `json:"live_status"`
		Live     bool    `json:"is_live"`
		Release  int64   `json:"release_timestamp"`
		Duration float64 `json:"duration"`
	} `json:"info"`
	Formats []liveFormat `json:"formats"`
	Chat    []string     `json:"chat"`
}

func (r liveProbeResult) plan() livePlan {
	plan := livePlan{
		formats: r.Formats, chat: len(r.Chat) > 0,
		live: r.Info.Live || r.Info.Status == "is_live",
	}
	if len(plan.formats) == 0 && r.Info.liveFormat.ID != "" {
		plan.formats = []liveFormat{r.Info.liveFormat}
	}
	plan.start = len(plan.formats) > 0 && !slices.ContainsFunc(plan.formats, func(f liveFormat) bool { return !f.Start })
	if r.Info.Release > 0 {
		plan.begins = time.Unix(r.Info.Release, 0).UTC()
	}
	if !plan.live {
		plan.replay = r.Info.Duration
	}
	return plan
}

// ask asks the site once what can be recorded. It returns a
// *domain.StreamNotStartedError for a stream that has not begun, and an ended
// plan without formats for a site that says the broadcast is over.
func (r *liveRecorder) ask(ctx context.Context) (livePlan, error) {
	plan, err := r.probeOnce(ctx, r.fromStart, false)
	text := errorText(err)
	switch {
	case err == nil:
		return plan, nil
	case strings.Contains(text, "no formats that can be downloaded from the start"):
		return r.probeWithoutStart(ctx)
	case containsAny(text, notBegunFragments()):
		// A second look, because only this call returns the start time. Its
		// other answers do not count: it hides bot checks and access limits.
		if _, upcoming := r.probeOnce(ctx, r.fromStart, true); isNotStarted(upcoming) {
			return livePlan{}, upcoming
		}
		return livePlan{}, err
	case containsAny(text, liveOverFragments()):
		return livePlan{}, nil
	default:
		return livePlan{}, err
	}
}

// probeWithoutStart is used when the site offers nothing from the beginning.
// YouTube needs a moment after the start of a stream before it does.
func (r *liveRecorder) probeWithoutStart(ctx context.Context) (livePlan, error) {
	for range r.startTries() {
		if err := sleepContext(ctx, r.limits.retryFirst); err != nil {
			return livePlan{}, err
		}
		if plan, err := r.probeOnce(ctx, true, false); err == nil {
			return plan, nil
		}
	}
	plan, err := r.probeOnce(ctx, false, false)
	if err == nil {
		r.fromStart = false
	}
	return plan, err
}

func (r *liveRecorder) startTries() int {
	if strings.HasPrefix(r.request.Info.Extractor, "youtube") {
		return 2
	}
	return 0
}

func (r *liveRecorder) probeOnce(ctx context.Context, fromStart, allowNoFormats bool) (livePlan, error) {
	dir, err := os.MkdirTemp(r.work, "probe-*")
	if err != nil {
		return livePlan{}, fmt.Errorf("create probe directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	fetch, err := privateLiveCookies(dir, r.request.Fetch)
	if err != nil {
		return livePlan{}, err
	}
	out, err := r.runner.runSession(ctx,
		runCall{dir: dir, args: r.probeArgs(fromStart, allowNoFormats)}, r.request.URL, fetch)
	if err != nil {
		return livePlan{}, err
	}
	var result liveProbeResult
	line, _, _ := bytes.Cut(bytes.TrimSpace(out), []byte("\n"))
	if err := json.Unmarshal(line, &result); err != nil {
		return livePlan{}, fmt.Errorf("%w: yt-dlp live formats: %v", domain.ErrInvalidInfo, err)
	}
	return r.checkProbe(result)
}

func (r *liveRecorder) checkProbe(result liveProbeResult) (livePlan, error) {
	if result.Info.Status == liveUpcoming {
		notStarted := &domain.StreamNotStartedError{}
		if result.Info.Release > 0 {
			notStarted.StartsAt = time.Unix(result.Info.Release, 0).UTC()
		}
		return livePlan{}, notStarted
	}
	if result.Info.ID != r.request.ID {
		if r.ledger.snapshot().Started {
			return livePlan{replaced: true}, nil
		}
		if r.direct() {
			return livePlan{}, fmt.Errorf("%w: the channel shows its next stream", domain.ErrNotLive)
		}
		return livePlan{}, fmt.Errorf("%w: the link now leads to another video", domain.ErrAccessUnverified)
	}
	plan := result.plan()
	if len(plan.formats) == 0 || len(plan.formats) > 2 {
		return livePlan{}, fmt.Errorf("%w: yt-dlp selected %d live formats", domain.ErrInvalidInfo, len(plan.formats))
	}
	if slices.ContainsFunc(plan.formats, func(f liveFormat) bool { return !usableFormatID(f.ID) }) {
		return livePlan{}, fmt.Errorf("%w: live format ID cannot be used in a selector", domain.ErrInvalidInfo)
	}
	return plan, nil
}

// awaitStart returns the plan of a stream that is on air or over. It waits
// only for a stream that should begin within the next minutes.
func (r *liveRecorder) awaitStart(ctx context.Context) (livePlan, error) {
	deadline := time.Now().Add(r.limits.startWait)
	for {
		plan, err := r.probe(ctx)
		var notStarted *domain.StreamNotStartedError
		if !errors.As(err, &notStarted) {
			return plan, err
		}
		if notStarted.StartsAt.IsZero() || notStarted.StartsAt.After(deadline) || !time.Now().Before(deadline) {
			return livePlan{}, err
		}
		pause := max(time.Until(notStarted.StartsAt), r.limits.startPoll)
		if err := sleepContext(ctx, min(pause, time.Until(deadline))); err != nil {
			return livePlan{}, err
		}
	}
}

func isNotStarted(err error) bool {
	var notStarted *domain.StreamNotStartedError
	return errors.As(err, &notStarted)
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return normalize(err.Error())
}

// notBegunFragments are yt-dlp's messages for a stream that is announced.
func notBegunFragments() []string {
	return []string{
		"will begin", "premieres in", "premiere will", "has not started", "not yet started",
		"starting soon", "scheduled",
	}
}

// liveOverFragments are messages for a broadcast that has ended without a
// recording that could be fetched.
func liveOverFragments() []string {
	return []string{
		"is not currently live", "live event has ended", "stream has ended",
		"live stream recording is not available",
	}
}

func sleepContext(ctx context.Context, pause time.Duration) error {
	timer := time.NewTimer(max(pause, 0))
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
