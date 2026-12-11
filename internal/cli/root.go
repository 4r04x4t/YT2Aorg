// Package cli builds the yt2aorg command tree. Commands stay thin: they parse
// flags and arguments and delegate the work to use cases.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// Exit codes returned by Execute.
const (
	// ExitOK means every video was archived or intentionally skipped.
	ExitOK = 0
	// ExitError means the command could not run (usage, config, setup).
	ExitError = 1
	// ExitIncomplete means at least one video failed or is blocked.
	ExitIncomplete = 3
)

// errIncomplete signals ExitIncomplete without printing another message.
var errIncomplete = errors.New("some videos were not archived")

// Execute runs the yt2aorg command line with args (without the program name)
// and returns the process exit code (ExitOK, ExitError or ExitIncomplete).
// deps supplies the archiving engine and directories; commands that need a
// missing dependency fail with ExitError.
func Execute(ctx context.Context, args []string, stdout, stderr io.Writer, info buildinfo.Info, deps Deps) int {
	bundle, err := i18n.Load()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "Error: %v\n", err)
		return ExitError
	}
	root := newRootCmd(info, deps, &ui{bundle: bundle, lang: i18n.Fallback})
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)

	if err := root.ExecuteContext(ctx); err != nil {
		if errors.Is(err, errIncomplete) {
			return ExitIncomplete
		}
		_, _ = fmt.Fprintf(stderr, "Error: %v\n", err)
		return ExitError
	}
	return ExitOK
}

// newRootCmd returns the root command with every subcommand attached.
func newRootCmd(info buildinfo.Info, deps Deps, u *ui) *cobra.Command {
	var lang string
	root := &cobra.Command{
		Use:           "yt2aorg",
		Short:         "Archive online videos to the Internet Archive",
		Long:          "yt2aorg downloads videos from any site yt-dlp supports and uploads them,\nwith full metadata, to the Internet Archive (archive.org).",
		Version:       info.String(),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate("{{.Version}}\n")
	root.PersistentFlags().StringVar(&lang, "lang", "", "language of messages: en or hu (default: from YT2AORG_LANG or LANG)")
	root.PersistentPreRun = func(*cobra.Command, []string) { u.lang = detectLanguage(lang, deps.Lang) }
	root.AddCommand(
		newVersionCmd(info),
		newArchiveCmd(deps, u),
		newCheckCmd(deps, u),
		newSetupCmd(deps, u),
		newServeCmd(deps, u),
		newJobsCmd(deps, u),
		newChannelsCmd(deps, u),
		newProxiesCmd(deps, u),
		newSessionsCmd(deps, u),
	)
	return root
}
