package ytdlp

import (
	"context"
	"errors"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// liveLimits are the time and space limits of one recording. Tests shorten them.
type liveLimits struct {
	poll        time.Duration // how often segment and fragment files are checked
	silence     time.Duration // longest time a source may deliver nothing
	grace       time.Duration // time ffmpeg gets to finish its last file
	chatGrace   time.Duration // time the live chat gets after the video ended
	replayGrace time.Duration // the same for the chat replay of an ended stream
	chatRetry   time.Duration // pause before a failed live chat is started again
	chatSteady  time.Duration // a live chat that lasted longer had worked
	startWait   time.Duration // longest wait for a stream that is due
	startPoll   time.Duration // pause between two looks at a stream that is due
	retryFirst  time.Duration // first pause between two recording rounds
	retryMax    time.Duration // longest pause between two recording rounds
	giveUp      time.Duration // longest time without new media
	offline     time.Duration // how long a direct Twitch stream must be offline to be over
	playlist    time.Duration // longest pause between two looks at a playlist
	stale       time.Duration // longest time without a new segment in a playlist
	refused     time.Duration // shortest pause after Twitch wanted no more questions
	overlap     time.Duration // media fetched again after an interruption
	maxWaiting  int           // complete segments that may wait before sources pause
	spoolBytes  int64         // fragments one source may keep on disk
	pipe        func() (liveInput, error)
}

func defaultLiveLimits() liveLimits {
	return liveLimits{
		poll:        250 * time.Millisecond,
		silence:     5 * time.Minute,
		grace:       30 * time.Second,
		chatGrace:   2 * time.Minute,
		replayGrace: 30 * time.Minute,
		chatRetry:   time.Minute,
		chatSteady:  5 * time.Minute,
		startWait:   10 * time.Minute,
		startPoll:   30 * time.Second,
		retryFirst:  3 * time.Second,
		retryMax:    5 * time.Minute,
		giveUp:      30 * time.Minute,
		offline:     2 * time.Minute,
		playlist:    3 * time.Second,
		stale:       30 * time.Second,
		refused:     30 * time.Second,
		overlap:     10 * time.Second,
		maxWaiting:  1,
		spoolBytes:  256 << 20,
		pipe:        newSecondInput,
	}
}

// Record implements ports.LiveRecorder; docs/adr/0013 describes the pipeline.
//
// It first hands over the complete segments that an earlier run left in
// request.Dir. Then one yt-dlp process per separate format feeds one ffmpeg,
// which stream-copies the media into Matroska segments. onSegment is called
// for one segment at a time and in order, while the recording goes on. When
// yt-dlp stops although the site still reports the stream as live, the
// recording continues inside the same call with the next sequence number.
//
// Ended is true only when the site no longer reports the stream as live. It is
// false, without an error, when the site still calls the stream live but has
// served nothing new for half an hour; call Record again later. An error is
// returned after every finished segment was handed over; what could not be
// handed over stays in request.Dir for the next call. A stream that has ended
// gives an error, too, while the site refuses media that it still lists.
// CoverageKnown is false once anything may be missing. The seconds that are
// recorded twice on purpose after an interruption do not change it. A stream
// that has not begun is a *domain.StreamNotStartedError.
func (r *Runner) Record(
	ctx context.Context,
	request ports.LiveRecordRequest,
	onSegment func(context.Context, domain.LiveSegment) error,
) (ports.LiveRecordResult, error) {
	return r.record(ctx, request, onSegment, defaultLiveLimits())
}

func (r *Runner) record(
	ctx context.Context,
	request ports.LiveRecordRequest,
	onSegment func(context.Context, domain.LiveSegment) error,
	limits liveLimits,
) (ports.LiveRecordResult, error) {
	if err := validateLiveRequest(request); err != nil {
		return ports.LiveRecordResult{}, err
	}
	rec, err := newLiveRecorder(r, request, limits)
	if err != nil {
		return ports.LiveRecordResult{}, err
	}
	defer rec.close()
	if err := errors.Join(rec.noteOver(), rec.recover(ctx)); err != nil {
		return ports.LiveRecordResult{}, err
	}
	queue := newLiveQueue(rec, onSegment)
	go queue.run(ctx)
	chat := newLiveChat(rec)
	ended, err := rec.loop(ctx, queue, chat)
	if err == nil && ended {
		// Saved before the last segments are handed over: a failure there must
		// not make the next call record a finished stream again.
		err = rec.ledger.update(func(s *liveState) { s.Ended = true })
	}
	if queueErr := queue.finish(); !errors.Is(err, queueErr) {
		err = errors.Join(err, queueErr)
	}
	chat.stop(err == nil && ended)
	if reportErr := rec.writeReport(); reportErr != nil {
		rec.log.Warn("the recording has no report about its gaps", "error", reportErr)
	}
	if err != nil {
		return ports.LiveRecordResult{}, err
	}
	return rec.result(ended)
}

var _ ports.LiveRecorder = (*Runner)(nil)
