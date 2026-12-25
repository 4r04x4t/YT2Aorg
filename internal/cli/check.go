package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// newCheckCmd returns the "check" command.
func newCheckCmd(deps Deps, u *ui) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Check that tools, keys and directories are ready",
		Long:  "Check yt-dlp, Deno, ffmpeg, the Internet Archive keys and free disk space.\n\nExit codes: 0 ready, 1 error, 3 something required is missing.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runCheck(cmd, deps, u, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print one JSON object per line, for other programs")
	return cmd
}

// runCheck prints the checks and fails when a required one failed.
func runCheck(cmd *cobra.Command, deps Deps, u *ui, asJSON bool) error {
	if deps.Checker == nil || deps.Paths == nil {
		return errNotWired
	}
	paths, err := deps.Paths()
	if err != nil {
		return err
	}
	u.noteService(cmd, deps, paths, "check")
	items, err := deps.Checker.Check(cmd.Context(), paths)
	if err != nil {
		return err
	}
	if asJSON {
		return u.checksForPrograms(cmd.OutOrStdout(), items)
	}
	if !u.printChecks(cmd.OutOrStdout(), items) {
		return errIncomplete
	}
	return nil
}

// checkText returns the detail and the hint of it, in the user's language where
// they have a message.
func (u *ui) checkText(it CheckItem) (detail, hint string) {
	detail, hint = it.Detail, it.Hint
	if it.DetailKey != "" {
		detail = u.t(it.DetailKey, it.Args...)
	}
	if it.HintKey != "" {
		hint = u.t(it.HintKey, it.Args...)
	}
	return detail, hint
}

// CheckName is the name of a readiness check in lang. Tools keep their own names.
func CheckName(bundle *i18n.Bundle, lang, name string) string {
	key := "check.name." + strings.ReplaceAll(strings.ToLower(name), " ", "_")
	if text := bundle.T(lang, key, nil); text != key {
		return text
	}
	return name
}

// checksForPrograms prints the checks as JSON lines. The reason is the name of the check,
// which is the same in every language, and the text is for people.
func (u *ui) checksForPrograms(w io.Writer, items []CheckItem) error {
	out := runOutput{u: u, out: w, json: true}
	var failed error
	for _, it := range items {
		status := "ok"
		switch {
		case !it.OK && it.Optional:
			status = "warn"
		case !it.OK:
			status, failed = "fail", errIncomplete
		}
		detail, hint := u.checkText(it)
		if it.OK {
			hint = ""
		}
		out.print(outputLine{Type: lineCheck, Status: status, Reason: it.Name, Hint: hint,
			Text: CheckName(u.bundle, u.lang, it.Name) + ": " + detail})
	}
	return failed
}

// printChecks prints one line per check and returns whether all required
// checks passed. The marks are the same in every language: scripts look for them.
func (u *ui) printChecks(w io.Writer, items []CheckItem) bool {
	ready := u.printCheckLines(w, items)
	if ready {
		_, _ = fmt.Fprintln(w, "\n"+u.t("cli.check.ready"))
	} else {
		_, _ = fmt.Fprintln(w, "\n"+u.t("cli.check.missing"))
	}
	return ready
}

func (u *ui) printCheckLines(w io.Writer, items []CheckItem) bool {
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
		detail, hint := u.checkText(it)
		_, _ = fmt.Fprintf(w, "[%s] %-24s %s\n", mark, CheckName(u.bundle, u.lang, it.Name), detail)
		if !it.OK && hint != "" {
			_, _ = fmt.Fprintln(w, "       "+u.t("cli.check.fix", "hint", hint))
		}
	}
	return ready
}
