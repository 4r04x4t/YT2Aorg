package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const defaultChannelInterval = 15 * time.Minute

// ChannelAdd describes a new watched source.
type ChannelAdd struct {
	URL        string
	Collection string
	Options    domain.ChannelOptions
	Auto       bool
	UserID     int64
	ChatID     int64
}

// ChannelManager validates and persists channel registrations.
type ChannelManager struct {
	Channels ports.ChannelStore
	Resolver ports.Resolver
	Fetch    domain.FetchOptions
	Now      func() time.Time
}

// Add resolves input to a stable channel identity and stores its policy.
func (m *ChannelManager) Add(ctx context.Context, input ChannelAdd) (domain.Channel, error) {
	if m.Channels == nil {
		return domain.Channel{}, errors.New("channel manager store is nil")
	}
	target, err := links.Parse(strings.TrimSpace(input.URL))
	if err != nil {
		return domain.Channel{}, err
	}
	options, err := normalizeChannelOptions(input.Options)
	if err != nil {
		return domain.Channel{}, err
	}
	if err := validChannelCollection(input.Collection); err != nil {
		return domain.Channel{}, err
	}
	id, canonical, err := m.canonicalChannel(ctx, target, options.Sections)
	if err != nil {
		return domain.Channel{}, err
	}
	channel := domain.Channel{
		ID: id, URL: canonical, Collection: input.Collection, Options: options,
		Auto: input.Auto, UserID: input.UserID, ChatID: input.ChatID,
		NextCheck: m.now(),
	}
	if err := m.Channels.CreateChannel(ctx, channel); err != nil {
		return domain.Channel{}, err
	}
	return m.Channels.GetChannel(ctx, id)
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

// Update validates and replaces the mutable policy of a channel.
func (m *ChannelManager) Update(ctx context.Context, channel domain.Channel) error {
	options, err := normalizeChannelOptions(channel.Options)
	if err != nil {
		return err
	}
	if err := validChannelCollection(channel.Collection); err != nil {
		return err
	}
	channel.Options = options
	return m.channelStore().UpdateChannelPolicy(ctx, channel)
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

// SetPausedIfCurrent changes the channel previously checked by the caller.
func (m *ChannelManager) SetPausedIfCurrent(ctx context.Context, channel domain.Channel, paused bool) error {
	return m.channelStore().SetChannelPausedIfCurrent(ctx, channel, paused)
}

// RemoveIfCurrent removes the channel previously checked by the caller.
func (m *ChannelManager) RemoveIfCurrent(ctx context.Context, channel domain.Channel) error {
	return m.channelStore().DeleteChannelIfCurrent(ctx, channel)
}

func (m *ChannelManager) setPaused(ctx context.Context, id string, paused bool) error {
	return m.channelStore().SetChannelPaused(ctx, id, paused)
}

func (m *ChannelManager) canonicalChannel(
	ctx context.Context,
	target links.Target,
	sections []string,
) (string, string, error) {
	if target.Kind != links.KindChannel {
		sum := sha256.Sum256([]byte(target.Canonical))
		return "site-" + hex.EncodeToString(sum[:12]), target.Canonical, nil
	}
	id := target.ChannelID
	if id == "" {
		resolved, err := m.resolveYouTubeChannel(ctx, target, sections)
		if err != nil {
			return "", "", err
		}
		id = resolved
	}
	if !strings.HasPrefix(id, "UC") || len(id) != 24 {
		return "", "", fmt.Errorf("resolve channel: %w: invalid permanent ID", domain.ErrInvalidInfo)
	}
	return id, "https://www.youtube.com/channel/" + id, nil
}

func (m *ChannelManager) resolveYouTubeChannel(
	ctx context.Context,
	target links.Target,
	sections []string,
) (string, error) {
	if m.Resolver == nil {
		return "", errors.New("channel resolver is nil")
	}
	sectionValues := make([]links.Section, 0, len(sections))
	for _, section := range sections {
		parsed, ok := links.ParseSection(section)
		if ok {
			sectionValues = append(sectionValues, parsed)
		}
	}
	for _, source := range links.SectionURLs(target, sectionValues) {
		entries, err := m.Resolver.Entries(ctx, source, m.Fetch)
		if err != nil {
			return "", fmt.Errorf("list channel %s: %w", source, err)
		}
		for _, entry := range entries {
			info, err := m.Resolver.Probe(ctx, entry.URL, m.Fetch)
			if err != nil {
				return "", fmt.Errorf("resolve channel from %s: %w", entry.URL, err)
			}
			if info.ChannelID != "" {
				return info.ChannelID, nil
			}
		}
	}
	return "", fmt.Errorf("resolve channel: %w: no public video exposes a permanent ID", domain.ErrInvalidInfo)
}

func (m *ChannelManager) now() time.Time {
	if m.Now != nil {
		return m.Now().UTC()
	}
	return time.Now().UTC()
}

func (m *ChannelManager) channelStore() ports.ChannelStore {
	return m.Channels
}

func normalizeChannelOptions(options domain.ChannelOptions) (domain.ChannelOptions, error) {
	sections, err := normalizeChannelSections(options.Sections)
	if err != nil {
		return domain.ChannelOptions{}, err
	}
	options.Sections = sections
	if options.Interval == 0 && options.Cron == "" {
		options.Interval = defaultChannelInterval
	}
	if err := validateChannelSchedule(options); err != nil {
		return domain.ChannelOptions{}, err
	}
	options.Chat, err = normalizeChatMode(options.Chat)
	if err != nil {
		return domain.ChannelOptions{}, err
	}
	if err := validateChannelQuiet(options.QuietStart, options.QuietEnd); err != nil {
		return domain.ChannelOptions{}, err
	}
	return options, nil
}

func validateChannelSchedule(options domain.ChannelOptions) error {
	switch {
	case options.Interval < 0:
		return errors.New("channel interval must not be negative")
	case options.Interval > 0 && options.Cron != "":
		return errors.New("channel interval and cron are mutually exclusive")
	case options.Delay < 0:
		return errors.New("channel publication delay must not be negative")
	case options.DailyVideos < 0 || options.DailyBytes < 0:
		return errors.New("channel daily limits must not be negative")
	}
	if options.Cron != "" {
		if _, err := nextCron(time.Now(), options.Cron); err != nil {
			return err
		}
	}
	return nil
}

func normalizeChatMode(mode domain.ChatMode) (domain.ChatMode, error) {
	if mode == "" {
		mode = domain.ChatOff
	}
	switch mode {
	case domain.ChatOff, domain.ChatMessages, domain.ChatMessagesAndAvatars:
		return mode, nil
	default:
		return "", fmt.Errorf("invalid channel chat mode %q", mode)
	}
}

func validateChannelQuiet(start, end string) error {
	if (start == "") != (end == "") {
		return errors.New("channel quiet hours require both start and end")
	}
	if start != "" {
		if _, err := clockMinute(start); err != nil {
			return err
		}
		if _, err := clockMinute(end); err != nil {
			return err
		}
		if start == end {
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
