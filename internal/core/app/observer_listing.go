package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// A fully stored listing is repeated only to catch what the 15-entry feed
	// missed, or, for sections the feed never shows, to find new videos.
	observerFeedSectionEvery  = 7 * 24 * time.Hour
	observerOtherSectionEvery = 24 * time.Hour
	// observerSectionRetry is the wait after a section could not be listed. It
	// is stored under its own key, so that the section still counts as new.
	observerSectionRetry    = 6 * time.Hour
	observerSectionRetryKey = "retry:"
)

// channelListing is one page of a source that lists videos.
type channelListing struct {
	section links.Section
	url     string
	// twitch is the section of a Twitch channel. It never becomes a part of the
	// stored addresses, as section does.
	twitch links.TwitchSection
	// first reports that the section was never stored completely before.
	first bool
}

// listSections lists the sections that are due. A section that fails does not
// keep the others from being listed.
func (s *channelScan) listSections(ctx context.Context) (listed bool, err error) {
	if s.stop {
		return false, nil
	}
	listings, err := s.dueListings(ctx)
	if err != nil {
		return false, err
	}
	for _, listing := range listings {
		ok, listErr := s.ready(ctx, listing.url)
		if ok {
			listErr = s.listPage(ctx, listing)
			listed = true
		}
		err = errors.Join(err, listErr)
		if s.stop {
			break
		}
	}
	return listed, err
}

// dueListings returns what to list now. Without a feed that is everything. With
// one, the feed's own sections are listed for a backfill only, and the sections
// it never shows (playlists, podcasts...) on their own slow schedule.
func (s *channelScan) dueListings(ctx context.Context) ([]channelListing, error) {
	if s.twitch != nil {
		return s.twitchListings(ctx)
	}
	target, err := links.Parse(s.channel.URL)
	if err != nil {
		return nil, err
	}
	if target.Kind != links.KindChannel {
		return []channelListing{{url: s.channel.URL}}, nil
	}
	checks := map[string]time.Time{}
	if s.feed {
		if checks, err = s.observer.Channels.ListChannelBackfillChecks(ctx, s.channel.ID); err != nil {
			return nil, err
		}
	}
	var listings []channelListing
	for _, section := range channelSections(s.channel) {
		next, known := checks[string(section)]
		next = maxTime(next, checks[observerSectionRetryKey+string(section)])
		if !s.lists(section) || s.feed && next.After(s.observer.now()) {
			continue
		}
		for _, url := range links.SectionURLs(target, []links.Section{section}) {
			listings = append(listings, channelListing{section: section, url: url, first: !known})
		}
	}
	return listings, nil
}

// lists reports whether the settings ask for a listing of the section.
func (s *channelScan) lists(section links.Section) bool {
	return sectionSelected(s.channel, section) &&
		(!s.feed || !shownInFeed(section) || s.channel.Options.Backfill)
}

// listPage reads one page of a source and stores its videos.
func (s *channelScan) listPage(ctx context.Context, listing channelListing) error {
	if listing.twitch != "" {
		return s.listTwitch(ctx, listing)
	}
	return s.list(ctx, listing)
}

func (s *channelScan) list(ctx context.Context, listing channelListing) error {
	if err := s.allowed(ctx, listing.url); err != nil {
		return s.failed(ctx, listing.url, err)
	}
	o := s.observer
	entries, err := observerRequest(ctx, o.listTimeout(), func(ctx context.Context) ([]ports.Entry, error) {
		return o.Resolver.Entries(ctx, listing.url, o.Fetch)
	})
	if errors.Is(err, domain.ErrSectionMissing) {
		entries, err = nil, nil
	}
	s.slow = s.slow || !s.feed && errors.Is(err, context.DeadlineExceeded)
	err = s.answered(ctx, listing.url, err)
	if s.stop || listing.section != "" && !s.lists(listing.section) {
		return err // a new listing starts when it is wanted again
	}
	if err != nil {
		if !s.feed {
			return err
		}
		return errors.Join(fmt.Errorf("list %s: %w", listing.section, err),
			s.nextListing(ctx, observerSectionRetryKey+string(listing.section), observerSectionRetry))
	}
	items := make([]ports.ChannelFeedItem, 0, len(entries))
	for _, entry := range entries {
		items = append(items, ports.ChannelFeedItem{ID: entry.ID, URL: entry.URL, Title: entry.Title})
	}
	items, itemErr := s.usableItems(items, false)
	if err := s.storeListing(ctx, listing, items); err != nil || s.stop || !s.feed {
		return errors.Join(itemErr, err)
	}
	every := observerOtherSectionEvery
	if shownInFeed(listing.section) {
		every = observerFeedSectionEvery
	}
	return errors.Join(itemErr, s.nextListing(ctx, string(listing.section), every))
}

// storeListing stores listed videos as pending. Those that were already there
// when the section was listed for the first time are older videos: with a
// backfill they are marked as such, so that it can be switched off again, and
// without one they are recorded in a state that only a later backfill reopens.
func (s *channelScan) storeListing(ctx context.Context, listing channelListing, items []ports.ChannelFeedItem) error {
	backfill := s.feed && s.channel.Options.Backfill
	switch {
	case s.feed && listing.first && !backfill:
		return s.storeOlder(ctx, items)
	case s.feed && listing.first:
		return s.store(ctx, markListed(items, listing.section, true), ports.ObservationUnselected, ports.ObservationOlder)
	}
	skipped := s.report.Skipped
	err := s.store(ctx, markListed(items, listing.section, false), ports.ObservationUnselected)
	if err != nil || s.stop || !backfill {
		return err
	}
	s.report.Skipped = skipped // the same videos again
	return s.store(ctx, markListed(items, listing.section, true), ports.ObservationOlder)
}

func (s *channelScan) storeOlder(ctx context.Context, items []ports.ChannelFeedItem) error {
	for _, item := range items {
		known, err := s.observer.Channels.GetObservation(ctx, s.channel.ID, item.ID)
		if err == nil && known.Availability != ports.ObservationUnselected {
			continue
		}
		if err != nil && !errors.Is(err, domain.ErrObservationNotFound) {
			return err
		}
		if err := s.record(ctx, domain.ChannelObservation{
			ChannelID: s.channel.ID, VideoID: item.ID, URL: item.URL, Title: item.Title,
		}, ports.ObservationOlder); err != nil || s.stop {
			return err
		}
	}
	return nil
}

func (s *channelScan) nextListing(ctx context.Context, key string, wait time.Duration) error {
	err := s.observer.Channels.SetChannelBackfillCheck(ctx, s.channel, key, s.observer.now().Add(wait))
	if errors.Is(err, domain.ErrChannelNotFound) {
		s.stop, s.gone = true, true
		return nil
	}
	return err
}

// shownInFeed reports whether new videos of the section appear in the feed.
func shownInFeed(section links.Section) bool {
	switch section {
	case links.SectionVideos, links.SectionShorts, links.SectionStreams:
		return true
	default:
		return false
	}
}
