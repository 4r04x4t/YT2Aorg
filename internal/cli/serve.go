package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"
)

type serveFlags struct {
	configPath string
}

func newServeCmd(deps Deps, u *ui) *cobra.Command {
	var flags serveFlags
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the self-hosted job server",
		Long:  "Run the durable archive queue and local worker pool until stopped.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runServe(cmd, deps, u, flags)
		},
	}
	cmd.Flags().StringVar(&flags.configPath, "config", "", "configuration file (default: <config dir>/config.yaml)")
	return cmd
}

func runServe(cmd *cobra.Command, deps Deps, u *ui, flags serveFlags) error {
	if deps.Serve == nil {
		return errNotWired
	}
	cfg, paths, err := commandConfig(cmd, deps, flags.configPath)
	if err != nil {
		return err
	}
	if deps.ServerStatus == nil {
		return errNotWired
	}
	status, err := deps.ServerStatus(cmd.Context(), cfg, paths)
	if err != nil {
		return err
	}
	u.printServerStatus(cmd.OutOrStdout(), status)
	if !status.Ready {
		return errors.New(u.t("cli.serve.not_ready"))
	}
	err = deps.Serve(cmd.Context(), cfg, paths)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func (u *ui) printServerStatus(out io.Writer, status ServerStatus) {
	_, _ = fmt.Fprintln(out, u.t("cli.serve.start"))
	_, _ = fmt.Fprintln(out, u.t("cli.serve.version", "version", status.Version))
	_, _ = fmt.Fprintln(out, u.t("cli.serve.storage",
		"data", status.DataDir, "database", status.Database, "workers", strconv.Itoa(status.Workers)))
	for _, check := range status.Checks {
		state := u.t("cli.serve.check_failed")
		if check.OK {
			state = u.t("cli.serve.check_ok")
		}
		_, _ = fmt.Fprintf(out, "%s %s: %s\n", state, check.Name, check.Detail)
		if check.Hint != "" && !check.OK {
			_, _ = fmt.Fprintln(out, u.t("cli.serve.check_fix", "hint", check.Hint))
		}
	}
	if status.BotEnabled {
		_, _ = fmt.Fprintln(out, u.t("cli.serve.bot_on", "users", strconv.Itoa(status.BotUsers)))
		return
	}
	reason := status.BotReason
	if reason != "" {
		reason = u.t("cli.serve.bot_reason." + reason)
	}
	_, _ = fmt.Fprintln(out, u.t("cli.serve.bot_off", "reason", reason))
}
