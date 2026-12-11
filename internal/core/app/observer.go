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

// ObserverReport summarizes one automatic channel scan.
type ObserverReport struct {
	Checked int
	Queued  int
	Skipped int
	Changes int
}

var (
	errSiteCooldownUnavailable = errors.New("site cooldown unavailable")
	errSiteCooling             = errors.New("site cooldown active")
)

const backfillInterval = 24 * time.Hour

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
	// FetchForChannel selects ephemeral credentials for one channel scan.
	FetchForChannel func(context.Context, domain.Channel, domain.FetchOptions) (domain.FetchOptions, error)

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
				scanErr = errors.Join(scanErr, fmt.Errorf("channel %s cooldown: %w", channel.ID, err))
				continue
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
				scanErr = errors.Join(scanErr, o.Channels.UpdateChannelScan(ctx, channel))
				continue
			}
			channelReport, err := o.scanChannel(ctx, channel, now)
			report.Checked++
			report.Queued += channelReport.Queued
			report.Skipped += channelReport.Skipped
			report.Changes += channelReport.Changes
			scanErr = errors.Join(scanErr, err)
			if errors.Is(err, errSiteCooldownUnavailable) {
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
	fetch := o.Fetch
	if o.FetchForChannel != nil {
		var err error
		fetch, err = o.FetchForChannel(ctx, channel, fetch)
		if err != nil {
			return ObserverReport{}, fmt.Errorf("select channel access: %w", err)
		}
	}
	items, feedETag, feedModified, err := o.channelItems(ctx, channel, fetch)
	if errors.Is(err, domain.ErrBotCheck) {
		return ObserverReport{}, errors.Join(err, o.pauseSite(ctx, channel.URL))
	}
	if errors.Is(err, errSiteCooling) {
		return ObserverReport{}, nil
	}
	if err == nil {
		if err := o.Channels.AddPendingChannelItems(ctx, channel, items); err != nil {
			return ObserverReport{}, err
		}
		channel.FeedETag = feedETag
		channel.FeedLastModified = feedModified
	}
	next, scheduleErr := nextChannelCheck(channel, now)
	channel.LastChecked = now
	channel.NextCheck = next
	err = errors.Join(err, scheduleErr)
	saveErr := o.Channels.UpdateChannelScan(ctx, channel)
	if saveErr != nil {
		return ObserverReport{}, errors.Join(err, saveErr)
	}
	report, pendingErr := o.processPendingItems(ctx, &channel, fetch)
	return report, errors.Join(err, pendingErr, o.Channels.UpdateChannelScan(ctx, channel))
}

func (o *Observer) processPendingItems(
	ctx context.Context,
	channel *domain.Channel,
	fetch domain.FetchOptions,
) (ObserverReport, error) {
	var report ObserverReport
	var err error
	var afterSequence int64
	for {
		pending, pendingErr := o.Channels.ListPendingChannelItems(ctx, channel.ID, afterSequence)
		if pendingErr != nil {
			return report, errors.Join(err, pendingErr)
		}
		if len(pending) == 0 {
			break
		}
		for _, entry := range pending {
			afterSequence = entry.Sequence
			item := entry.Item
			paused, pauseErr := o.sitePaused(ctx, item.URL)
			if pauseErr != nil {
				return report, errors.Join(err, pauseErr)
			}
			if paused {
				continue
			}
			result, processErr := o.processItem(ctx, channel, item, fetch)
			if processErr != nil {
				err = errors.Join(err, fmt.Errorf("observe %s: %w", item.Key(), processErr))
				if errors.Is(processErr, domain.ErrBotCheck) {
					return report, errors.Join(err, o.pauseSite(ctx, item.URL))
				}
				continue
			}
			report.Queued += result.queued
			report.Skipped += result.skipped
			report.Changes += result.changed
			if !result.deferred {
				err = errors.Join(err, o.Channels.RemovePendingChannelItem(ctx, *channel, item))
			}
		}
	}
	return report, err
}

func (o *Observer) sitePaused(ctx context.Context, raw string) (bool, error) {
	key := siteKey(raw)
	if o.Cooldown != nil {
		if until, ok := o.Cooldown.paused(key); ok && until.After(o.now()) {
			return true, nil
		}
	}
	store, ok := o.Jobs.(siteCooldownStore)
	if !ok {
		return false, nil
	}
	until, ok, err := store.PausedUntil(ctx, key)
	if err != nil {
		return false, fmt.Errorf("read site cooldown: %w", err)
	}
	if ok && until.After(o.now()) {
		if o.Cooldown != nil {
			o.Cooldown.pause(key, until)
		}
		return true, nil
	}
	return false, nil
}

func (o *Observer) pauseSite(ctx context.Context, raw string) error {
	key, until := siteKey(raw), o.now().Add(defaultSiteCooldown)
	if o.Cooldown != nil {
		o.Cooldown.pause(key, until)
	}
	if store, ok := o.Jobs.(siteCooldownStore); ok {
		if err := store.PauseSite(ctx, key, until); err != nil {
			return fmt.Errorf("%w: persist site cooldown: %w", errSiteCooldownUnavailable, err)
		}
		return nil
	}
	if o.Cooldown == nil {
		return fmt.Errorf("%w: no cooldown storage is configured", errSiteCooldownUnavailable)
	}
	return nil
}

func (o *Observer) channelItems(
	ctx context.Context,
	channel domain.Channel,
	fetch domain.FetchOptions,
) ([]ports.ChannelFeedItem, string, string, error) {
	items := []ports.ChannelFeedItem{}
	etag, modified := channel.FeedETag, channel.FeedLastModified
	feedAvailable := o.Feed != nil && channelIDURL(channel.ID)
	if feedAvailable {
		feed, err := o.Feed.Fetch(ctx, channel, etag, modified)
		if err == nil {
			etag, modified = feed.ETag, feed.LastModified
			if !feed.NotModified {
				items = append(items, feed.Items...)
			}
		} else {
			if !errors.Is(err, domain.ErrUnsupportedURL) {
				return nil, etag, modified, err
			}
			feedAvailable = false
		}
	}
	if feedAvailable && channel.Options.Backfill {
		if err := o.backfillDueSections(ctx, channel, fetch); err != nil {
			return nil, etag, modified, err
		}
	} else if !feedAvailable {
		entries, err := o.backfillEntries(ctx, channel, fetch)
		if err != nil {
			return nil, etag, modified, err
		}
		items = append(items, feedItemsFromEntries(entries)...)
	}
	return items, etag, modified, nil
}

func (o *Observer) backfillEntries(
	ctx context.Context,
	channel domain.Channel,
	fetch domain.FetchOptions,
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
		found, err := o.sectionEntries(ctx, url, fetch)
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

func (o *Observer) backfillDueSections(ctx context.Context, channel domain.Channel, fetch domain.FetchOptions) error {
	checks, err := o.Channels.ListChannelBackfillChecks(ctx, channel.ID)
	if err != nil {
		return fmt.Errorf("list backfill schedule: %w", err)
	}
	target, err := links.Parse(channel.URL)
	if err != nil {
		return err
	}
	sections := make([]links.Section, 0, len(channel.Options.Sections))
	seen := make(map[links.Section]bool)
	for _, name := range channel.Options.Sections {
		if section, ok := links.ParseSection(name); ok && !seen[section] {
			sections = append(sections, section)
			seen[section] = true
		}
	}
	if len(sections) == 0 {
		sections = links.DefaultSections()
	}
	for _, section := range sections {
		if checks[string(section)].After(o.now()) {
			continue
		}
		urls := links.SectionURLs(target, []links.Section{section})
		if len(urls) != 1 {
			return errors.New("cannot construct backfill section URL")
		}
		entries, err := o.sectionEntries(ctx, urls[0], fetch)
		if err != nil {
			return err
		}
		if err := o.Channels.AddPendingChannelItems(ctx, channel, feedItemsFromEntries(entries)); err != nil {
			return fmt.Errorf("save backfill items: %w", err)
		}
		if err := o.Channels.SetChannelBackfillCheck(ctx, channel, string(section), o.now().Add(backfillInterval)); err != nil {
			return fmt.Errorf("save backfill schedule: %w", err)
		}
	}
	return nil
}

func (o *Observer) sectionEntries(ctx context.Context, url string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	paused, err := o.sitePaused(ctx, url)
	if err != nil {
		return nil, err
	}
	if paused {
		return nil, errSiteCooling
	}
	return o.Resolver.Entries(ctx, url, fetch)
}

func feedItemsFromEntries(entries []ports.Entry) []ports.ChannelFeedItem {
	items := make([]ports.ChannelFeedItem, 0, len(entries))
	for _, entry := range entries {
		items = append(items, ports.ChannelFeedItem{ID: entry.ID, URL: entry.URL, Title: entry.Title})
	}
	return items
}

type observerItemResult struct {
	queued   int
	skipped  int
	changed  int
	deferred bool
}

func (o *Observer) processItem(
	ctx context.Context,
	channel *domain.Channel,
	item ports.ChannelFeedItem,
	fetch domain.FetchOptions,
) (observerItemResult, error) {
	info, err := o.Resolver.Probe(ctx, item.URL, fetch)
	if err != nil {
		return observerItemResult{}, err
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

func (o *Observer) processChangedItem(
	ctx context.Context,
	channel *domain.Channel,
	item ports.ChannelFeedItem,
	info domain.Info,
	observation domain.ChannelObservation,
	changed bool,
) (observerItemResult, error) {
	if observerUnavailable(info) {
		_, recordErr := o.Channels.UpsertChannelObservation(ctx, *channel, observation)
		return observerItemResult{skipped: 1, changed: boolValue(changed)}, recordErr
	}
	existing, found, err := o.Archive.Find(ctx, info)
	if err != nil {
		return observerItemResult{}, err
	}
	if found && existing.HasMedia {
		_, recordErr := o.Channels.UpsertChannelObservation(ctx, *channel, observation)
		return observerItemResult{skipped: 1, changed: boolValue(changed)}, recordErr
	}
	size := estimatedObserverBytes(info)
	if !observerQuotaAvailable(channel, size) {
		return observerItemResult{skipped: 1, changed: boolValue(changed), deferred: true}, nil
	}
	_, err = o.Jobs.EnqueueForChannel(ctx, *channel, domain.Job{
		URL: info.WebpageURL,
		Options: domain.JobOptions{
			Collection: channel.Collection,
			ChannelID:  channel.ID,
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
	channel.DailyByteCount += size
	_, err = o.Channels.UpsertChannelObservation(ctx, *channel, observation)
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
		channel.DailyByteCount+bytes <= channel.Options.DailyBytes
}

func estimatedObserverBytes(info domain.Info) int64 {
	size := info.EstimatedSize()
	if size <= 0 {
		return 0
	}
	if size > (1<<63-1)/2 {
		return 1<<63 - 1
	}
	return size * 2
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
