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
func newSetupCmd(deps Deps, u *ui) *cobra.Command {
	var f setupFlags
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Install tools, configure Internet Archive keys, and prepare encrypted storage",
		Long: "Guided setup: installs or updates yt-dlp and Deno (checksum-verified), asks for your\n" +
			"Internet Archive S3 keys (the secret is not echoed) and stores them in ia.ini with\n" +
			"owner-only permissions, creates an owner-only encryption key, then runs `yt2aorg check`.\n\n" +
			"--non-interactive asks nothing; with --save-keys it stores the keys from\n" +
			"IA_ACCESS_KEY_ID and IA_SECRET_ACCESS_KEY (for scripts, containers and Colab).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSetup(cmd, deps, u, f)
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
func runSetup(cmd *cobra.Command, deps Deps, u *ui, f setupFlags) error {
	if deps.Setup == nil || deps.Prompt == nil || deps.Checker == nil || deps.Paths == nil {
		return errNotWired
	}
	out := cmd.OutOrStdout()
	paths, err := deps.Paths()
	if err != nil {
		return err
	}
	if err := deps.Setup.EnsureSecretKey(cmd.Context(), paths); err != nil {
		return fmt.Errorf("prepare encrypted storage: %w", err)
	}
	_, _ = fmt.Fprintln(out, u.t("cli.setup.secret_key_ready"))
	if !f.skipTools {
		progress := func(msg string) { _, _ = fmt.Fprintln(out, "  "+msg) }
		_, _ = fmt.Fprintln(out, u.t("cli.setup.installing_into", "dir", paths.Bin))
		if err := deps.Setup.InstallTools(cmd.Context(), paths, progress); err != nil {
			return fmt.Errorf("install tools: %w", err)
		}
	}
	if !f.skipKeys {
		if err := setupKeys(cmd, deps, u, f, out); err != nil {
			return err
		}
	}
	_, _ = fmt.Fprintln(out, "\n"+u.t("cli.setup.checking"))
	items, err := deps.Checker.Check(cmd.Context(), paths)
	if err != nil {
		return err
	}
	if !u.printChecks(out, items) {
		return errIncomplete
	}
	return nil
}

// setupKeys stores Internet Archive keys from the environment or the user.
func setupKeys(cmd *cobra.Command, deps Deps, u *ui, f setupFlags, out io.Writer) error {
	if f.nonInteractive {
		if !f.saveKeys {
			return nil
		}
		access, secret := os.Getenv("IA_ACCESS_KEY_ID"), os.Getenv("IA_SECRET_ACCESS_KEY")
		if access == "" || secret == "" {
			return errors.New("--save-keys needs IA_ACCESS_KEY_ID and IA_SECRET_ACCESS_KEY in the environment")
		}
		return saveKeys(cmd, deps, u, out, access, secret)
	}
	if deps.Setup.HasCredentials() {
		answer, err := deps.Prompt.Line(u.t("cli.setup.keys_exist_prompt"))
		if err != nil {
			return err
		}
		if a := strings.TrimSpace(answer); !strings.EqualFold(a, "y") && !strings.EqualFold(a, u.t("prompt.yes")) {
			return nil
		}
	}
	_, _ = fmt.Fprintln(out, "\n"+u.t("cli.setup.keys_where"))
	access, err := deps.Prompt.Line(u.t("cli.setup.access_prompt"))
	if err != nil {
		return err
	}
	secret, err := deps.Prompt.Secret(u.t("cli.setup.secret_prompt"))
	if err != nil {
		return err
	}
	access, secret = strings.TrimSpace(access), strings.TrimSpace(secret)
	if access == "" || secret == "" {
		return errors.New("both the access key and the secret key are required")
	}
	return saveKeys(cmd, deps, u, out, access, secret)
}

// saveKeys stores the keys and reports where, never what.
func saveKeys(cmd *cobra.Command, deps Deps, u *ui, out io.Writer, access, secret string) error {
	path, err := deps.Setup.SaveCredentials(cmd.Context(), access, secret)
	if err != nil {
		return fmt.Errorf("save keys: %w", err)
	}
	_, _ = fmt.Fprintln(out, u.t("cli.setup.keys_saved", "path", path))
	return nil
}
