package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	defaultChannelInterval = 15 * time.Minute
	// maxIdentityProbes bounds the videos asked for the ID of their channel.
	maxIdentityProbes = 5
)

// ErrInvalidChannelPolicy reports channel settings that cannot be used.
var ErrInvalidChannelPolicy = errors.New("invalid channel settings")

// ChannelAdd describes a new watched source.
type ChannelAdd struct {
	URL        string
	Collection string
	Options    domain.ChannelOptions
	Auto       bool
	UserID     int64
	ChatID     int64
}

// ChannelVideoStates counts the known videos of a channel that are not simply
// dealt with.
type ChannelVideoStates struct {
	// Waiting videos have no job yet.
	Waiting int
	// Streams are scheduled, running or just ended.
	Streams int
	// Members videos need a membership; Unavailable ones are removed, private,
	// blocked or need an age-verified session.
	Members, Unavailable int
	// OverLimit are the waiting videos that the channel's daily byte limit never
	// lets through.
	OverLimit int
	// NextDeletionFrom and NextDeletion are when the site deletes the oldest video
	// that the channel still shows, at the earliest and at the latest; zero when it
	// deletes nothing by itself.
	NextDeletionFrom, NextDeletion time.Time
	// Health tells how the last checks went. It is known only for Twitch channels.
	Health ChannelHealth
}

// Quiet reports that all known videos are simply dealt with.
func (s ChannelVideoStates) Quiet() bool {
	return s.Waiting+s.Streams+s.Members+s.Unavailable == 0
}

// ChannelManager validates and persists channel registrations.
type ChannelManager struct {
	Channels ports.ChannelStore
	Resolver ports.Resolver
	Fetch    domain.FetchOptions
	Now      func() time.Time
	// Routes, when set, tells after a bot check whether another route is left.
	Routes SiteRoutes

	lookupOnce sync.Once
	lookup     chan struct{}
}

// ReserveLookup waits until nobody else holds the reservation. Add may have to
// list a whole channel to find its permanent ID; a caller that shares its
// lookups with other work reserves this one first, so that several additions
// follow each other instead of taking up everything.
func (m *ChannelManager) ReserveLookup(ctx context.Context) (release func(), err error) {
	m.lookupOnce.Do(func() { m.lookup = make(chan struct{}, 1) })
	select {
	case m.lookup <- struct{}{}:
		return func() { <-m.lookup }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Add resolves input to a stable channel identity and stores its policy. A link
// to one section, such as /streams, selects that section unless the options name
// others. When the source is already watched, Add changes nothing and returns
// the existing channel with ports.ErrChannelExists; Update changes its settings.
func (m *ChannelManager) Add(ctx context.Context, input ChannelAdd) (domain.Channel, error) {
	if m.Channels == nil {
		return domain.Channel{}, errors.New("channel manager store is nil")
	}
	target, err := links.Parse(strings.TrimSpace(input.URL))
	if err != nil {
		return domain.Channel{}, err
	}
	if channel, ok := twitchChannelLink(input.URL); ok {
		return m.addTwitch(ctx, input, channel)
	}
	if len(input.Options.Sections) == 0 && target.Kind == links.KindChannel && target.Section != "" {
		input.Options.Sections = []string{string(target.Section)}
	}
	options, err := validChannelPolicy(input.Options, input.Collection)
	if err != nil {
		return domain.Channel{}, err
	}
	id, canonical, name, err := m.canonicalChannel(ctx, target)
	if err != nil {
		return domain.Channel{}, err
	}
	options.Name = name
	return m.create(ctx, domain.Channel{
		ID: id, URL: canonical, Collection: input.Collection, Options: options,
		Auto: input.Auto, UserID: input.UserID, ChatID: input.ChatID,
		NextCheck: m.now(),
	})
}

// create stores a new channel, or returns the one that is there already.
func (m *ChannelManager) create(ctx context.Context, channel domain.Channel) (domain.Channel, error) {
	createErr := m.Channels.CreateChannel(ctx, channel)
	if createErr != nil && !errors.Is(createErr, ports.ErrChannelExists) {
		return domain.Channel{}, createErr
	}
	stored, err := m.Channels.GetChannel(ctx, channel.ID)
	return stored, errors.Join(createErr, err)
}

// Get returns a registered channel.
func (m *ChannelManager) Get(ctx context.Context, id string) (domain.Channel, error) {
	return m.channelStore().GetChannel(ctx, id)
}

// List returns one page of registered channels.
func (m *ChannelManager) List(
	ctx context.Context,
	filter domain.ChannelFilter,
	page domain.ChannelPage,
) ([]domain.Channel, error) {
	return m.channelStore().ListChannels(ctx, filter, page)
}

// Update validates and replaces the mutable policy of a channel. The next check
// moves only when the schedule changed, so that the new one applies at once.
func (m *ChannelManager) Update(ctx context.Context, channel domain.Channel) error {
	options, err := validPolicyOf(channel)
	if err != nil {
		return err
	}
	current, err := m.Get(ctx, channel.ID)
	if err != nil {
		return err
	}
	channel.Options, channel.NextCheck = options, current.NextCheck
	if !sameSchedule(current, channel) {
		if channel.NextCheck, err = rescheduled(current, channel, m.localNow()); err != nil {
			return err
		}
	}
	if err := m.channelStore().UpdateChannelPolicy(ctx, channel); err != nil {
		return err
	}
	if changer, ok := m.Channels.(ports.CollectionChanger); ok && current.Collection != channel.Collection {
		// Its videos that wait or were refused go where the new ones go.
		_, err := changer.ChangeCollection(ctx, domain.CollectionChange{From: current.Collection, To: channel.Collection, Source: channel.ID})
		if err != nil {
			return fmt.Errorf("the channel has the new collection, but not the jobs of its videos: %w", err)
		}
	}
	if before, limit := current.Options.DailyBytes, options.DailyBytes; before > 0 && (limit == 0 || limit > before) {
		return m.reopenOverLimit(ctx, current)
	}
	return nil
}

// reopenOverLimit gives the videos that a lower byte limit never let through
// another chance at the next check.
func (m *ChannelManager) reopenOverLimit(ctx context.Context, channel domain.Channel) error {
	videos, err := m.channelStore().ListOpenObservations(ctx, channel.ID, m.now())
	if err != nil {
		return err
	}
	var items []ports.ChannelFeedItem
	for _, video := range videos {
		if video.Availability == ports.ObservationOverLimit {
			items = append(items, ports.ChannelFeedItem{
				ID: video.VideoID, URL: video.URL, Title: video.Title, PublishedAt: video.PublishedAt,
			})
		}
	}
	if len(items) == 0 {
		return nil
	}
	_, err = m.channelStore().AddPendingChannelItems(ctx, channel, items, ports.ObservationOverLimit)
	return err
}

func sameSchedule(a, b domain.Channel) bool {
	return a.Auto == b.Auto && a.Options.Interval == b.Options.Interval && a.Options.Cron == b.Options.Cron &&
		a.Options.QuietStart == b.Options.QuietStart && a.Options.QuietEnd == b.Options.QuietEnd
}

// rescheduled returns the next check under a new schedule. An interval counts
// from the last check, so repeated edits do not cause extra checks.
func rescheduled(current, changed domain.Channel, now time.Time) (time.Time, error) {
	if changed.Options.Interval > 0 {
		return maxTime(now, current.LastChecked.Add(changed.Options.Interval)), nil
	}
	return nextChannelCheck(changed, now)
}

// VideoStates returns the number of videos of a channel per state, for the
// states that ask for attention or are still open.
func (m *ChannelManager) VideoStates(ctx context.Context, id string) (ChannelVideoStates, error) {
	counts, err := m.channelStore().CountObservations(ctx, id)
	if err != nil {
		return ChannelVideoStates{}, err
	}
	states := ChannelVideoStates{
		Members:     counts["subscriber_only"] + counts["premium_only"],
		Unavailable: counts[ports.ObservationUnavailable] + counts["private"] + counts["needs_auth"],
	}
	if err = m.twitchStates(ctx, id, &states); err != nil {
		return ChannelVideoStates{}, err
	}
	for state, count := range counts {
		if count > 0 && openVideo(state) {
			err := m.countOpen(ctx, id, &states)
			return states, err
		}
	}
	return states, nil
}

// countOpen adds the open videos that the settings still ask for.
func (m *ChannelManager) countOpen(ctx context.Context, id string, states *ChannelVideoStates) error {
	channel, err := m.Get(ctx, id)
	if errors.Is(err, domain.ErrChannelNotFound) {
		return nil // removed since it was listed
	}
	if err != nil {
		return err
	}
	videos, err := m.channelStore().ListOpenObservations(ctx, id, m.now())
	if err != nil {
		return err
	}
	for _, video := range videos {
		switch {
		case !openVideo(video.Availability) || dormantVideo(channel, video):
		case waitingVideo(video.Availability):
			states.Waiting++
			if video.Availability == ports.ObservationOverLimit {
				states.OverLimit++
			}
		default:
			states.Streams++
		}
	}
	return nil
}

// Pause disables automatic scans but keeps registry history.
func (m *ChannelManager) Pause(ctx context.Context, id string) error {
	return m.setPaused(ctx, id, true)
}

// Resume enables automatic scans again.
func (m *ChannelManager) Resume(ctx context.Context, id string) error {
	return m.setPaused(ctx, id, false)
}

// Remove deletes one channel and its observations.
func (m *ChannelManager) Remove(ctx context.Context, id string) error {
	return m.channelStore().DeleteChannel(ctx, id)
}

func (m *ChannelManager) setPaused(ctx context.Context, id string, paused bool) error {
	return m.channelStore().SetChannelPaused(ctx, id, paused)
}

func (m *ChannelManager) canonicalChannel(
	ctx context.Context,
	target links.Target,
) (id, canonical, name string, err error) {
	if target.Kind != links.KindChannel {
		sum := sha256.Sum256([]byte(target.Canonical))
		return "site-" + hex.EncodeToString(sum[:12]), target.Canonical, "", nil
	}
	id = target.ChannelID
	if id == "" {
		if id, name, err = m.resolveYouTubeChannel(ctx, target); err != nil {
			return "", "", "", err
		}
	}
	if !strings.HasPrefix(id, "UC") || len(id) != 24 {
		return "", "", "", fmt.Errorf("resolve channel: %w: invalid permanent ID", domain.ErrInvalidInfo)
	}
	return id, "https://www.youtube.com/channel/" + id, name, nil
}

// resolveYouTubeChannel asks the channel's own uploads for its permanent ID.
// Playlists and similar sections also hold videos of other channels, so they
// are never used, and a video that names another handle is not trusted alone:
// joint uploads appear on several channels. A renamed channel shows its new
// handle on every video, which is why videos that all agree are accepted.
func (m *ChannelManager) resolveYouTubeChannel(ctx context.Context, target links.Target) (id, name string, err error) {
	if m.Resolver == nil {
		return "", "", errors.New("channel resolver is nil")
	}
	resolver := keepPauses(m.Resolver, m.Channels, m.Routes, m.Now)
	identity := channelIdentity{handle: target.Handle, others: make(map[string]int)}
	for _, source := range links.SectionURLs(target, links.DefaultSections()) {
		if identity.probes == maxIdentityProbes {
			break
		}
		entries, err := resolver.Entries(ctx, source, m.Fetch)
		if stopsResolving(ctx, err) {
			return "", "", fmt.Errorf("list channel %s: %w", source, err)
		}
		if errors.Is(err, domain.ErrSectionMissing) {
			continue
		}
		if err != nil {
			identity.problems = errors.Join(identity.problems, fmt.Errorf("list channel %s: %w", source, err))
			continue
		}
		if id, err := m.identify(ctx, resolver, &identity, entries); id != "" || err != nil {
			return id, identity.name, err
		}
	}
	for id, videos := range identity.others {
		if len(identity.others) == 1 && videos > 1 {
			return id, identity.name, nil
		}
	}
	return "", "", errors.Join(fmt.Errorf(
		"resolve channel: %w: no public video confirms the channel's permanent ID; add it by its /channel/UC... address",
		domain.ErrInvalidInfo), identity.problems)
}

// channelIdentity collects what the videos of a channel say about its owner.
type channelIdentity struct {
	handle string
	// name is what the last video that told its channel calls it.
	name   string
	probes int
	// others counts the channel IDs of videos that name another handle.
	others   map[string]int
	problems error
}

// identify returns the channel ID once a video confirms it. A video that cannot
// be read, such as a scheduled premiere, is passed over.
func (m *ChannelManager) identify(
	ctx context.Context, resolver ports.Resolver, identity *channelIdentity, entries []ports.Entry,
) (string, error) {
	for _, entry := range entries {
		if identity.probes == maxIdentityProbes {
			break
		}
		identity.probes++
		info, err := resolver.Probe(ctx, entry.URL, m.Fetch)
		switch {
		case stopsResolving(ctx, err):
			return "", fmt.Errorf("resolve channel from %s: %w", entry.URL, err)
		case err != nil:
			identity.problems = errors.Join(identity.problems, fmt.Errorf("resolve channel from %s: %w", entry.URL, err))
		case info.ChannelID != "" && sameHandle(identity.handle, info.UploaderURL):
			identity.name = channelName(info, identity.handle)
			return info.ChannelID, nil
		case info.ChannelID != "":
			identity.name = channelName(info, identity.handle)
			identity.others[info.ChannelID]++
		}
	}
	return "", nil
}

// stopsResolving reports an error that more requests can only make worse.
func stopsResolving(ctx context.Context, err error) bool {
	return err != nil && (ctx.Err() != nil || errors.Is(err, domain.ErrBotCheck) || errors.Is(err, domain.ErrRouteDown))
}

// sameHandle reports whether a video's uploader page belongs to the requested
// handle. A legacy name or an unknown uploader cannot be compared.
func sameHandle(handle, uploaderURL string) bool {
	uploader, err := links.Parse(uploaderURL)
	return handle == "" || err != nil || uploader.Handle == "" || strings.EqualFold(uploader.Handle, handle)
}

func (m *ChannelManager) now() time.Time { return m.localNow().UTC() }

// localNow keeps the time zone, which cron schedules are written in.
func (m *ChannelManager) localNow() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *ChannelManager) channelStore() ports.ChannelStore {
	return m.Channels
}

func validChannelPolicy(options domain.ChannelOptions, collection string) (domain.ChannelOptions, error) {
	options, err := normalizeChannelOptions(options)
	if err == nil {
		err = fieldError(FieldCollection, validChannelCollection(collection))
	}
	if err != nil {
		return domain.ChannelOptions{}, err
	}
	return options, nil
}

func normalizeChannelOptions(options domain.ChannelOptions) (domain.ChannelOptions, error) {
	sections, err := normalizeChannelSections(options.Sections)
	if err != nil {
		return domain.ChannelOptions{}, fieldError(FieldSections, err)
	}
	options.Sections = sections
	if options.Interval == 0 && options.Cron == "" {
		options.Interval = defaultChannelInterval
	}
	if err := validateChannelSchedule(options); err != nil {
		return domain.ChannelOptions{}, err
	}
	// Fields that are not set stay so: they follow the server's settings.
	if err := options.Chat.Validate(); err != nil {
		return domain.ChannelOptions{}, fieldError(FieldChat, err)
	}
	if err := options.Comments.Validate(); err != nil {
		return domain.ChannelOptions{}, fieldError(FieldComments, err)
	}
	if err := validateChannelQuiet(options.QuietStart, options.QuietEnd); err != nil {
		return domain.ChannelOptions{}, fieldError(FieldQuiet, err)
	}
	return options, nil
}

func validateChannelSchedule(options domain.ChannelOptions) error {
	switch {
	case options.Interval < 0:
		return fieldError(FieldInterval, errors.New("channel interval must not be negative"))
	case options.Interval > 0 && options.Cron != "":
		return fieldError(FieldCron, errors.New("channel interval and cron are mutually exclusive"))
	case options.Delay < 0:
		return fieldError(FieldDelay, errors.New("channel publication delay must not be negative"))
	case options.DailyVideos < 0:
		return fieldError(FieldDailyVideos, errors.New("channel daily limits must not be negative"))
	case options.DailyBytes < 0:
		return fieldError(FieldDailyBytes, errors.New("channel daily limits must not be negative"))
	}
	if options.Cron != "" {
		if _, err := nextCron(time.Now(), options.Cron); err != nil {
			return fieldError(FieldCron, err)
		}
	}
	return nil
}

func validateChannelQuiet(start, end string) error {
	if (start == "") != (end == "") {
		return errors.New("channel quiet hours require both start and end")
	}
	if start != "" {
		startTime, err := clockMinute(start)
		if err != nil {
			return err
		}
		endTime, err := clockMinute(end)
		if err != nil {
			return err
		}
		if startTime == endTime {
			return errors.New("channel quiet start and end must differ")
		}
	}
	return nil
}

func normalizeChannelSections(values []string) ([]string, error) {
	if len(values) == 0 {
		sections := links.DefaultSections()
		names := make([]string, len(sections))
		for i, section := range sections {
			names[i] = string(section)
		}
		return names, nil
	}
	names := make([]string, 0, len(values))
	seen := make(map[string]bool)
	for _, value := range values {
		section, ok := links.ParseSection(value)
		if !ok {
			return nil, fmt.Errorf("invalid channel section %q", value)
		}
		name := string(section)
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names, nil
}

func validChannelCollection(collection string) error {
	if collection == "" || len(collection) > 200 {
		return errors.New("channel collection must be an explicit Internet Archive identifier")
	}
	for _, r := range collection {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			continue
		}
		return errors.New("channel collection must be an explicit Internet Archive identifier")
	}
	return nil
}
