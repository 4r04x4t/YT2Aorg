package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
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
	u.printServerStatus(cmd.OutOrStdout(), status, cfg)
	if !status.Ready && !status.WebEnabled {
		return errors.New(u.t("cli.serve.not_ready"))
	}
	err = deps.Serve(cmd.Context(), cfg, paths)
	if cmd.Context().Err() != nil {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), u.t("stop.server"))
	} else if err != nil {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), u.t("stop.server_failed"))
	}
	// Only the stop signal makes a cancellation a normal end.
	if errors.Is(err, context.Canceled) && cmd.Context().Err() != nil {
		return nil
	}
	if err != nil && cmd.Context().Err() != nil {
		// A stopped command does not show its error, but this one is no
		// consequence of the stop.
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Error: %v\n", err)
	}
	return err
}

func (u *ui) printServerStatus(out io.Writer, status ServerStatus, cfg config.Config) {
	liveWorkers := max(cfg.Threads.Live, 1)
	_, _ = fmt.Fprintln(out, u.t("cli.serve.start"))
	u.printBotStatus(out, status)
	u.printWebStatus(out, status, cfg)
	_, _ = fmt.Fprintln(out, u.t("cli.serve.version", "version", status.Version))
	_, _ = fmt.Fprintln(out, u.t("cli.serve.storage",
		"data", status.DataDir, "database", status.Database,
		"workers", strconv.Itoa(status.Workers), "live", strconv.Itoa(liveWorkers)))
	for _, check := range status.Checks {
		state := u.t("cli.serve.check_failed")
		switch {
		case check.OK:
			state = u.t("cli.serve.check_ok")
		case check.Optional:
			state = u.t("cli.serve.check_warning")
		}
		detail, hint := u.checkText(check)
		_, _ = fmt.Fprintf(out, "%s %s: %s\n", state, CheckName(u.bundle, u.lang, check.Name), detail)
		if hint != "" && !check.OK {
			_, _ = fmt.Fprintln(out, u.t("cli.serve.check_fix", "hint", hint))
		}
	}
	if status.WebEnabled && !status.Ready {
		_, _ = fmt.Fprintln(out, "\n"+u.t("cli.serve.setup_mode"))
	}
}

// printBotStatus comes first: without Telegram the user must know at once how
// else to give the server work.
func (u *ui) printBotStatus(out io.Writer, status ServerStatus) {
	if status.BotEnabled {
		_, _ = fmt.Fprintln(out, u.t("cli.serve.bot_on", "users", strconv.Itoa(status.BotUsers)))
		return
	}
	reason := status.BotReason
	if reason != "" {
		reason = u.t("cli.serve.bot_reason." + reason)
	}
	_, _ = fmt.Fprintln(out, u.t("cli.serve.bot_off", "reason", reason))
	switch {
	case status.WebEnabled:
		_, _ = fmt.Fprintln(out, u.t("cli.serve.bot_off_web"))
	case status.JobsCommand != "":
		_, _ = fmt.Fprintln(out, u.t("cli.serve.bot_off_commands", "jobs", status.JobsCommand, "channels", status.ChannelsCommand))
	default:
		_, _ = fmt.Fprintln(out, u.t("cli.serve.bot_off_hint"))
	}
}
