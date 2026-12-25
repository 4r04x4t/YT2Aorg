package cli

import (
	"fmt"
	"io"
	"slices"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// failedChecks lists the names of the required checks that failed.
func failedChecks(items []CheckItem) []string {
	var names []string
	for _, item := range items {
		if !item.OK && !item.Optional {
			names = append(names, item.Name)
		}
	}
	return names
}

// noteService says that a service has its own folder. Without this, somebody who
// is logged in as root enters the keys, or adds a job, where the service never
// looks. args are the beginning of the command that he should use instead.
func (u *ui) noteService(cmd *cobra.Command, deps Deps, paths config.Paths, args ...string) {
	if deps.ServiceCommand == nil {
		return
	}
	if command := deps.ServiceCommand(paths, args...); command != "" {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s\n\n  %s\n\n", u.t("cli.service_note"), command)
	}
}

// noteOwnQueue is noteService for a command that has just added something.
func (u *ui) noteOwnQueue(cmd *cobra.Command, deps Deps, args ...string) {
	if deps.Paths == nil {
		return
	}
	if paths, err := deps.Paths(); err == nil {
		u.noteService(cmd, deps, paths, args...)
	}
}

// finishSetup prints the checks at the end of a setup. Somebody who installs
// only the tools, as the web interface asks for, is told what is left; that is
// no failure of what the command did. Scripts still get the exit code.
func (u *ui) finishSetup(out io.Writer, items []CheckItem, f setupFlags) error {
	onlyTools := f.skipKeys && !f.skipTools && !f.nonInteractive
	missing := failedChecks(items)
	if onlyTools && len(missing) > 0 && !slices.Contains(missing, "yt-dlp") && !slices.Contains(missing, "deno") {
		u.printCheckLines(out, items)
		_, _ = fmt.Fprintln(out, "\n"+u.t("cli.setup.step_done"))
		return nil
	}
	if !u.printChecks(out, items) {
		return errIncomplete
	}
	return nil
}
