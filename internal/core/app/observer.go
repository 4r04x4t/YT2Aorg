package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// ObserverReport summarizes one automatic channel scan.
type ObserverReport struct {
	Checked int
	Queued  int
	Skipped int
	Changes int
}

var errObserverCooldown = errors.New("observer site cooldown unavailable")

// Observer discovers new public videos, applies schedule and daily limits, and
// enqueues durable jobs. It never downloads media itself.
type Observer struct {
	Channels ports.ChannelStore
	Jobs     ports.JobStore
	Feed     ports.ChannelFeed
	Resolver ports.Resolver
	Archive  ports.Archive
	Fetch    domain.FetchOptions
	Cooldown *SiteCooldown

	Now   func() time.Time
	Wait  func(context.Context, time.Duration) error
	OnErr func(error)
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
	now := o.now()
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
			return report, fmt.Errorf("list observed channels: %w", err)
		}
		for _, channel := range channels {
			if channel.NextCheck.After(now) {
				continue
			}
			paused, err := o.sitePaused(ctx, channel.URL)
			if err != nil {
				return report, errors.Join(scanErr, fmt.Errorf("channel %s cooldown: %w", channel.ID, err))
			}
			if paused {
				continue
			}
			quiet, until, err := channelCheckTime(channel, now)
			if err != nil {
				scanErr = errors.Join(scanErr, fmt.Errorf("channel %s: %w", channel.ID, err))
				continue
			}
			if quiet {
				channel.NextCheck = until
				scanErr = errors.Join(scanErr, o.Channels.UpsertChannel(ctx, channel))
				continue
			}
			channelReport, err := o.scanChannel(ctx, channel, now)
			report.Checked++
			report.Queued += channelReport.Queued
			report.Skipped += channelReport.Skipped
			report.Changes += channelReport.Changes
			scanErr = errors.Join(scanErr, err)
			if errors.Is(err, errObserverCooldown) {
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

func (o *Observer) scanChannel(
	ctx context.Context,
	channel domain.Channel,
	now time.Time,
) (ObserverReport, error) {
	resetDaily(&channel, now)
	items, feedETag, feedModified, err := o.channelItems(ctx, channel)
	if errors.Is(err, domain.ErrBotCheck) {
		err = errors.Join(err, o.pauseSite(ctx, channel.URL))
	}
	next, scheduleErr := nextChannelCheck(channel, now)
	channel.LastChecked = now
	channel.NextCheck = next
	err = errors.Join(err, scheduleErr)
	saveErr := o.Channels.UpsertChannel(ctx, channel)
	if err != nil || saveErr != nil {
		return ObserverReport{}, errors.Join(err, saveErr)
	}

	var report ObserverReport
	var retry bool
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		key := item.ID
		if key == "" {
			key = item.URL
		}
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		result, processErr := o.processItem(ctx, &channel, item)
		if processErr != nil {
			err = errors.Join(err, fmt.Errorf("observe %s: %w", key, processErr))
			if errors.Is(processErr, domain.ErrBotCheck) || errors.Is(processErr, errObserverCooldown) {
				break
			}
			continue
		}
		report.Queued += result.queued
		report.Skipped += result.skipped
		report.Changes += result.changed
		retry = retry || result.retry
	}
	if err == nil && !retry {
		channel.FeedETag = feedETag
		channel.FeedLastModified = feedModified
	}
	return report, errors.Join(err, o.Channels.UpsertChannel(ctx, channel))
}

func (o *Observer) sitePaused(ctx context.Context, raw string) (bool, error) {
	dispatcher := Dispatcher{Store: o.Jobs, Cooldown: o.Cooldown, Now: o.Now}
	until, paused, err := dispatcher.durablePausedUntil(ctx, raw)
	return paused && until.After(o.now()), err
}

func (o *Observer) pauseSite(ctx context.Context, raw string) error {
	key, until := siteKey(raw), o.now().Add(defaultSiteCooldown)
	if o.Cooldown != nil {
		o.Cooldown.pause(key, until)
	}
	store, ok := o.Jobs.(siteCooldownStore)
	if !ok {
		if o.Cooldown != nil {
			return nil
		}
		return fmt.Errorf("%w: no cooldown storage is configured", errObserverCooldown)
	}
	if err := store.PauseSite(ctx, key, until); err != nil {
		return fmt.Errorf("%w: persist site cooldown: %w", errObserverCooldown, err)
	}
	return nil
}

func (o *Observer) channelItems(
	ctx context.Context,
	channel domain.Channel,
) ([]ports.ChannelFeedItem, string, string, error) {
	items := []ports.ChannelFeedItem{}
	etag, modified := channel.FeedETag, channel.FeedLastModified
	if o.Feed != nil && channelIDURL(channel.ID) {
		feed, err := o.Feed.Fetch(ctx, channel, etag, modified)
		if err == nil {
			etag, modified = feed.ETag, feed.LastModified
			if !feed.NotModified {
				items = append(items, feed.Items...)
			}
		} else if !errors.Is(err, domain.ErrUnsupportedURL) {
			return nil, etag, modified, err
		}
	}
	if channel.Options.Backfill || o.Feed == nil || !channelIDURL(channel.ID) {
		entries, err := o.backfillEntries(ctx, channel)
		if err != nil {
			return nil, etag, modified, err
		}
		for _, entry := range entries {
			items = append(items, ports.ChannelFeedItem{
				ID: entry.ID, URL: entry.URL, Title: entry.Title,
			})
		}
	}
	return items, etag, modified, nil
}

func (o *Observer) backfillEntries(
	ctx context.Context,
	channel domain.Channel,
) ([]ports.Entry, error) {
	target, err := links.Parse(channel.URL)
	if err != nil {
		return nil, err
	}
	sections := make([]links.Section, 0, len(channel.Options.Sections))
	for _, name := range channel.Options.Sections {
		section, ok := links.ParseSection(name)
		if ok {
			sections = append(sections, section)
		}
	}
	urls := links.SectionURLs(target, sections)
	if len(urls) == 0 {
		urls = []string{channel.URL}
	}
	var entries []ports.Entry
	seen := make(map[string]bool)
	for _, url := range urls {
		found, err := o.Resolver.Entries(ctx, url, o.Fetch)
		if err != nil {
			return nil, err
		}
		for _, entry := range found {
			key := entry.Extractor + "\x00" + entry.ID
			if !seen[key] {
				seen[key] = true
				entries = append(entries, entry)
			}
		}
	}
	return entries, nil
}

type observerItemResult struct {
	queued  int
	skipped int
	changed int
	retry   bool
}

func (o *Observer) processItem(
	ctx context.Context,
	channel *domain.Channel,
	item ports.ChannelFeedItem,
) (observerItemResult, error) {
	youtubeURL, err := youtubeObservationURL(channel.ID, item.ID)
	if err != nil {
		return observerItemResult{}, err
	}
	if youtubeURL != "" {
		item.URL = youtubeURL
	}
	info, paused, err := o.probeItem(ctx, item.URL)
	if err != nil {
		return observerItemResult{}, err
	}
	if paused {
		return observerItemResult{skipped: 1, retry: true}, nil
	}
	if youtubeURL != "" {
		if info.ID != item.ID || !strings.EqualFold(info.Extractor, "youtube") {
			return observerItemResult{}, errors.New("YouTube probe identity does not match the observed video")
		}
		info.WebpageURL = youtubeURL
	}
	if info.ID == "" {
		info.ID = item.ID
	}
	if info.Title == "" {
		info.Title = item.Title
	}
	observation := domain.ChannelObservation{
		ChannelID: channel.ID, VideoID: info.ID, URL: info.WebpageURL,
		Title: info.Title, Availability: info.Availability, PublishedAt: item.PublishedAt,
	}
	known, err := o.Channels.GetObservation(ctx, channel.ID, info.ID)
	knownBefore := err == nil
	if err != nil && !errors.Is(err, domain.ErrObservationNotFound) {
		return observerItemResult{}, err
	}
	changed := !knownBefore || observationChanged(known, observation)
	if knownBefore && !changed {
		return observerItemResult{skipped: 1}, nil
	}
	return o.processChangedItem(ctx, channel, item, info, observation, changed)
}

func (o *Observer) probeItem(ctx context.Context, raw string) (domain.Info, bool, error) {
	paused, err := o.sitePaused(ctx, raw)
	if err != nil {
		return domain.Info{}, false, fmt.Errorf("%w: %w", errObserverCooldown, err)
	}
	if paused {
		return domain.Info{}, true, nil
	}
	info, err := o.Resolver.Probe(ctx, raw, o.Fetch)
	if errors.Is(err, domain.ErrBotCheck) {
		err = errors.Join(err, o.pauseSite(ctx, raw))
	}
	return info, false, err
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

func (o *Observer) processChangedItem(
	ctx context.Context,
	channel *domain.Channel,
	item ports.ChannelFeedItem,
	info domain.Info,
	observation domain.ChannelObservation,
	changed bool,
) (observerItemResult, error) {
	if observerUnavailable(info) {
		_, recordErr := o.Channels.UpsertObservation(ctx, observation)
		return observerItemResult{skipped: 1, changed: boolValue(changed)}, recordErr
	}
	existing, found, err := o.Archive.Find(ctx, info)
	if err != nil {
		return observerItemResult{}, err
	}
	if found && existing.HasMedia {
		_, recordErr := o.Channels.UpsertObservation(ctx, observation)
		return observerItemResult{skipped: 1, changed: boolValue(changed)}, recordErr
	}
	size, err := estimatedObserverBytes(info)
	if err != nil {
		return observerItemResult{}, err
	}
	if channel.DailyByteCount < 0 {
		return observerItemResult{}, errors.New("channel daily byte count is negative")
	}
	if channel.Options.DailyBytes > 0 && size == 0 {
		return observerItemResult{}, errors.New("channel daily byte limit requires a size estimate")
	}
	if !observerQuotaAvailable(channel, size) {
		return observerItemResult{skipped: 1, changed: boolValue(changed), retry: true}, nil
	}
	_, err = o.Jobs.Enqueue(ctx, domain.Job{
		URL: info.WebpageURL,
		Options: domain.JobOptions{
			Collection: channel.Collection,
			Fetch:      o.Fetch,
			Chat:       channel.Options.Chat,
		},
		Kind:      observerJobKind(info),
		UserID:    channel.UserID,
		ChatID:    channel.ChatID,
		NotBefore: maxTime(o.now(), item.PublishedAt.Add(channel.Options.Delay)),
	})
	if err != nil {
		return observerItemResult{}, err
	}
	channel.DailyVideoCount++
	if size > math.MaxInt64-channel.DailyByteCount {
		channel.DailyByteCount = math.MaxInt64
	} else {
		channel.DailyByteCount += size
	}
	_, err = o.Channels.UpsertObservation(ctx, observation)
	return observerItemResult{queued: 1, changed: boolValue(changed)}, err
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
		return now.Add(15 * time.Minute), nil
	}
}

func channelIDURL(id string) bool {
	return strings.HasPrefix(id, "UC") && len(id) == len("UC0000000000000000000000")
}

func observerUnavailable(info domain.Info) bool {
	switch info.Availability {
	case "subscriber_only", "premium_only", "needs_auth", "private", "unavailable":
		return true
	default:
		return false
	}
}

func observerJobKind(info domain.Info) domain.JobKind {
	switch info.LiveStatus {
	case "is_live", "is_upcoming":
		return domain.JobLive
	default:
		return domain.JobVideo
	}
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

func maxTime(values ...time.Time) time.Time {
	var maximum time.Time
	for _, value := range values {
		if value.After(maximum) {
			maximum = value
		}
	}
	return maximum
}

func boolValue(changed bool) int {
	if changed {
		return 1
	}
	return 0
}

func observationChanged(previous, next domain.ChannelObservation) bool {
	return previous.URL != next.URL || previous.Title != next.Title ||
		previous.Availability != next.Availability ||
		!previous.PublishedAt.Equal(next.PublishedAt)
}
