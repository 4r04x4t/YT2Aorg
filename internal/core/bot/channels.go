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
	channels, _, err := b.channels.List(ctx, user.actor(), domain.ChannelPage{Limit: 200})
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
			"state": b.t(lang, "bot.channel_state."+mapChannelState(channel.Auto, channel.Paused)),
		})
		videos, err := b.channels.VideoStates(ctx, user.actor(), channel)
		if err != nil {
			return err
		}
		if !videos.Quiet() {
			lines[i] += "\n" + b.t(lang, "bot.channel_videos", map[string]string{
				"waiting": strconv.Itoa(videos.Waiting), "streams": strconv.Itoa(videos.Streams),
				"members": strconv.Itoa(videos.Members), "unavailable": strconv.Itoa(videos.Unavailable),
			})
		}
		for _, note := range b.twitchStates(lang, videos) {
			lines[i] += "\n" + note
		}
		if app.SkipsStreams(channel) {
			lines[i] += "\n" + b.t(lang, "bot.channel_skips_streams")
		}
	}
	pauses := b.pausesFor(ctx, func() ([]string, error) {
		urls := make([]string, len(channels))
		for i, channel := range channels {
			urls[i] = channel.URL
		}
		return urls, nil
	})
	return b.sendText(ctx, chatID, strings.Join(append([]string{strings.Join(lines, "\n")}, b.pauseNotes(lang, pauses)...), "\n\n"))
}

func (b *Bot) channelAdd(ctx context.Context, user User, chatID int64, lang string, parts []string) error {
	if len(parts) == 3 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channel_collection", map[string]string{
			"url": botURL(parts[2]), "choices": b.t(lang, "bot.collection_choices"),
		}))
	}
	if len(parts) < 4 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_usage"))
	}
	options, auto, err := parseTelegramChannelOptions(joinCronFields(parts[4:]))
	if err != nil {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_invalid"))
	}
	channel, err := b.channels.Add(ctx, user.actor(), app.ChannelAdd{
		URL: parts[2], Collection: parts[3], Options: options, Auto: auto, ChatID: chatID,
	})
	if errors.Is(err, ports.ErrChannelExists) {
		if channel.ID == "" {
			return b.sendText(ctx, chatID, b.t(lang, "bot.channel_exists_other"))
		}
		return b.sendText(ctx, chatID, b.t(lang, "bot.channel_exists", map[string]string{"id": botText(channel.ID)}))
	}
	if err != nil {
		return b.channelAccessError(ctx, chatID, lang, err)
	}
	args := map[string]string{"id": botText(channel.ID)}
	notes := []string{b.t(lang, "bot.channel_added", args)}
	if _, onTwitch := app.TwitchLogin(channel); !options.Backfill && !onTwitch { // what Twitch still shows is archived anyway
		notes = append(notes, b.t(lang, "bot.channel_new_only", args))
	}
	notes = append(notes, b.twitchChannelNotes(lang, channel)...)
	if videos, err := b.channels.VideoStates(ctx, user.actor(), channel); err == nil && videos.Health.Trouble != "" {
		notes = append(notes, b.t(lang, "bot.channel_unchecked"))
	}
	return b.sendText(ctx, chatID, strings.Join(notes, "\n\n"))
}

func (b *Bot) intervalMessage(lang string) string {
	return b.t(lang, "bot.channel_interval_short", map[string]string{
		"minutes": strconv.Itoa(int(app.MinUserChannelInterval / time.Minute)),
	})
}

func (b *Bot) channelAction(ctx context.Context, user User, chatID int64, lang, action string, parts []string) error {
	if len(parts) != 3 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_usage"))
	}
	var (
		channel = domain.Channel{ID: parts[2]}
		message string
		err     error
	)
	switch action {
	case "pause":
		message = "bot.channel_paused"
		channel, err = b.channels.Pause(ctx, user.actor(), parts[2])
	case "resume":
		message = "bot.channel_resumed"
		channel, err = b.channels.Resume(ctx, user.actor(), parts[2])
	case "remove":
		message = "bot.channel_removed"
		err = b.channels.Remove(ctx, user.actor(), parts[2])
	}
	if err != nil {
		return b.channelAccessError(ctx, chatID, lang, err)
	}
	return b.sendText(ctx, chatID, b.t(lang, message, map[string]string{"id": botText(channel.ID)}))
}

func (b *Bot) channelSet(ctx context.Context, user User, chatID int64, lang string, parts []string) error {
	if len(parts) < 4 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_usage"))
	}
	channel, err := b.channels.Change(ctx, user.actor(), parts[2], func(channel *domain.Channel) error {
		if err := applyTelegramChannelValues(channel, joinCronFields(parts[3:])); err != nil {
			return fmt.Errorf("%w: %w", app.ErrInvalidChannelPolicy, err)
		}
		return nil
	})
	if err != nil {
		return b.channelAccessError(ctx, chatID, lang, err)
	}
	notes := append([]string{b.t(lang, "bot.channel_updated", map[string]string{"id": botText(channel.ID)})},
		b.twitchChannelNotes(lang, channel)...)
	return b.sendText(ctx, chatID, strings.Join(notes, "\n\n"))
}

// channelAccessError explains the errors a user can act on; every other one is
// returned and answered with a general message.
func (b *Bot) channelAccessError(ctx context.Context, chatID int64, lang string, err error) error {
	key := ""
	switch {
	case errors.Is(err, app.ErrChannelInterval):
		return b.sendText(ctx, chatID, b.intervalMessage(lang))
	case errors.Is(err, app.ErrNotReady):
		key = "bot.not_ready"
	case errors.Is(err, domain.ErrChannelNotFound):
		key = "bot.channel_missing"
	case errors.Is(err, app.ErrTwitchSection):
		return b.sendText(ctx, chatID, b.t(lang, "bot.channel_sections_twitch",
			map[string]string{"sections": strings.Join(app.TwitchSectionNames(), ", ")}))
	case errors.Is(err, app.ErrInvalidChannelPolicy):
		key = "bot.channels_invalid"
	case errors.Is(err, app.ErrTwitchUnknown):
		key = "bot.twitch_channel_unknown"
	case errors.Is(err, domain.ErrLinkNotAllowed):
		key = "bot.link_not_allowed"
	case errors.Is(err, domain.ErrUnsafeLink):
		key = "bot.link_unsafe"
	case errors.Is(err, domain.ErrBotCheck):
		key = "bot.channel_bot_check"
	case errors.Is(err, domain.ErrCookiesFile):
		key = "bot.reason_cookies_file"
	case errors.Is(err, domain.ErrRouteDown):
		key = "bot.reason_route_down"
	case errors.Is(err, context.DeadlineExceeded):
		key = "bot.channel_timeout"
	case errors.Is(err, domain.ErrUnsupportedURL):
		key = "bot.channel_bad_link"
	case errors.Is(err, domain.ErrInvalidInfo), errors.Is(err, domain.ErrUnavailable):
		key = "bot.channel_unknown"
	default:
		return err
	}
	return b.sendText(ctx, chatID, b.t(lang, key))
}

// joinCronFields puts a cron schedule back together. A command is split at
// spaces, and a schedule consists of five fields: cron=0 * * * *. It takes
// exactly the four values that follow, so that a mistyped option after them is
// still reported. Quotes around the schedule are accepted.
func joinCronFields(values []string) []string {
	const cronFields = 5
	joined := make([]string, 0, len(values))
	for i := 0; i < len(values); i++ {
		value := values[i]
		if raw, ok := strings.CutPrefix(value, "cron="); ok && raw != "" {
			fields := []string{raw}
			for len(fields) < cronFields && i+1 < len(values) && !strings.Contains(values[i+1], "=") {
				i++
				fields = append(fields, values[i])
			}
			value = "cron=" + strings.Trim(strings.Join(fields, " "), "\"'\u201c\u201d\u201e")
		}
		joined = append(joined, value)
	}
	return joined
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
	case "comments", "comments-limit":
		return applyTelegramCommentOption(&options.Comments, key, raw)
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
	case "comments":
		options.Comments.Mode = parsed.Comments.Mode
	case "comments-limit":
		options.Comments.Limit = parsed.Comments.Limit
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
