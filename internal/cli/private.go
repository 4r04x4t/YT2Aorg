package cli

import (
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
)

func newPrivateCmd(deps Deps, u *ui) *cobra.Command {
	var configPath string
	cmd := &cobra.Command{
		Use:   "private",
		Short: "Manage the videos that are kept on this server and not published",
		Args:  cobra.NoArgs,
	}
	cmd.PersistentFlags().StringVar(&configPath, "config", "", "configuration file (default: <config dir>/config.yaml)")
	cmd.AddCommand(
		newPrivateListCmd(deps, u, &configPath),
		newPrivatePublishCmd(deps, u, &configPath),
		newPrivateRemoveCmd(deps, u, &configPath),
	)
	return cmd
}

func newPrivateListCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the kept videos",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withAccess(cmd, deps, u, *configPath, func(service *Access) error {
				items, listErr := service.Kept.List(cmd.Context(), service.Actor)
				if len(items) == 0 {
					u.noteOwnQueue(cmd, deps, "private", "list")
					return errors.Join(listErr, printLines(cmd.OutOrStdout(), []string{u.t("cli.private.empty")}))
				}
				lines := []string{u.t("cli.private.header")}
				for _, item := range items {
					state := "cli.private.kept"
					if item.Confirmed {
						state = "cli.private.confirmed"
					}
					lines = append(lines, fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s", item.Identifier, item.CapturedAt.UTC().Format(time.DateOnly),
						config.ByteSize(max(item.Size(), 0)), u.t(state), sanitize(item.Channel), sanitize(item.Title)))
				}
				return errors.Join(listErr, printLines(cmd.OutOrStdout(), lines))
			})
		},
	}
}

func newPrivatePublishCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "publish <identifier>",
		Short: "Publish a kept video on archive.org and delete it here",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withAccess(cmd, deps, u, *configPath, func(service *Access) error {
				item, err := service.Kept.Item(cmd.Context(), service.Actor, args[0])
				if err != nil {
					return err
				}
				publish := func() (string, error) { return service.Kept.Publish(cmd.Context(), service.Actor, args[0]) }
				page, err := publish()
				if errors.Is(err, access.ErrConfirmationNeeded) {
					var confirmed bool
					if confirmed, err = confirmPublishing(cmd, deps, u, service, access.TargetOf(item)); err != nil || !confirmed {
						return err
					}
					page, err = publish()
				}
				if err != nil {
					return err
				}
				return printLines(cmd.OutOrStdout(), []string{u.t("cli.private.published", "url", page)})
			})
		},
	}
}

func newPrivateRemoveCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "remove <identifier>",
		Short: "Delete a kept video from this server",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withAccess(cmd, deps, u, *configPath, func(service *Access) error {
				item, err := service.Kept.Item(cmd.Context(), service.Actor, args[0])
				if err != nil {
					return err
				}
				if !yes {
					if deps.Prompt == nil {
						return errNotWired
					}
					answer, err := deps.Prompt.Line(cmd.Context(), u.t("cli.private.ask_remove", "title", sanitize(item.Title), "id", item.Identifier)+" ")
					if err != nil {
						return err
					}
					if answer != item.Identifier {
						return printLines(cmd.OutOrStdout(), []string{u.t("cli.members.unchanged")})
					}
				}
				if err := service.Kept.Remove(cmd.Context(), service.Actor, args[0]); err != nil {
					return err
				}
				return printLines(cmd.OutOrStdout(), []string{u.t("cli.private.removed", "id", item.Identifier)})
			})
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask")
	return cmd
}
