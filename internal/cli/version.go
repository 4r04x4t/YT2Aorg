package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
)

// newVersionCmd returns the "version" command, which prints build metadata.
func newVersionCmd(info buildinfo.Info) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the yt2aorg version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), info)
			return err
		},
	}
}
