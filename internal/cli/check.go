package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

// newCheckCmd returns the "check" command.
func newCheckCmd(deps Deps, u *ui) *cobra.Command {
	return &cobra.Command{
		Use:   "check",
		Short: "Check that tools, keys and directories are ready",
		Long:  "Check yt-dlp, Deno, ffmpeg, the Internet Archive keys and free disk space.\n\nExit codes: 0 ready, 1 error, 3 something required is missing.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runCheck(cmd, deps, u)
		},
	}
}

// runCheck prints the checks and fails when a required one failed.
func runCheck(cmd *cobra.Command, deps Deps, u *ui) error {
	if deps.Checker == nil || deps.Paths == nil {
		return errNotWired
	}
	paths, err := deps.Paths()
	if err != nil {
		return err
	}
	items, err := deps.Checker.Check(cmd.Context(), paths)
	if err != nil {
		return err
	}
	if !u.printChecks(cmd.OutOrStdout(), items) {
		return errIncomplete
	}
	return nil
}

// printChecks prints one line per check and returns whether all required
// checks passed.
func (u *ui) printChecks(w io.Writer, items []CheckItem) bool {
	ready := true
	for _, it := range items {
		mark := "ok  "
		switch {
		case !it.OK && it.Optional:
			mark = "warn"
		case !it.OK:
			mark = "FAIL"
			ready = false
		}
		_, _ = fmt.Fprintf(w, "[%s] %-24s %s\n", mark, it.Name, it.Detail)
		if !it.OK && it.Hint != "" {
			_, _ = fmt.Fprintln(w, "       "+u.t("cli.check.fix", "hint", it.Hint))
		}
	}
	if ready {
		_, _ = fmt.Fprintln(w, "\n"+u.t("cli.check.ready"))
	} else {
		_, _ = fmt.Fprintln(w, "\n"+u.t("cli.check.missing"))
	}
	return ready
}
