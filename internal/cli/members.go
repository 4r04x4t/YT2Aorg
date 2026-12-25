package cli

import (
	"fmt"
	"net/url"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const membersOnlyFlag = "members-only"

// withMembersOnly adds --members-only to `channels set`. The channel need not be
// watched: the choice also counts for single links.
func withMembersOnly(cmd *cobra.Command, deps Deps, u *ui, parent *channelsFlags) *cobra.Command {
	var raw string
	cmd.Flags().StringVar(&raw, membersOnlyFlag, "",
		"members-only, premium and private videos: skip, keep-private or publish (use all as the channel ID for every other channel)")
	update := cmd.RunE
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed(membersOnlyFlag) {
			if err := setMembersOnly(cmd, deps, u, parent, args[0], raw); err != nil {
				return err
			}
			if onlyMembersOnly(cmd) {
				return nil
			}
		}
		return update(cmd, args)
	}
	return cmd
}

func onlyMembersOnly(cmd *cobra.Command) bool {
	only := true
	cmd.LocalNonPersistentFlags().VisitAll(func(flag *pflag.Flag) {
		only = only && (!flag.Changed || flag.Name == membersOnlyFlag)
	})
	return only
}

func setMembersOnly(cmd *cobra.Command, deps Deps, u *ui, parent *channelsFlags, id, raw string) error {
	mode, err := domain.ParseMembersMode(raw)
	if err != nil {
		return u.accessError(access.ErrUnknownMode)
	}
	target, err := access.ParseTarget(id)
	if err != nil {
		return u.accessError(err)
	}
	if target.Channel != "" && target.Site == "" {
		if target.Site, err = watchedSite(cmd, deps, parent, target.Channel); err != nil {
			return err
		}
	}
	return withAccess(cmd, deps, u, parent.configPath, func(service *Access) error {
		if mode == domain.MembersPublish {
			confirmed, err := confirmPublishing(cmd, deps, u, service, target)
			if err != nil || !confirmed {
				return err
			}
		} else if err := service.Choices.Choose(cmd.Context(), service.Actor, target, mode); err != nil {
			return err
		}
		u.noteOwnQueue(cmd, deps, "channels", "set")
		lines := []string{u.t("cli.members.set", "channel", u.targetText(target), "choice", u.t("access.mode."+string(mode)))}
		if target.MayNotApply() {
			lines = append(lines, u.t("cli.members.may_not_apply", "site", target.Site))
		}
		if target == (access.Target{}) {
			standing, err := confirmedVideos(cmd, service)
			if err != nil {
				return err
			}
			if standing > 0 {
				lines = append(lines, u.t("cli.members.videos_stand", "count", strconv.Itoa(standing)))
			}
		}
		return printLines(cmd.OutOrStdout(), lines)
	})
}

// confirmedVideos counts the single videos that have a confirmation of their own.
// The general choice does not touch them.
func confirmedVideos(cmd *cobra.Command, service *Access) (int, error) {
	all, err := service.Choices.All(cmd.Context())
	if err != nil {
		return 0, err
	}
	count := 0
	for _, proof := range all.Confirmations {
		if proof.Scope == domain.ConfirmVideo && proof.WithdrawnAt.IsZero() {
			count++
		}
	}
	return count, nil
}

// watchedSite returns the site of a watched source that is not a channel.
func watchedSite(cmd *cobra.Command, deps Deps, parent *channelsFlags, id string) (site string, err error) {
	err = runChannels(cmd, deps, parent.configPath, func(service ChannelService) error {
		channel, err := service.Get(cmd.Context(), id)
		if err != nil {
			return err
		}
		parsed, err := url.Parse(channel.URL)
		if err != nil {
			return err
		}
		site, err = domain.NormalizeSite(parsed.Hostname())
		return err
	})
	return site, err
}

// confirmPublishing shows the statement and records that it was confirmed. The
// administrator has to repeat the ID, so that nobody agrees by pressing Enter.
func confirmPublishing(cmd *cobra.Command, deps Deps, u *ui, service *Access, target access.Target) (bool, error) {
	id := target.Channel
	if target.Video != "" {
		id = target.Video
	}
	if id == "" || target.Site == "" {
		return false, access.ErrNotOneChannel
	}
	if deps.Prompt == nil {
		return false, errNotWired
	}
	statement := service.Choices.Statement(u.lang, target)
	if err := printLines(cmd.OutOrStdout(), []string{"", statement, "", u.t("cli.members.recorded")}); err != nil {
		return false, err
	}
	answer, err := deps.Prompt.Line(cmd.Context(), u.t("cli.members.ask", "id", id)+" ")
	if err != nil {
		return false, err
	}
	if answer != id {
		return false, printLines(cmd.OutOrStdout(), []string{u.t("cli.members.unchanged")})
	}
	_, err = service.Choices.Publish(cmd.Context(), service.Actor, target, u.lang, statement)
	return err == nil, err
}

func (u *ui) targetText(target access.Target) string {
	if target.Channel == "" {
		return u.t("cli.members.everything")
	}
	return sanitize(target.Channel) + " (" + target.Site + ")"
}

func newChannelsWithdrawCmd(deps Deps, u *ui, parent *channelsFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "withdraw <ID of the confirmation>",
		Short: "Withdraw a confirmation, so that nothing more is published because of it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withAccess(cmd, deps, u, parent.configPath, func(service *Access) error {
				withdrawn, err := service.Choices.Withdraw(cmd.Context(), service.Actor, args[0])
				if err != nil {
					return err
				}
				u.noteOwnQueue(cmd, deps, "channels", "choices", "withdraw")
				return printLines(cmd.OutOrStdout(), []string{
					u.t("cli.members.withdrawn_now", "statement", sanitize(withdrawn.Statement))})
			})
		},
	}
}

// newChannelsChoicesCmd lists the choices and the confirmations.
func newChannelsChoicesCmd(deps Deps, u *ui, parent *channelsFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "choices",
		Short: "List what happens with members-only, premium and private videos",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withAccess(cmd, deps, u, parent.configPath, func(service *Access) error {
				all, err := service.Choices.All(cmd.Context())
				if err != nil {
					return err
				}
				var lines []string
				general := domain.MembersSkip
				for _, rule := range all.Rules {
					if rule.Channel == "" {
						general = rule.Mode
						continue
					}
					// Without its confirmation, publish means keep-private.
					ruling := access.RulingFor(all, access.Content{Site: rule.Site, Channel: rule.Channel})
					lines = append(lines, u.t("cli.members.choice", "channel",
						u.targetText(access.Target{Site: rule.Site, Channel: rule.Channel}), "choice", u.t("access.mode."+string(ruling.Mode))))
				}
				lines = append(lines, u.t("cli.members.choice", "channel", u.t("cli.members.everything"), "choice", u.t("access.mode."+string(general))))
				for _, proof := range all.Confirmations {
					lines = append(lines, "", u.confirmationText(proof))
				}
				return printLines(cmd.OutOrStdout(), lines)
			})
		},
	}
	cmd.AddCommand(newChannelsWithdrawCmd(deps, u, parent))
	return cmd
}

func (u *ui) confirmationText(proof domain.Confirmation) string {
	text := u.t("cli.members.confirmation", "id", proof.ID, "time", formatJobTime(proof.ConfirmedAt),
		"user", sanitize(proof.UserName), "statement", sanitize(proof.Statement))
	if !proof.WithdrawnAt.IsZero() {
		text += " " + u.t("cli.members.withdrawn", "time", formatJobTime(proof.WithdrawnAt))
	}
	return text
}

// noteMembersFlag tells that --include-members-only and the setting of the same
// name no longer decide anything.
func (u *ui) noteMembersFlag(cmd *cobra.Command, used bool) {
	if used {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), u.t("cli.members.old_flag"))
	}
}
