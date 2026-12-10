// Package cli builds the yt2aorg command tree. Commands stay thin: they parse
// flags and arguments and delegate the work to use cases.
package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
)

// Execute runs the yt2aorg command line with args (without the program name)
// and returns the process exit code: 0 on success, 1 on any error.
func Execute(ctx context.Context, args []string, stdout, stderr io.Writer, info buildinfo.Info) int {
	root := newRootCmd(info)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)

	if err := root.ExecuteContext(ctx); err != nil {
		_, _ = fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	return 0
}

// newRootCmd returns the root command with every subcommand attached.
func newRootCmd(info buildinfo.Info) *cobra.Command {
	root := &cobra.Command{
		Use:           "yt2aorg",
		Short:         "Archive online videos to the Internet Archive",
		Long:          "yt2aorg downloads videos from any site yt-dlp supports and uploads them,\nwith full metadata, to the Internet Archive (archive.org).",
		Version:       info.String(),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate("{{.Version}}\n")
	root.AddCommand(newVersionCmd(info))
	return root
}
