package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const observerShortsURL = "https://www.youtube.com/shorts/"

// channelScan is one check of one channel. It has two steps:
//
//  1. Discovery stores every video the feed or a listing names in the ledger
//     (the channel's observations). Known videos cost no request.
//  2. A look at a video asks the site about it and either creates a job, or
//     records why there is none, or leaves the video open for a later look. The
//     number of looks per check is bounded; the rest waits in the ledger.
//
// The user's commands may change or remove the channel at any time. The scan
// reads the row again before and after every request and before every job, and
// writes only the columns that belong to it.
type channelScan struct {
	observer *Observer
	channel  domain.Channel
	// nextSeen is the next check time last known to be stored.
	nextSeen time.Time
	// regular is the next check by the schedule. Until this check has done its
	// part, an earlier one is stored; see nextCheck.
	regular time.Time
	report  ObserverReport
	// feed reports that this source has a feed of new uploads.
	feed bool
	// probes is how many videos may still be looked at.
	probes int
	looked map[string]bool
	// began is when the check started.
	began time.Time
	// searched holds the videos that this check has looked for in the archive, and
	// held those that it has.
	searched, held map[string]bool
	// more reports that open videos were left because probes ran out.
	more bool
	// misses counts the videos that did not fit into the rest of the day's bytes.
	misses int
	// slow reports a listing that ran into its time limit.
	slow bool
	// feedFailed reports that the new uploads could not be read.
	feedFailed bool
	// stop ends the scan early: the channel was paused or removed, the site
	// asked for a bot check, quiet hours began or the server stops.
	stop bool
	// quiet reports that quiet hours were the reason.
	quiet bool
	// gone reports that the channel this scan started with no longer exists.
	gone bool
	// mayArchive tells for the videos that were looked at whether the rules for
	// closed videos allow a job. reachable is when that may have changed last.
	mayArchive map[string]bool
	reachable  time.Time
	// twitch is set for a Twitch channel only.
	twitch *twitchScan
}

func newChannelScan(o *Observer, channel domain.Channel) *channelScan {
	probes := o.MaxProbes
	if probes <= 0 {
		probes = observerMaxProbes
	}
	return &channelScan{
		observer: o, channel: channel, nextSeen: channel.NextCheck,
		probes: probes, looked: make(map[string]bool), mayArchive: make(map[string]bool), began: o.now(),
		searched: make(map[string]bool), held: make(map[string]bool), twitch: newTwitchScan(channel),
	}
}

func (s *channelScan) run(ctx context.Context, now time.Time) (ObserverReport, error) {
	s.report.Checked = 1
	next, err := nextChannelCheck(s.channel, now)
	if err != nil {
		next = now.Add(defaultChannelInterval)
	}
	resetDaily(&s.channel, now)
	s.regular = next
	// Saved before the first request, so that a source that stops the server is
	// not due again at every poll. It is due soon, though: uploads that this
	// check has not stored yet may have left the feed by the next regular one.
	s.channel.LastChecked, s.channel.NextCheck = now, earlierTime(next, now.Add(defaultChannelInterval))
	if saveErr := s.save(ctx); saveErr != nil {
		return s.report, errors.Join(err, saveErr)
	}
	err = errors.Join(err, s.readFeed(ctx))
	if s.twitch == nil { // the lists of Twitch say what to do with its videos
		err = errors.Join(err, s.lookAtVideos(ctx))
	}
	listed, listErr := s.listSections(ctx)
	err = errors.Join(err, listErr)
	if listed || s.twitch != nil {
		err = errors.Join(err, s.lookAtVideos(ctx))
	}
	if ctx.Err() != nil {
		err = nil // the server stops; open videos stay in the ledger
	}
	s.channel.NextCheck = s.nextCheck(ctx, now)
	return s.report, errors.Join(err, s.save(ctx))
}

// nextCheck returns when to check the channel again: by its schedule when this
// check, which began at now, has done its part, and earlier otherwise.
func (s *channelScan) nextCheck(ctx context.Context, now time.Time) time.Time {
	switch {
	case ctx.Err() != nil:
		return now // the server stops; the check is repeated when it is back
	case s.quiet:
		return s.regular
	case s.slow:
		return maxTime(s.regular, now.Add(observerSlowPause))
	case s.stop, s.more:
		return earlierTime(s.regular, now.Add(defaultChannelInterval))
	case s.feedFailed:
		return earlierTime(s.regular, now.Add(observerSlowPause))
	default:
		return s.regular
	}
}

// save stores the scan state. It also runs during a shutdown, or the daily
// counters would forget jobs that already exist.
func (s *channelScan) save(ctx context.Context) error {
	if s.gone {
		return nil
	}
	ctx, cancel := observerSaveContext(ctx)
	defer cancel()
	err := s.observer.Channels.UpdateChannelScan(ctx, s.channel, s.nextSeen)
	if errors.Is(err, domain.ErrChannelNotFound) {
		s.stop, s.gone = true, true
		return nil
	}
	if err == nil {
		s.nextSeen = s.channel.NextCheck
	}
	return err
}

func observerSaveContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), observerSaveTimeout)
}

// reload takes over what a command changed since the scan started.
func (s *channelScan) reload(ctx context.Context) error {
	current, err := s.observer.Channels.GetChannel(ctx, s.channel.ID)
	if errors.Is(err, domain.ErrChannelNotFound) ||
		err == nil && !current.CreatedAt.Equal(s.channel.CreatedAt) {
		s.stop, s.gone = true, true
		return nil
	}
	if err != nil {
		s.stop = true
		return err
	}
	if current.Paused || !current.Auto {
		s.stop = true
		return nil
	}
	if current.NextCheck.Equal(s.nextSeen) {
		current.NextCheck = s.channel.NextCheck
	} else {
		s.nextSeen, s.regular = current.NextCheck, current.NextCheck // the schedule was changed
	}
	current.FeedETag, current.FeedLastModified = s.channel.FeedETag, s.channel.FeedLastModified
	current.LastChecked, current.DailyDate = s.channel.LastChecked, s.channel.DailyDate
	current.DailyVideoCount, current.DailyByteCount = s.channel.DailyVideoCount, s.channel.DailyByteCount
	s.channel = current
	return nil
}

// ready reports whether the next request to url may be sent now.
func (s *channelScan) ready(ctx context.Context, url string) (bool, error) {
	if s.stop || ctx.Err() != nil {
		s.stop = true
		return false, nil
	}
	if err := s.reload(ctx); err != nil || s.stop {
		return false, err
	}
	quiet, until, err := channelCheckTime(s.channel, s.observer.now())
	if err != nil || quiet {
		s.stop = true
		if quiet {
			s.quiet, s.regular = true, until
		}
		return false, err
	}
	paused, err := s.observer.sitePaused(ctx, url)
	if err != nil {
		s.stop = true
		return false, fmt.Errorf("%w: %w", errObserverCooldown, err)
	}
	// Nothing is left to ask while the channel's own site is paused.
	s.stop = paused && siteKey(url) == siteKey(s.channel.URL)
	return !paused, nil
}

// failed handles the error of a request: a bot check pauses the whole site, and without a
// route every other request would fail, too. That says nothing about the channel.
func (s *channelScan) failed(ctx context.Context, url string, err error) error {
	s.stop = s.stop || ctx.Err() != nil || errors.Is(err, domain.ErrRouteDown)
	if errors.Is(err, domain.ErrBotCheck) {
		s.stop = true
		return errors.Join(err, s.observer.pauseSite(ctx, url))
	}
	return err
}

// allowed applies the bot's address policy to a source a bot user added. The
// role of that user is not known here, so only the address is checked.
func (s *channelScan) allowed(ctx context.Context, url string) error {
	if s.observer.URLPolicy == nil || s.channel.UserID == 0 || channelIDURL(s.channel.ID) {
		return nil
	}
	_, err := observerRequest(ctx, s.observer.probeTimeout(), func(ctx context.Context) (struct{}, error) {
		return struct{}{}, s.observer.URLPolicy.Validate(ctx, url, true)
	})
	return err
}

// answered is called when a request returns. It took a while, so what a command
// changed meanwhile counts for all that is done with the answer.
func (s *channelScan) answered(ctx context.Context, url string, err error) error {
	if err != nil {
		err = s.failed(ctx, url, err)
	}
	if s.stop {
		return err
	}
	return errors.Join(err, s.reload(ctx))
}

// readFeed stores the videos of the conditional feed and then its validators.
func (s *channelScan) readFeed(ctx context.Context) error {
	if s.observer.Feed == nil || !channelIDURL(s.channel.ID) {
		return nil
	}
	s.feed = true
	if ok, err := s.ready(ctx, s.channel.URL); !ok {
		return err
	}
	feed, err := s.observer.Feed.Fetch(ctx, s.channel, s.channel.FeedETag, s.channel.FeedLastModified)
	if errors.Is(err, domain.ErrUnsupportedURL) {
		s.feed = false
		return nil
	}
	s.feedFailed = err != nil
	if err := s.answered(ctx, s.channel.URL, err); err != nil || s.stop {
		return err
	}
	var itemErr error
	if !feed.NotModified {
		items, err := s.usableItems(feed.Items, true)
		itemErr = errors.Join(err, s.rename(ctx, feed.Title))
		if err := s.store(ctx, items); err != nil || s.stop {
			return errors.Join(itemErr, err)
		}
	}
	s.channel.FeedETag, s.channel.FeedLastModified = feed.ETag, feed.LastModified
	return errors.Join(itemErr, s.save(ctx))
}

// usableItems replaces YouTube addresses with canonical ones and drops Shorts
// from the feed when they are not selected. Only the feed can tell them apart.
func (s *channelScan) usableItems(items []ports.ChannelFeedItem, feed bool) ([]ports.ChannelFeedItem, error) {
	var err error
	usable := make([]ports.ChannelFeedItem, 0, len(items))
	for _, item := range items {
		canonical, itemErr := youtubeObservationURL(s.channel.ID, item.ID)
		if itemErr != nil {
			err = errors.Join(err, fmt.Errorf("observe %q: %w", item.ID, itemErr))
			continue
		}
		if canonical != "" {
			short := feed && strings.HasPrefix(item.URL, observerShortsURL)
			if short && !sectionSelected(s.channel, links.SectionShorts) {
				continue
			}
			item.URL = canonical
			if short {
				item.URL = observerShortsURL + item.ID
			}
		}
		if item.ID != "" || item.URL != "" {
			usable = append(usable, item)
		}
	}
	return usable, err
}

func (s *channelScan) store(ctx context.Context, items []ports.ChannelFeedItem, reopen ...string) error {
	settled, err := s.observer.Channels.AddPendingChannelItems(ctx, s.channel, items, reopen...)
	s.report.Skipped += settled
	if errors.Is(err, domain.ErrChannelNotFound) {
		s.stop, s.gone = true, true
		return nil
	}
	if err != nil {
		s.stop = true
	}
	return err
}

func youtubeObservationURL(channelID, videoID string) (string, error) {
	if !channelIDURL(channelID) {
		return "", nil
	}
	target, err := links.Parse(videoID)
	if err != nil || target.Kind != links.KindVideo || target.VideoID != videoID {
		return "", errors.New("YouTube observation has an invalid video ID")
	}
	return target.Canonical, nil
}

func (o *Observer) listTimeout() time.Duration {
	if o.ListTimeout > 0 {
		return o.ListTimeout
	}
	return observerListTimeout
}

func (o *Observer) probeTimeout() time.Duration {
	if o.ProbeTimeout > 0 {
		return o.ProbeTimeout
	}
	return observerProbeTimeout
}
