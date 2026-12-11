package bot

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func (b *Bot) commandChannels(
	ctx context.Context,
	user User,
	update ports.TelegramUpdate,
	lang string,
	parts []string,
) error {
	if b.channels == nil {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.channels_unavailable"))
	}
	action := "list"
	if len(parts) > 1 {
		action = strings.ToLower(parts[1])
	}
	switch action {
	case "list":
		return b.channelList(ctx, user, update.ChatID, lang)
	case "add":
		return b.channelAdd(ctx, user, update.ChatID, lang, parts)
	case "pause", "resume", "remove":
		return b.channelAction(ctx, user, update.ChatID, lang, action, parts)
	case "set":
		return b.channelSet(ctx, user, update.ChatID, lang, parts)
	default:
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.channels_usage"))
	}
}

func (b *Bot) channelList(ctx context.Context, user User, chatID int64, lang string) error {
	filter := domain.ChannelFilter{}
	if user.Role != RoleAdmin {
		filter.UserID = user.ID
	}
	channels, err := b.channels.List(ctx, filter, domain.ChannelPage{Limit: 20})
	if err != nil {
		return err
	}
	if len(channels) == 0 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_empty"))
	}
	lines := make([]string, len(channels))
	for i, channel := range channels {
		lines[i] = b.t(lang, "bot.channel_line", map[string]string{
			"id": botText(channel.ID), "collection": botText(channel.Collection),
			"state": botText(mapChannelState(channel.Auto, channel.Paused)),
		})
	}
	return b.sendText(ctx, chatID, strings.Join(lines, "\n"))
}

func (b *Bot) channelAdd(ctx context.Context, user User, chatID int64, lang string, parts []string) error {
	if len(parts) < 4 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_usage"))
	}
	options, auto, err := parseTelegramChannelOptions(parts[4:])
	if err != nil {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_invalid"))
	}
	channel, err := b.channels.Add(ctx, app.ChannelAdd{
		URL: parts[2], Collection: parts[3], Options: options,
		Auto: auto, UserID: user.ID, ChatID: chatID,
	})
	if errors.Is(err, domain.ErrChannelExists) {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channel_exists"))
	}
	if err != nil {
		return err
	}
	return b.sendText(ctx, chatID, b.t(lang, "bot.channel_added", map[string]string{"id": botText(channel.ID)}))
}

func (b *Bot) channelAction(ctx context.Context, user User, chatID int64, lang, action string, parts []string) error {
	if len(parts) != 3 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_usage"))
	}
	channel, err := b.ownedChannel(ctx, user, parts[2])
	if err != nil {
		return b.channelAccessError(ctx, chatID, lang, err)
	}
	switch action {
	case "pause":
		err = b.channels.SetPausedIfCurrent(ctx, channel, true)
	case "resume":
		err = b.channels.SetPausedIfCurrent(ctx, channel, false)
	case "remove":
		err = b.channels.RemoveIfCurrent(ctx, channel)
	}
	if err != nil {
		return b.channelAccessError(ctx, chatID, lang, err)
	}
	return b.sendText(ctx, chatID, b.t(lang, "bot.channel_action",
		map[string]string{"id": botText(channel.ID), "action": botText(action)}))
}

func (b *Bot) channelSet(ctx context.Context, user User, chatID int64, lang string, parts []string) error {
	if len(parts) < 4 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_usage"))
	}
	channel, err := b.ownedChannel(ctx, user, parts[2])
	if err != nil {
		return b.channelAccessError(ctx, chatID, lang, err)
	}
	if err := applyTelegramChannelValues(&channel, parts[3:]); err != nil {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_invalid"))
	}
	if err := b.channels.Update(ctx, channel); err != nil {
		return b.channelAccessError(ctx, chatID, lang, err)
	}
	return b.sendText(ctx, chatID, b.t(lang, "bot.channel_updated",
		map[string]string{"id": botText(channel.ID)}))
}

func (b *Bot) ownedChannel(ctx context.Context, user User, id string) (domain.Channel, error) {
	channel, err := b.channels.Get(ctx, id)
	if err != nil {
		return domain.Channel{}, err
	}
	if user.Role != RoleAdmin && channel.UserID != user.ID {
		return domain.Channel{}, domain.ErrChannelNotFound
	}
	return channel, nil
}

func (b *Bot) channelAccessError(ctx context.Context, chatID int64, lang string, err error) error {
	if errors.Is(err, domain.ErrChannelNotFound) {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channel_missing"))
	}
	if errors.Is(err, domain.ErrChannelChanged) {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channel_changed"))
	}
	return err
}

func parseTelegramChannelOptions(values []string) (domain.ChannelOptions, bool, error) {
	options := domain.ChannelOptions{}
	auto := true
	for _, value := range values {
		key, raw, ok := strings.Cut(value, "=")
		if !ok {
			return domain.ChannelOptions{}, false, errors.New("channel option lacks '='")
		}
		if err := applyTelegramChannelOption(&options, &auto, key, raw); err != nil {
			return domain.ChannelOptions{}, false, err
		}
	}
	return options, auto, nil
}

func applyTelegramChannelOption(options *domain.ChannelOptions, auto *bool, key, raw string) error {
	switch key {
	case "sections", "cron", "quiet", "chat":
		return applyTelegramChannelTextOption(options, key, raw)
	case "interval", "delay":
		return applyTelegramChannelDurationOption(options, key, raw)
	case "max-videos", "max-bytes":
		return applyTelegramChannelLimitOption(options, key, raw)
	case "backfill":
		value, err := strconv.ParseBool(raw)
		options.Backfill = value
		return err
	case "auto":
		value, err := strconv.ParseBool(raw)
		*auto = value
		return err
	default:
		return fmt.Errorf("unknown channel option %q", key)
	}
}

func applyTelegramChannelTextOption(options *domain.ChannelOptions, key, raw string) error {
	switch key {
	case "sections":
		options.Sections = strings.Split(raw, ",")
	case "cron":
		options.Cron = raw
	case "quiet":
		start, end, ok := strings.Cut(raw, "-")
		if !ok {
			return errors.New("quiet hours must be HH:MM-HH:MM")
		}
		options.QuietStart, options.QuietEnd = start, end
	case "chat":
		options.Chat = domain.ChatMode(raw)
	}
	return nil
}

func applyTelegramChannelDurationOption(options *domain.ChannelOptions, key, raw string) error {
	duration, err := time.ParseDuration(raw)
	if err != nil {
		return err
	}
	if key == "interval" {
		options.Interval = duration
	} else {
		options.Delay = duration
	}
	return nil
}

func applyTelegramChannelLimitOption(options *domain.ChannelOptions, key, raw string) error {
	count, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return err
	}
	if key == "max-videos" {
		options.DailyVideos = int(count)
	} else {
		options.DailyBytes = count
	}
	return nil
}

func applyTelegramChannelValues(channel *domain.Channel, values []string) error {
	for _, value := range values {
		key, raw, ok := strings.Cut(value, "=")
		if !ok {
			return errors.New("channel option lacks '='")
		}
		handled, err := applyTelegramChannelBasicValue(channel, key, raw)
		if err != nil {
			return err
		}
		if handled {
			continue
		}
		options, _, err := parseTelegramChannelOptions([]string{value})
		if err != nil {
			return err
		}
		if err := assignTelegramChannelOption(&channel.Options, key, options); err != nil {
			return err
		}
	}
	return nil
}

func applyTelegramChannelBasicValue(channel *domain.Channel, key, raw string) (bool, error) {
	switch key {
	case "collection":
		channel.Collection = raw
	case "auto":
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return false, err
		}
		channel.Auto = parsed
	case "paused":
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return false, err
		}
		channel.Paused = parsed
	default:
		return false, nil
	}
	return true, nil
}

func assignTelegramChannelOption(options *domain.ChannelOptions, key string, parsed domain.ChannelOptions) error {
	switch key {
	case "sections":
		options.Sections = parsed.Sections
	case "interval":
		options.Interval, options.Cron = parsed.Interval, ""
	case "cron":
		options.Cron, options.Interval = parsed.Cron, 0
	case "quiet":
		options.QuietStart, options.QuietEnd = parsed.QuietStart, parsed.QuietEnd
	case "delay":
		options.Delay = parsed.Delay
	case "max-videos":
		options.DailyVideos = parsed.DailyVideos
	case "max-bytes":
		options.DailyBytes = parsed.DailyBytes
	case "backfill":
		options.Backfill = parsed.Backfill
	case "chat":
		options.Chat = parsed.Chat
	default:
		return fmt.Errorf("unknown channel option %q", key)
	}
	return nil
}

func mapChannelState(auto, paused bool) string {
	switch {
	case paused:
		return "paused"
	case auto:
		return "automatic"
	default:
		return "manual"
	}
}
