package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// twitchChannelPrefix precedes the channel name in the ID of a watched Twitch
// channel.
const twitchChannelPrefix = "twitch-"

// ErrTwitchSection reports a section that a watched Twitch channel does not have.
var ErrTwitchSection = errors.New("no section of a Twitch channel")

// twitchChannelLink reads a link to a Twitch channel, to a part of it or to the
// stream that it is broadcasting.
func twitchChannelLink(link string) (target links.TwitchTarget, ok bool) {
	target, ok = links.Twitch(link)
	return target, ok && (target.Kind == links.TwitchChannel || target.Kind == links.TwitchStream)
}

// TwitchLogin returns the name of a watched Twitch channel; ok is false for every
// other source.
func TwitchLogin(channel domain.Channel) (login string, ok bool) {
	target, ok := twitchChannelLink(channel.URL)
	return target.Login, ok && channel.ID == twitchChannelPrefix+target.Login
}

// twitchChannel describes a new Twitch channel. A link to one section selects that
// section.
func (m *ChannelManager) twitchChannel(input ChannelAdd, target links.TwitchTarget) (domain.Channel, error) {
	if len(input.Options.Sections) == 0 && target.Section != links.TwitchLive && target.Section != "" {
		input.Options.Sections = []string{string(target.Section)}
	}
	options, err := validTwitchPolicy(input.Options, input.Collection)
	if err != nil {
		return domain.Channel{}, err
	}
	options.Name = target.Login
	return domain.Channel{
		ID: twitchChannelPrefix + target.Login, URL: links.TwitchSectionURL(target.Login, links.TwitchBroadcasts),
		Collection: input.Collection, Options: options,
		Auto: input.Auto, UserID: input.UserID, ChatID: input.ChatID,
		NextCheck: m.now(),
	}, nil
}

// validPolicyOf validates the settings of a registered channel.
func validPolicyOf(channel domain.Channel) (domain.ChannelOptions, error) {
	if _, ok := TwitchLogin(channel); ok {
		return validTwitchPolicy(channel.Options, channel.Collection)
	}
	return validChannelPolicy(channel.Options, channel.Collection)
}

func validTwitchPolicy(options domain.ChannelOptions, collection string) (domain.ChannelOptions, error) {
	sections, err := normalizeTwitchSections(options.Sections)
	if err != nil {
		return domain.ChannelOptions{}, fieldError(FieldSections, err)
	}
	options.Sections = nil // the names of the common check are those of YouTube
	options, err = validChannelPolicy(options, collection)
	options.Sections = sections
	return options, err
}

func normalizeTwitchSections(values []string) ([]string, error) {
	if len(values) == 0 {
		return []string{string(links.TwitchBroadcasts)}, nil
	}
	names := make([]string, 0, len(values))
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), "all") {
			return TwitchSectionNames(), nil
		}
		section, ok := links.ParseTwitchSection(value)
		if !ok || !slices.Contains(links.TwitchSections(), section) {
			return nil, fmt.Errorf("%w: %q (use %s or all)", ErrTwitchSection, value, strings.Join(TwitchSectionNames(), ", "))
		}
		if !slices.Contains(names, string(section)) {
			names = append(names, string(section))
		}
	}
	return names, nil
}

// TwitchSectionNames lists the sections of a watched Twitch channel as users
// write them.
func TwitchSectionNames() []string {
	names := make([]string, 0, len(links.TwitchSections()))
	for _, section := range links.TwitchSections() {
		names = append(names, string(section))
	}
	return names
}

// twitchSections returns the selected sections, in a fixed order.
func twitchSections(channel domain.Channel) []links.TwitchSection {
	return slices.DeleteFunc(links.TwitchSections(), func(section links.TwitchSection) bool {
		return !slices.Contains(channel.Options.Sections, string(section))
	})
}

// twitchSelected reports whether the settings ask for a video in the ledger. The
// ledger knows the start of a past broadcast. A video without one is a highlight,
// an upload or a broadcast that still runs.
func twitchSelected(channel domain.Channel, video domain.ChannelObservation) bool {
	selected := func(sections ...links.TwitchSection) bool {
		return slices.ContainsFunc(twitchSections(channel), func(section links.TwitchSection) bool {
			return slices.Contains(sections, section)
		})
	}
	target, _ := links.Twitch(video.URL)
	switch {
	case target.Kind == links.TwitchClip:
		return selected(links.TwitchClips)
	case target.Kind == links.TwitchStream, !video.PublishedAt.IsZero():
		return selected(links.TwitchBroadcasts)
	default:
		return selected(links.TwitchBroadcasts, links.TwitchHighlights, links.TwitchUploads)
	}
}

// twitchStates adds what is known only about a Twitch channel: when Twitch deletes
// the oldest past broadcast that the last check saw, and how the checks went.
func (m *ChannelManager) twitchStates(ctx context.Context, id string, states *ChannelVideoStates) error {
	if !strings.HasPrefix(id, twitchChannelPrefix) {
		return nil
	}
	checks, err := m.channelStore().ListChannelBackfillChecks(ctx, id)
	if errors.Is(err, domain.ErrChannelNotFound) {
		return nil // removed since it was listed
	}
	oldest := checks[twitchOldestKey]
	deletion := twitch.DeletionOf(oldest, oldest, m.now())
	states.NextDeletionFrom, states.NextDeletion, states.Health = deletion.Earliest, deletion.Latest, healthOf(checks)
	return err
}

// SkipsStreams reports settings of a watched Twitch channel that can keep a
// stream from being recorded of which Twitch keeps no video. Nobody can archive
// such a stream later.
func SkipsStreams(channel domain.Channel) bool {
	_, ok := TwitchLogin(channel)
	return ok && slices.Contains(twitchSections(channel), links.TwitchBroadcasts) &&
		(channel.Options.DailyBytes > 0 || channel.Options.DailyVideos > 0)
}
