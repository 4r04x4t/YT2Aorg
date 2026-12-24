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
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// minUserChannelInterval keeps one user from making the server ask a site
	// all the time. Administrators may choose any schedule.
	minUserChannelInterval = 5 * time.Minute
	// channelLookupFactor stretches the lookup timeout of links: finding the
	// permanent ID behind a handle may list every video of a large channel. It
	// does not apply when there is only one lookup for channels and links.
	channelLookupFactor = 10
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
	channels, err := b.channels.List(ctx, filter, domain.ChannelPage{Limit: 200})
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
		videos, err := b.channels.VideoStates(ctx, channel.ID)
		if err != nil {
			return err
		}
		if videos != (app.ChannelVideoStates{}) {
			lines[i] += "\n" + b.t(lang, "bot.channel_videos", map[string]string{
				"waiting": strconv.Itoa(videos.Waiting), "streams": strconv.Itoa(videos.Streams),
				"members": strconv.Itoa(videos.Members), "unavailable": strconv.Itoa(videos.Unavailable),
			})
		}
	}
	return b.sendText(ctx, chatID, strings.Join(lines, "\n"))
}

func (b *Bot) channelAdd(ctx context.Context, user User, chatID int64, lang string, parts []string) error {
	if len(parts) < 4 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_usage"))
	}
	options, auto, err := parseTelegramChannelOptions(joinCronFields(parts[4:]))
	if err != nil {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_invalid"))
	}
	if tooFrequent(user, options) {
		return b.sendText(ctx, chatID, b.intervalMessage(lang))
	}
	channel, err := b.addChannel(ctx, user, app.ChannelAdd{
		URL: parts[2], Collection: parts[3], Options: options,
		Auto: auto, UserID: user.ID, ChatID: chatID,
	})
	if errors.Is(err, ports.ErrChannelExists) {
		if user.Role != RoleAdmin && channel.UserID != user.ID {
			return b.sendText(ctx, chatID, b.t(lang, "bot.channel_exists_other"))
		}
		return b.sendText(ctx, chatID, b.t(lang, "bot.channel_exists", map[string]string{"id": botText(channel.ID)}))
	}
	if err != nil {
		return b.channelAccessError(ctx, chatID, lang, err)
	}
	return b.sendText(ctx, chatID, b.t(lang, "bot.channel_added", map[string]string{"id": botText(channel.ID)}))
}

// addChannel registers a channel within the limits that ordinary links have:
// the same address policy and the same number of lookups at once. Of these,
// channels that need a long lookup use one at a time, so that the users' links
// are still answered meanwhile.
func (b *Bot) addChannel(ctx context.Context, user User, input app.ChannelAdd) (domain.Channel, error) {
	target, err := links.Parse(input.URL)
	if err != nil {
		return domain.Channel{}, err
	}
	checkCtx, cancelCheck := context.WithTimeout(ctx, b.resolveTimeout)
	defer cancelCheck()
	if target.Kind == links.KindChannel && target.ChannelID == "" {
		release, err := b.channels.ReserveLookup(checkCtx)
		if err != nil {
			return domain.Channel{}, err
		}
		defer release()
	}
	select {
	case b.resolveSlots <- struct{}{}:
		defer func() { <-b.resolveSlots }()
	case <-checkCtx.Done():
		return domain.Channel{}, checkCtx.Err()
	}
	if b.urlPolicy != nil {
		if err := b.urlPolicy.Validate(checkCtx, target.Canonical, user.Role == RoleAdmin); err != nil {
			return domain.Channel{}, err
		}
	}
	limit := b.resolveTimeout
	if cap(b.resolveSlots) > 1 {
		limit *= channelLookupFactor
	}
	addCtx, cancelAdd := context.WithTimeout(ctx, limit)
	defer cancelAdd()
	return b.channels.Add(addCtx, input)
}

// tooFrequent reports a schedule that only an administrator may use. Settings
// that cannot be read are refused later, with their own message.
func tooFrequent(user User, options domain.ChannelOptions) bool {
	shortest, err := app.ShortestCheckInterval(options)
	return user.Role != RoleAdmin && err == nil && shortest > 0 && shortest < minUserChannelInterval
}

func (b *Bot) intervalMessage(lang string) string {
	return b.t(lang, "bot.channel_interval_short", map[string]string{
		"minutes": strconv.Itoa(int(minUserChannelInterval / time.Minute)),
	})
}

func (b *Bot) channelAction(ctx context.Context, user User, chatID int64, lang, action string, parts []string) error {
	if len(parts) != 3 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_usage"))
	}
	channel, err := b.ownedChannel(ctx, user, parts[2])
	if err != nil {
		return b.channelAccessError(ctx, chatID, lang, err)
	}
	message := "bot.channel_paused"
	switch action {
	case "pause":
		err = b.channels.Pause(ctx, channel.ID)
	case "resume":
		message, err = "bot.channel_resumed", b.channels.Resume(ctx, channel.ID)
	case "remove":
		message, err = "bot.channel_removed", b.channels.Remove(ctx, channel.ID)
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
	channel, err := b.ownedChannel(ctx, user, parts[2])
	if err != nil {
		return b.channelAccessError(ctx, chatID, lang, err)
	}
	before := channel.Options
	if err := applyTelegramChannelValues(&channel, joinCronFields(parts[3:])); err != nil {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_invalid"))
	}
	changed := channel.Options.Interval != before.Interval || channel.Options.Cron != before.Cron
	if changed && tooFrequent(user, channel.Options) {
		return b.sendText(ctx, chatID, b.intervalMessage(lang))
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

// channelAccessError explains the errors a user can act on; every other one is
// returned and answered with a general message.
func (b *Bot) channelAccessError(ctx context.Context, chatID int64, lang string, err error) error {
	key := ""
	switch {
	case errors.Is(err, domain.ErrChannelNotFound):
		key = "bot.channel_missing"
	case errors.Is(err, app.ErrInvalidChannelPolicy):
		key = "bot.channels_invalid"
	case errors.Is(err, domain.ErrLinkNotAllowed):
		key = "bot.link_not_allowed"
	case errors.Is(err, domain.ErrUnsafeLink):
		key = "bot.link_unsafe"
	case errors.Is(err, domain.ErrBotCheck):
		key = "bot.channel_bot_check"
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
