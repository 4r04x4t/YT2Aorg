package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type channelsFlags struct {
	configPath string
}

type channelPolicyFlags struct {
	collection string
	sections   string
	interval   time.Duration
	cron       string
	quiet      string
	delay      time.Duration
	maxVideos  int
	maxBytes   string
	backfill   bool
	extras     extrasFlags
	auto       bool
}

func newChannelsCmd(deps Deps, u *ui) *cobra.Command {
	var flags channelsFlags
	cmd := &cobra.Command{
		Use:   "channels",
		Short: "Manage watched channels and automatic archiving",
		Args:  cobra.NoArgs,
	}
	cmd.PersistentFlags().StringVar(&flags.configPath, "config", "", "configuration file (default: <config dir>/config.yaml)")
	cmd.AddCommand(
		newChannelsAddCmd(deps, u, &flags),
		newChannelsListCmd(deps, u, &flags),
		newChannelsPauseCmd(deps, u, &flags),
		newChannelsResumeCmd(deps, u, &flags),
		newChannelsRemoveCmd(deps, u, &flags),
		newChannelsSetCmd(deps, u, &flags),
		newChannelsChoicesCmd(deps, u, &flags),
	)
	return cmd
}

func newChannelsAddCmd(deps Deps, u *ui, parent *channelsFlags) *cobra.Command {
	flags := channelPolicyFlags{auto: true, interval: 15 * time.Minute}
	cmd := &cobra.Command{
		Use:   "add <url>",
		Short: "Add a watched channel or source",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if flags.collection == "" {
				return app.ErrCollectionRequired
			}
			return runChannels(cmd, deps, parent.configPath, func(service ChannelService) error {
				options, err := parseChannelPolicy(cmd, flags, args[0])
				if err != nil {
					return err
				}
				channel, err := service.Add(cmd.Context(), app.ChannelAdd{
					URL: args[0], Collection: flags.collection, Options: options, Auto: flags.auto,
				})
				if errors.Is(err, ports.ErrChannelExists) {
					return errors.New(u.t("cli.channels.exists", "id", sanitize(channel.ID)))
				}
				if errors.Is(err, app.ErrTwitchUnknown) {
					return errors.New(u.t("cli.channels.unknown_twitch", "url", sanitize(args[0])))
				}
				if err != nil {
					return err
				}
				u.noteOwnQueue(cmd, deps, "channels", "add")
				_, err = fmt.Fprintln(cmd.OutOrStdout(), u.channelAdded(channel))
				u.addedUnchecked(cmd, service, channel.ID)
				u.warnTwitchChannel(cmd.ErrOrStderr(), channel)
				return err
			})
		},
	}
	addChannelPolicyFlags(cmd, &flags)
	return cmd
}

// channelAdded says that a channel is watched, and that its older videos are left out
// unless somebody asks for them.
func (u *ui) channelAdded(channel domain.Channel) string {
	text := u.t("cli.channels.added", "id", sanitize(channel.ID))
	if _, onTwitch := app.TwitchLogin(channel); !channel.Options.Backfill && !onTwitch { // what Twitch still shows is archived anyway
		text += "\n" + u.t("cli.channels.new_only", "id", sanitize(channel.ID))
	}
	return text
}

func newChannelsListCmd(deps Deps, u *ui, parent *channelsFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List watched channels",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runChannels(cmd, deps, parent.configPath, func(service ChannelService) error {
				channels, err := service.List(cmd.Context(), domain.ChannelFilter{}, domain.ChannelPage{})
				if err != nil {
					return err
				}
				if len(channels) == 0 {
					u.noteOwnQueue(cmd, deps, "channels", "list")
					_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.channels.empty"))
					return err
				}
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.channels.header")); err != nil {
					return err
				}
				for _, channel := range channels {
					videos, err := videoStatesText(cmd.Context(), u, service, channel.ID)
					if err != nil {
						return err
					}
					_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\t%s\t%s\t%s\n",
						sanitize(channel.ID), u.yes(channel.Auto), u.yes(channel.Paused),
						sanitize(channel.Collection), sanitize(channel.URL), videos)
					if err != nil {
						return err
					}
					if app.SkipsStreams(channel) {
						if _, err := fmt.Fprintln(cmd.OutOrStdout(), "  "+u.t("cli.channels.skips_streams")); err != nil {
							return err
						}
					}
				}
				return u.printPauses(cmd, service, func(site string) bool {
					return slices.ContainsFunc(channels, func(channel domain.Channel) bool { return app.SiteOf(channel.URL) == site })
				})
			})
		},
	}
}

func videoStatesText(ctx context.Context, u *ui, service ChannelService, id string) (string, error) {
	videos, err := service.VideoStates(ctx, id)
	if err != nil {
		return "", err
	}
	var parts []string
	if !videos.Quiet() {
		parts = append(parts, u.t("cli.channels.videos",
			"waiting", strconv.Itoa(videos.Waiting), "streams", strconv.Itoa(videos.Streams),
			"members", strconv.Itoa(videos.Members), "unavailable", strconv.Itoa(videos.Unavailable)))
	}
	return cmp.Or(strings.Join(append(parts, u.twitchNotes(videos)...), "; "), "-"), nil
}

func newChannelsPauseCmd(deps Deps, u *ui, parent *channelsFlags) *cobra.Command {
	return channelActionCommand(
		"pause <channel-id>", "Pause automatic scans", deps, u, parent,
		func(ctx channelCommandContext, id string) error {
			return ctx.Service.Pause(ctx.Context, id)
		},
		"cli.channels.paused",
	)
}

func newChannelsResumeCmd(deps Deps, u *ui, parent *channelsFlags) *cobra.Command {
	return channelActionCommand(
		"resume <channel-id>", "Resume automatic scans", deps, u, parent,
		func(ctx channelCommandContext, id string) error {
			return ctx.Service.Resume(ctx.Context, id)
		},
		"cli.channels.resumed",
	)
}

func newChannelsRemoveCmd(deps Deps, u *ui, parent *channelsFlags) *cobra.Command {
	return channelActionCommand(
		"remove <channel-id>", "Remove a watched channel", deps, u, parent,
		func(ctx channelCommandContext, id string) error {
			return ctx.Service.Remove(ctx.Context, id)
		},
		"cli.channels.removed",
	)
}

func newChannelsSetCmd(deps Deps, u *ui, parent *channelsFlags) *cobra.Command {
	var flags channelPolicyFlags
	cmd := &cobra.Command{
		Use:   "set <channel-id>",
		Short: "Update channel settings",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runChannels(cmd, deps, parent.configPath, func(service ChannelService) error {
				channel, err := service.Get(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				if err := applyChannelPolicyFlags(cmd, &channel, flags); err != nil {
					return err
				}
				if err := service.Update(cmd.Context(), channel); err != nil {
					return err
				}
				u.noteOwnQueue(cmd, deps, "channels", "set")
				_, err = fmt.Fprintln(cmd.OutOrStdout(),
					u.t("cli.channels.updated", "id", sanitize(channel.ID)))
				u.warnTwitchChannel(cmd.ErrOrStderr(), channel)
				return err
			})
		},
	}
	addChannelPolicyFlags(cmd, &flags)
	return withMembersOnly(cmd, deps, u, parent)
}

type channelCommandContext struct {
	Context context.Context
	Service ChannelService
}

func channelActionCommand(
	use, short string,
	deps Deps,
	u *ui,
	parent *channelsFlags,
	action func(channelCommandContext, string) error,
	message string,
) *cobra.Command {
	return &cobra.Command{
		Use: use, Short: short, Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runChannels(cmd, deps, parent.configPath, func(service ChannelService) error {
				if err := action(channelCommandContext{Context: cmd.Context(), Service: service}, args[0]); err != nil {
					return err
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t(message, "id", sanitize(args[0])))
				return err
			})
		},
	}
}

func addChannelPolicyFlags(cmd *cobra.Command, flags *channelPolicyFlags) {
	fl := cmd.Flags()
	fl.StringVar(&flags.collection, "collection", "", "Internet Archive collection, required for a channel: your own, opensource_movies or test_collection")
	fl.StringVar(&flags.sections, "sections", "", "comma-separated channel sections (default: the section in the link, or videos,shorts,streams); "+twitchSectionHelp)
	fl.DurationVar(&flags.interval, "interval", flags.interval, "scan interval")
	fl.StringVar(&flags.cron, "cron", "", "five-field cron schedule")
	fl.StringVar(&flags.quiet, "quiet", "", "quiet hours HH:MM-HH:MM")
	fl.DurationVar(&flags.delay, "delay", 0, "delay after publication")
	fl.IntVar(&flags.maxVideos, "max-videos", 0, "maximum videos per day (0 = unlimited)")
	fl.StringVar(&flags.maxBytes, "max-bytes", "0", "maximum bytes per day (0 = unlimited)")
	fl.BoolVar(&flags.backfill, "backfill", false, "scan sections for older videos")
	flags.extras.add(cmd, "the server's config.yaml")
	fl.BoolVar(&flags.auto, "auto", flags.auto, "enable automatic archiving")
}

func parseChannelPolicy(cmd *cobra.Command, flags channelPolicyFlags, link string) (domain.ChannelOptions, error) {
	sections, err := parseChannelSections(flags.sections, link)
	if err != nil {
		return domain.ChannelOptions{}, err
	}
	quietStart, quietEnd, err := parseQuietHours(flags.quiet)
	if err != nil {
		return domain.ChannelOptions{}, err
	}
	size, err := config.ParseByteSize(flags.maxBytes)
	if err != nil {
		return domain.ChannelOptions{}, fmt.Errorf("--max-bytes: %w", err)
	}
	if flags.interval < 0 || flags.delay < 0 {
		return domain.ChannelOptions{}, errors.New("durations must not be negative")
	}
	interval := flags.interval
	if cmd.Flags().Changed("cron") && !cmd.Flags().Changed("interval") {
		interval = 0
	}
	options := domain.ChannelOptions{
		Sections: sections, Interval: interval, Cron: flags.cron,
		QuietStart: quietStart, QuietEnd: quietEnd, Delay: flags.delay,
		DailyVideos: flags.maxVideos, DailyBytes: int64(min(uint64(size), 1<<62)),
		Backfill: flags.backfill,
	}
	return options, flags.extras.apply(cmd, &options.Comments, &options.Chat)
}

func applyChannelPolicyFlags(
	cmd *cobra.Command,
	channel *domain.Channel,
	flags channelPolicyFlags,
) error {
	changed := cmd.Flags().Changed
	if changed("collection") {
		channel.Collection = flags.collection
	}
	if changed("auto") {
		channel.Auto = flags.auto
	}
	if changed("sections") {
		sections, err := parseChannelSections(flags.sections, channel.URL)
		if err != nil {
			return err
		}
		channel.Options.Sections = sections
	}
	if err := applyChannelScheduleFlags(cmd, channel, flags); err != nil {
		return err
	}
	return applyChannelLimitFlags(cmd, channel, flags)
}

func applyChannelScheduleFlags(
	cmd *cobra.Command,
	channel *domain.Channel,
	flags channelPolicyFlags,
) error {
	changed := cmd.Flags().Changed
	if changed("interval") {
		channel.Options.Interval = flags.interval
		if !changed("cron") {
			channel.Options.Cron = ""
		}
	}
	if changed("cron") {
		channel.Options.Cron = flags.cron
		if !changed("interval") {
			channel.Options.Interval = 0
		}
	}
	if changed("delay") {
		channel.Options.Delay = flags.delay
	}
	if changed("quiet") {
		start, end, err := parseQuietHours(flags.quiet)
		if err != nil {
			return err
		}
		channel.Options.QuietStart, channel.Options.QuietEnd = start, end
	}
	return nil
}

func applyChannelLimitFlags(
	cmd *cobra.Command,
	channel *domain.Channel,
	flags channelPolicyFlags,
) error {
	changed := cmd.Flags().Changed
	if changed("max-videos") {
		channel.Options.DailyVideos = flags.maxVideos
	}
	if changed("max-bytes") {
		size, err := config.ParseByteSize(flags.maxBytes)
		if err != nil {
			return fmt.Errorf("--max-bytes: %w", err)
		}
		channel.Options.DailyBytes = int64(min(uint64(size), 1<<62))
	}
	if changed("backfill") {
		channel.Options.Backfill = flags.backfill
	}
	return flags.extras.apply(cmd, &channel.Options.Comments, &channel.Options.Chat)
}

// parseChannelSections returns no sections for an empty list: the channel then
// gets the section its link names, or the default ones. The names for a Twitch
// channel are checked where it is stored.
func parseChannelSections(raw, link string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	if fromTwitch(link) {
		return strings.Split(raw, ","), nil
	}
	sections, err := parseSections(raw)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(sections))
	for i, section := range sections {
		names[i] = string(section)
	}
	return names, nil
}

func parseQuietHours(raw string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", nil
	}
	start, end, ok := strings.Cut(raw, "-")
	if !ok || start == "" || end == "" {
		return "", "", errors.New("--quiet must be HH:MM-HH:MM")
	}
	return start, end, nil
}

func runChannels(
	cmd *cobra.Command,
	deps Deps,
	configPath string,
	run func(ChannelService) error,
) (err error) {
	if deps.NewChannels == nil {
		return errNotWired
	}
	cfg, paths, err := commandConfig(cmd, deps, configPath)
	if err != nil {
		return err
	}
	service, err := deps.NewChannels(cmd.Context(), cfg, paths)
	if err != nil {
		return err
	}
	if service == nil {
		return errors.New("channel service dependency returned nil")
	}
	defer func() { err = errors.Join(err, service.Close()) }()
	return run(service)
}
