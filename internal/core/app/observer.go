package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// observerMaxProbes bounds the metadata requests of one channel check, so
	// that a backfill neither floods the site nor starves the other channels.
	observerMaxProbes    = 25
	observerListTimeout  = 15 * time.Minute
	observerProbeTimeout = 2 * time.Minute
	// observerSaveTimeout bounds writes that must survive a shutdown.
	observerSaveTimeout = 5 * time.Second
	// observerSlowPause is the shortest wait after a listing that timed out, and
	// the longest after a feed that could not be read.
	observerSlowPause = time.Hour
)

// ObserverReport summarizes one automatic channel scan.
type ObserverReport struct {
	// Checked counts the channels that were due.
	Checked int
	// Queued counts the jobs that were created.
	Queued int
	// Skipped counts the videos that needed no new job.
	Skipped int
	// Changes counts known videos whose availability changed.
	Changes int
}

func (r *ObserverReport) add(other ObserverReport) {
	r.Checked += other.Checked
	r.Queued += other.Queued
	r.Skipped += other.Skipped
	r.Changes += other.Changes
}

var errObserverCooldown = errors.New("observer site cooldown unavailable")

// Observer discovers new public videos, applies schedule and daily limits, and
// enqueues durable jobs. It never downloads media itself.
//
// Every discovered video gets a row in the channel's ledger before the feed or
// listing that named it is forgotten; see channelScan for what happens next.
type Observer struct {
	Channels ports.ChannelStore
	Jobs     ports.JobStore
	Feed     ports.ChannelFeed
	Resolver ports.Resolver
	Archive  ports.Archive
	// Archived finds the waiting videos that archive.org has, before their site is
	// asked about them. Its Items tell which part of an address is public.
	Archived ArchivedVideos
	Fetch    domain.FetchOptions
	// Comments and Chat apply to channels without settings of their own.
	Comments domain.CommentOptions
	Chat     domain.ChatMode
	Cooldown *SiteCooldown
	// Routes, when set, tells after a bot check whether another route is left.
	Routes SiteRoutes
	// Pacer and Pause keep the pause between two videos. The dispatchers share
	// them, so that looks and downloads keep it from each other.
	Pacer *SitePacer
	Pause func(context.Context) error
	// Pauses tells the users of waiting jobs when the observer pauses a site.
	Pauses *PauseNotices
	// Access finds the login sessions of a channel's owner, see Archiver.Access.
	Access *access.Guard
	// URLPolicy, when set, refuses private network addresses for sources that
	// were added by a bot user. YouTube addresses are built by the observer and
	// sources added on the command line are the operator's own choice.
	URLPolicy interface {
		Validate(ctx context.Context, url string, admin bool) error
	}
	// MaxProbes, ListTimeout and ProbeTimeout replace the default limits.
	MaxProbes    int
	ListTimeout  time.Duration
	ProbeTimeout time.Duration

	Now   func() time.Time
	Wait  func(context.Context, time.Duration) error
	OnErr func(error)
	// OnTrouble tells the user of a channel that its checks fail again and again.
	OnTrouble func(ctx context.Context, channel domain.Channel, health ChannelHealth) error

	botChecks map[string]botCheckStreak
	// searchedAt is when the archive did not have the video at an address.
	searchedAt map[string]time.Time
}

// botCheckStreak counts the bot checks of one site that follow each other.
type botCheckStreak struct {
	count int
	until time.Time
}

// Run scans due channels until ctx ends. Recoverable feed or resolver errors
// are reported to OnErr and the next scheduled scan continues.
func (o *Observer) Run(ctx context.Context, poll time.Duration) error {
	for {
		_, err := o.Scan(ctx)
		if err != nil {
			if o.OnErr == nil {
				return err
			}
			o.OnErr(err)
		}
		if poll <= 0 {
			poll = time.Minute
		}
		if err := o.wait(ctx, poll); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
}

// Scan processes every due, automatic and unpaused channel once.
func (o *Observer) Scan(ctx context.Context) (ObserverReport, error) {
	if err := o.validate(); err != nil {
		return ObserverReport{}, err
	}
	var (
		report  ObserverReport
		scanErr error
	)
	for offset := 0; ; {
		channels, err := o.Channels.ListChannels(ctx, domain.ChannelFilter{
			AutoOnly:      true,
			ExcludePaused: true,
		}, domain.ChannelPage{Limit: 200, Offset: offset})
		if err != nil {
			return report, errors.Join(scanErr, fmt.Errorf("list observed channels: %w", err))
		}
		for _, channel := range channels {
			if channel.NextCheck.After(o.now()) {
				continue
			}
			channelReport, err := o.checkChannel(ctx, channel.ID)
			report.add(channelReport)
			if err != nil {
				scanErr = errors.Join(scanErr, fmt.Errorf("channel %s: %w", channel.ID, err))
			}
			if errors.Is(err, errObserverCooldown) || ctx.Err() != nil {
				return report, scanErr
			}
		}
		if len(channels) < 200 {
			break
		}
		offset += len(channels)
	}
	return report, scanErr
}

// checkChannel scans one channel if it is still due. It reads the row again,
// because the channels before it may have taken a long time.
func (o *Observer) checkChannel(ctx context.Context, id string) (ObserverReport, error) {
	channel, err := o.Channels.GetChannel(ctx, id)
	if errors.Is(err, domain.ErrChannelNotFound) {
		return ObserverReport{}, nil
	}
	if err != nil {
		return ObserverReport{}, err
	}
	now := o.now()
	if channel.Paused || !channel.Auto || channel.NextCheck.After(now) {
		return ObserverReport{}, nil
	}
	paused, err := o.sitePaused(ctx, channel.URL)
	if err != nil {
		return ObserverReport{}, fmt.Errorf("%w: %w", errObserverCooldown, err)
	}
	if paused {
		return ObserverReport{}, nil
	}
	scan := newChannelScan(o, channel)
	quiet, until, err := channelCheckTime(channel, now)
	if err != nil {
		return ObserverReport{}, err
	}
	if quiet {
		scan.channel.NextCheck = until
		return ObserverReport{}, scan.save(ctx)
	}
	return scan.run(ctx, now)
}

func (o *Observer) sitePaused(ctx context.Context, raw string) (bool, error) {
	dispatcher := Dispatcher{Store: o.Jobs, Cooldown: o.Cooldown, Now: o.Now}
	until, paused, err := dispatcher.durablePausedUntil(ctx, raw)
	return paused && until.After(o.now()), err
}

// pauseSite stops all requests to the site after a bot check, for the downloads
// too. The pause doubles each time another check follows within a day of the
// last pause. The count is kept in memory: after a restart it starts again.
func (o *Observer) pauseSite(ctx context.Context, raw string) error {
	key, now := siteKey(raw), o.now()
	streak := o.botChecks[key]
	if now.After(streak.until.Add(24 * time.Hour)) {
		streak.count = 0
	}
	delay := min(siteRest(key)<<min(streak.count, 10), maxSiteCooldown)
	until, free := afterBotCheck(ctx, o.Routes, nil, raw, now.Add(delay))
	if free {
		return nil // the next check takes the other route
	}
	streak.count++
	streak.until = until
	if o.botChecks == nil {
		o.botChecks = make(map[string]botCheckStreak)
	}
	o.botChecks[key] = streak
	if o.Cooldown != nil {
		o.Cooldown.pause(key, streak.until)
	}
	defer o.Pauses.paused(ctx, key, streak.until)
	store, ok := o.Jobs.(siteCooldownStore)
	if !ok {
		if o.Cooldown != nil {
			return nil
		}
		return fmt.Errorf("%w: no cooldown storage is configured", errObserverCooldown)
	}
	if err := store.PauseSite(ctx, key, streak.until); err != nil {
		return fmt.Errorf("%w: persist site cooldown: %w", errObserverCooldown, err)
	}
	return nil
}

func (o *Observer) validate() error {
	switch {
	case o.Channels == nil:
		return errors.New("observer channel store is nil")
	case o.Jobs == nil:
		return errors.New("observer job store is nil")
	case o.Resolver == nil:
		return errors.New("observer resolver is nil")
	case o.Archive == nil:
		return errors.New("observer archive is nil")
	case o.Archived.Items == nil:
		return errors.New("observer item factory is nil")
	default:
		return nil
	}
}

func (o *Observer) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o *Observer) wait(ctx context.Context, delay time.Duration) error {
	if o.Wait != nil {
		return o.Wait(ctx, delay)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// observerRequest runs one request to a site with its own deadline. Data that keeps
// trickling in never triggers yt-dlp's socket timeout, and all channels share
// one goroutine.
func observerRequest[T any](
	ctx context.Context,
	limit time.Duration,
	request func(context.Context) (T, error),
) (T, error) {
	limitedCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	result, err := request(limitedCtx)
	if err != nil && ctx.Err() == nil && errors.Is(limitedCtx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("no result within %s: %w", limit, errors.Join(context.DeadlineExceeded, err))
	}
	return result, err
}

func resetDaily(channel *domain.Channel, now time.Time) {
	date := now.Format(time.DateOnly)
	if channel.DailyDate != date {
		channel.DailyDate = date
		channel.DailyVideoCount = 0
		channel.DailyByteCount = 0
	}
}

func nextChannelCheck(channel domain.Channel, now time.Time) (time.Time, error) {
	switch {
	case channel.Options.Interval > 0:
		return now.Add(channel.Options.Interval), nil
	case channel.Options.Cron != "":
		return nextCron(now, channel.Options.Cron)
	default:
		return now.Add(defaultChannelInterval), nil
	}
}

func channelIDURL(id string) bool {
	return strings.HasPrefix(id, "UC") && len(id) == len("UC0000000000000000000000")
}

func observerQuotaAvailable(channel *domain.Channel, bytes int64) bool {
	if channel.Options.DailyVideos > 0 &&
		channel.DailyVideoCount >= channel.Options.DailyVideos {
		return false
	}
	return channel.Options.DailyBytes <= 0 ||
		channel.DailyByteCount <= channel.Options.DailyBytes &&
			bytes <= channel.Options.DailyBytes-channel.DailyByteCount
}

func estimatedObserverBytes(info domain.Info) (int64, error) {
	size, err := info.EstimatedSize()
	if err != nil {
		return 0, err
	}
	if size <= 0 {
		return 0, nil
	}
	if size > (1<<63-1)/2 {
		return 0, fmt.Errorf("%w: estimated transfer exceeds supported range", domain.ErrInvalidInfo)
	}
	return size * 2, nil
}

// countDaily charges one new job to the channel's daily limits.
func countDaily(channel *domain.Channel, size int64) {
	channel.DailyVideoCount++
	if size > math.MaxInt64-channel.DailyByteCount {
		channel.DailyByteCount = math.MaxInt64
	} else {
		channel.DailyByteCount += size
	}
}

func earlierTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func maxTime(values ...time.Time) time.Time {
	var maximum time.Time
	for _, value := range values {
		if value.After(maximum) {
			maximum = value
		}
	}
	return maximum
}
