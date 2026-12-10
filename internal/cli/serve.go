package cli

import (
	"context"
	"errors"
	"fmt"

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
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.serve.start"))
	err = deps.Serve(cmd.Context(), cfg, paths)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
