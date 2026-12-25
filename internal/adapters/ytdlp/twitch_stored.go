package ytdlp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// This file reads what Twitch has stored of a broadcast (ADR-0019). yt-dlp decides
// by the preview picture whether a broadcast is over, and does not look at the end
// of its playlist.

const (
	// maxStoredPlaylist limits the playlist of a whole broadcast.
	maxStoredPlaylist = 32 << 20
	// storedTries is how often a playlist is asked for, after 1, 2 ... seconds.
	storedTries = 3
	// onceGrowth is how much more has to be there, in seconds, before a broadcast is
	// fetched again of which yt-dlp takes only what is there.
	onceGrowth = 300.0
)

var errNoPlaylist = errors.New("yt-dlp names no playlist")

// Playlist reads the list of the pieces of a stored broadcast. info is what Probe
// or Download returned about it.
func (r *Runner) Playlist(ctx context.Context, info domain.Info, opts domain.FetchOptions) (twitch.Playlist, error) {
	var selected struct {
		liveFormat
		Parts []liveFormat `json:"requested_formats"`
	}
	if err := json.Unmarshal(info.Raw, &selected); err != nil {
		return twitch.Playlist{}, fmt.Errorf("%w: %v", domain.ErrInvalidInfo, err)
	}
	format := selected.liveFormat
	if format.Address == "" && len(selected.Parts) > 0 {
		format = selected.Parts[0]
	}
	return r.readStored(ctx, format, info.WebpageURL, opts, defaultLiveLimits())
}

func (r *Runner) readStored(ctx context.Context, format liveFormat, page string, opts domain.FetchOptions, limits liveLimits) (twitch.Playlist, error) {
	if format.Address == "" || !strings.HasPrefix(format.Protocol, "m3u8") {
		return twitch.Playlist{}, errNoPlaylist
	}
	reader, err := newLiveFeed(format, opts, limits)
	if err != nil {
		return twitch.Playlist{}, err
	}
	if err := r.route(reader, page, opts); err != nil {
		return twitch.Playlist{}, err
	}
	defer reader.client.CloseIdleConnections()
	for try := 1; ; try++ {
		text, err := reader.fetch(ctx, format.Address, maxStoredPlaylist)
		if err == nil {
			return storedPlaylist(string(text))
		}
		if try == storedTries || errors.Is(err, errFeedGone) || ctx.Err() != nil {
			return twitch.Playlist{}, err
		}
		if err := sleepContext(ctx, time.Duration(try)*limits.retryFirst/3); err != nil {
			return twitch.Playlist{}, err
		}
	}
}

// storedPlaylist adds up the pieces of a playlist, whatever they are made of.
func storedPlaylist(text string) (twitch.Playlist, error) {
	if !strings.HasPrefix(strings.TrimSpace(text), "#EXTM3U") {
		return twitch.Playlist{}, fmt.Errorf("%w: it is no playlist", errPlaylistForm)
	}
	var list twitch.Playlist
	seconds := 0.0
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "#EXT-X-ENDLIST" {
			list.Ended = true
		}
		value, ok := strings.CutPrefix(line, "#EXTINF:")
		if !ok {
			continue
		}
		value, _, _ = strings.Cut(value, ",")
		length, err := strconv.ParseFloat(value, 64)
		if err != nil || length < 0 {
			return twitch.Playlist{}, fmt.Errorf("%w: length of a piece", errPlaylistForm)
		}
		seconds += length
	}
	list.Length = time.Duration(seconds * float64(time.Second))
	return list, nil
}

// fileLength is the line in which ffmpeg describes a file.
var fileLength = regexp.MustCompile(`(?m)^\s*Duration: (\d+):(\d\d):(\d\d(?:\.\d+)?),`)

// MediaLength returns how long a media file is, or 0 when the file does not tell.
// ffmpeg reads only its header.
func (r *Runner) MediaLength(ctx context.Context, path string) (time.Duration, error) {
	err := r.runFFmpeg(ctx, []string{"-hide_banner", "-nostdin", "-i", path}, nil, stderrLimit)
	switch {
	case ctx.Err() != nil:
		return 0, ctx.Err()
	case errors.Is(err, errFFmpegStart):
		return 0, err
	case err == nil:
		return 0, nil
	}
	// Without an output file ffmpeg always fails, after the description.
	return lengthIn(err.Error()), nil
}

// lengthIn reads the length in ffmpeg's description of a file, or returns 0.
func lengthIn(description string) time.Duration {
	found := fileLength.FindStringSubmatch(description)
	if found == nil {
		return 0
	}
	hours, _ := strconv.Atoi(found[1])
	minutes, _ := strconv.Atoi(found[2])
	seconds, _ := strconv.ParseFloat(found[3], 64)
	return time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute + time.Duration(seconds*float64(time.Second))
}

// stored reports a Twitch broadcast that is recorded through its past broadcast.
func (r *liveRecorder) stored() bool { return twitch.IsVideo(r.request.Info) }

// readBroadcast completes a plan with what the playlist of the past broadcast
// says: only that knows whether the broadcast is over. When it cannot be read,
// yt-dlp's word counts.
func (r *liveRecorder) readBroadcast(ctx context.Context, plan livePlan) livePlan {
	if len(plan.formats) != 1 {
		return plan
	}
	list, err := r.runner.readStored(ctx, plan.formats[0], r.request.URL, r.request.Fetch, r.limits)
	switch {
	case err != nil:
		if ctx.Err() == nil {
			r.log.Warn("the playlist of the broadcast cannot be read", "error", err)
		}
	case list.Ended:
		plan.live, plan.replay = false, list.Length.Seconds()
	default:
		// yt-dlp takes a broadcast with a preview picture for a finished video. It
		// would fetch what is there, and the rest would be missing.
		plan.once = !plan.live
		plan.live, plan.start, plan.replay, plan.shown = true, true, 0, list.Length.Seconds()
	}
	return plan
}

// nothingNew reports that the playlist of a running past broadcast shows nothing
// that is worth another round: every round reads it from the beginning.
func (r *liveRecorder) nothingNew(plan livePlan) bool {
	state := r.ledger.snapshot()
	if !plan.live || !state.Started || plan.shown == 0 {
		return false
	}
	recorded := state.End - state.Base
	least := recorded + liveReplaySlack
	if plan.once {
		least = recorded + max(recorded/2, onceGrowth)
	}
	return plan.shown <= least
}

// cutShort reports that a past broadcast is over but longer than what a round has
// recorded of it: the round ended before the broadcast did. When another one brings
// nothing more, the rest is a gap in the clock of the stream, which ffmpeg closes.
func (r *liveRecorder) cutShort(out liveOutcome, next livePlan) bool {
	state := r.ledger.snapshot()
	return r.stored() && out.progress && next.replay-(state.End-state.Base) > liveSkew
}

// waitForMore is a round without media. A playlist that grows is a sign of life.
func (r *liveRecorder) waitForMore(plan livePlan, pace *livePace) {
	pace.idle++
	if plan.shown > r.shown {
		pace.last, pace.idle = time.Now(), 0
	}
	r.shown = plan.shown
}
