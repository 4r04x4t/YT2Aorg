package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

// setupFlags are the options of `yt2aorg setup`.
type setupFlags struct {
	nonInteractive bool
	saveKeys       bool
	skipTools      bool
	skipKeys       bool
}

// newSetupCmd returns the "setup" command.
func newSetupCmd(deps Deps) *cobra.Command {
	var f setupFlags
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Install yt-dlp and Deno and configure your Internet Archive keys",
		Long: "Guided setup: installs or updates yt-dlp and Deno (checksum-verified), asks for your\n" +
			"Internet Archive S3 keys (the secret is not echoed) and stores them in ia.ini with\n" +
			"owner-only permissions, then runs `yt2aorg check`.\n\n" +
			"--non-interactive asks nothing; with --save-keys it stores the keys from\n" +
			"IA_ACCESS_KEY_ID and IA_SECRET_ACCESS_KEY (for scripts, containers and Colab).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSetup(cmd, deps, f)
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&f.nonInteractive, "non-interactive", false, "do not ask questions")
	fl.BoolVar(&f.saveKeys, "save-keys", false, "with --non-interactive: save the keys from the environment")
	fl.BoolVar(&f.skipTools, "skip-tools", false, "do not install or update yt-dlp and Deno")
	fl.BoolVar(&f.skipKeys, "skip-keys", false, "do not configure Internet Archive keys")
	return cmd
}

// runSetup installs tools, configures keys and runs the checks.
func runSetup(cmd *cobra.Command, deps Deps, f setupFlags) error {
	if deps.Setup == nil || deps.Prompt == nil || deps.Checker == nil || deps.Paths == nil {
		return errNotWired
	}
	out := cmd.OutOrStdout()
	paths, err := deps.Paths()
	if err != nil {
		return err
	}
	if !f.skipTools {
		progress := func(msg string) { _, _ = fmt.Fprintln(out, "  "+msg) }
		_, _ = fmt.Fprintln(out, "Installing tools into", paths.Bin)
		if err := deps.Setup.InstallTools(cmd.Context(), paths, progress); err != nil {
			return fmt.Errorf("install tools: %w", err)
		}
	}
	if !f.skipKeys {
		if err := setupKeys(cmd, deps, f, out); err != nil {
			return err
		}
	}
	_, _ = fmt.Fprintln(out, "\nChecking everything:")
	items, err := deps.Checker.Check(cmd.Context(), paths)
	if err != nil {
		return err
	}
	if !printChecks(out, items) {
		return errIncomplete
	}
	return nil
}

// setupKeys stores Internet Archive keys from the environment or the user.
func setupKeys(cmd *cobra.Command, deps Deps, f setupFlags, out io.Writer) error {
	if f.nonInteractive {
		if !f.saveKeys {
			return nil
		}
		access, secret := os.Getenv("IA_ACCESS_KEY_ID"), os.Getenv("IA_SECRET_ACCESS_KEY")
		if access == "" || secret == "" {
			return errors.New("--save-keys needs IA_ACCESS_KEY_ID and IA_SECRET_ACCESS_KEY in the environment")
		}
		return saveKeys(cmd, deps, out, access, secret)
	}
	if deps.Setup.HasCredentials() {
		answer, err := deps.Prompt.Line("Internet Archive keys are already configured. Replace them? [y/N] ")
		if err != nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(answer), "y") {
			return nil
		}
	}
	_, _ = fmt.Fprintln(out, "\nYour Internet Archive S3 keys are shown at https://archive.org/account/s3.php (sign in first).")
	access, err := deps.Prompt.Line("Access key: ")
	if err != nil {
		return err
	}
	secret, err := deps.Prompt.Secret("Secret key (not shown): ")
	if err != nil {
		return err
	}
	access, secret = strings.TrimSpace(access), strings.TrimSpace(secret)
	if access == "" || secret == "" {
		return errors.New("both the access key and the secret key are required")
	}
	return saveKeys(cmd, deps, out, access, secret)
}

// saveKeys stores the keys and reports where, never what.
func saveKeys(cmd *cobra.Command, deps Deps, out io.Writer, access, secret string) error {
	path, err := deps.Setup.SaveCredentials(cmd.Context(), access, secret)
	if err != nil {
		return fmt.Errorf("save keys: %w", err)
	}
	_, _ = fmt.Fprintln(out, "Keys saved to", path, "(readable only by you).")
	return nil
}
