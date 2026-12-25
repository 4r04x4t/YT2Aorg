package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ServerCare looks after the data of a server: before an update, a move or a removal,
// and when developers need to see what went wrong. The installer uses it as the account
// of the service.
type ServerCare interface {
	// Overview tells what the server does and what exists only on this computer. It
	// changes nothing. The error is fs.ErrNotExist when there is no job list.
	Overview(ctx context.Context, cfg config.Config, paths config.Paths) (ServerOverview, error)
	// Backup writes a complete, checked copy of the job list to out.
	Backup(ctx context.Context, cfg config.Config, paths config.Paths, out io.Writer) (ServerBackup, error)
	// PutBack replaces the job list by a copy that Backup made.
	PutBack(ctx context.Context, cfg config.Config, paths config.Paths, in io.Reader) error
	// TakeOver continues with the job list of another server. source is a folder or a
	// file, or "-" for in.
	TakeOver(ctx context.Context, cfg config.Config, paths config.Paths, source string, in io.Reader) (TakenOver, error)
	// Support writes a bundle for developers to out. in holds what the installer has
	// collected, or is nil. problem is the reason why cfg could not be read.
	Support(ctx context.Context, cfg config.Config, problem error, paths config.Paths, in io.Reader, out io.Writer) error
	// Prepare writes the first config.yaml of a server and reports whether it did.
	Prepare(paths config.Paths) (created bool, err error)
	// HasBot reports a stored Telegram token.
	HasBot(cfg config.Config, paths config.Paths) bool
	// SaveBot stores the token, and the user who may use the bot unless admin is 0.
	SaveBot(cfg config.Config, paths config.Paths, token string, admin int64) error
}

// ServerOverview is what a stop, a move or a removal of the server is about.
type ServerOverview struct {
	domain.QueueOverview
	// Downloads are videos on the disk that wait for their upload, Private those that
	// are kept on purpose.
	Downloads, Private FolderTotal
}

// FolderTotal sums up folders.
type FolderTotal struct {
	Count int
	Bytes int64
}

// ServerBackup describes a copy of the job list.
type ServerBackup struct {
	Format int
	SHA256 string
}

// TakenOver is the result of `yt2aorg server take-over`.
type TakenOver struct {
	// Whole reports that this server had no work of its own and took everything.
	// Otherwise it took Uploads that were cut off, and the refusals.
	Whole   bool
	Uploads int
	// From is what the other server had.
	From domain.QueueOverview
}

// ErrBotSettings reports a config.yaml with a telegram section, which only its owner can
// change.
var ErrBotSettings = errors.New("config.yaml has a telegram section already")

func newServerCmd(deps Deps, u *ui) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Look after a server: its state, logs for developers, backup and move",
		Long: "Look after the data of a server. On a server that the installer has set up, the\n" +
			"command yt2aorg-server does this for the service and with its account.",
		Args: cobra.NoArgs,
	}
	var configPath string
	cmd.PersistentFlags().StringVar(&configPath, "config", "", "configuration file (default: <config dir>/config.yaml)")
	cmd.AddCommand(
		newServerStatusCmd(deps, u, &configPath),
		newServerSupportCmd(deps, u, &configPath),
		newServerTakeOverCmd(deps, u, &configPath),
		newServerInitCmd(deps, u, &configPath),
		newServerBackupCmd(deps, &configPath),
		newServerRestoreCmd(deps, u, &configPath),
	)
	return cmd
}

func newServerStatusCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show what a stop would cut off and what is only on this computer",
		Long: "Show uploads and recordings that run, uploads that are not finished, and footage\n" +
			"that is not on archive.org. It changes nothing, also when the server is older.\n\n" +
			"The exit status is 3 while a stop would cut off an upload or a recording.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withCare(cmd, deps, *configPath, func(care ServerCare, cfg config.Config, paths config.Paths) error {
				overview, err := care.Overview(cmd.Context(), cfg, paths)
				if errors.Is(err, fs.ErrNotExist) {
					return printLines(cmd.OutOrStdout(), []string{u.t("cli.server.no_queue")})
				}
				if err != nil {
					return err
				}
				if err := printLines(cmd.OutOrStdout(), u.overviewLines(overview)); err != nil {
					return err
				}
				if overview.Busy() {
					return errIncomplete
				}
				return nil
			})
		},
	}
}

func withCare(cmd *cobra.Command, deps Deps, configPath string, use func(ServerCare, config.Config, config.Paths) error) error {
	if deps.Care == nil {
		return errNotWired
	}
	cfg, paths, err := commandConfig(cmd, deps, configPath)
	if err != nil {
		return err
	}
	return use(deps.Care, cfg, paths)
}

// overviewLines says what runs first, and then everything that a removal would lose.
func (u *ui) overviewLines(o ServerOverview) []string {
	number := func(n int64) string { return strconv.FormatInt(n, 10) }
	lines := []string{u.t("cli.server.idle")}
	if o.Uploading+o.Verifying+o.Downloading+o.Recording > 0 {
		lines[0] = u.t("cli.server.running", "uploads", number(o.Uploading), "recordings", number(o.Recording),
			"downloads", number(o.Downloading), "listing", number(o.Verifying))
	}
	if o.Busy() {
		lines = append(lines, u.t("cli.server.busy"))
	}
	add := func(when bool, key string, args ...string) {
		if when {
			lines = append(lines, u.t(key, args...))
		}
	}
	add(o.CutOff > 0, "cli.server.cut_off", "count", number(o.CutOff))
	add(o.Unsent.Segments > 0, "cli.server.unsent", "streams", number(o.Unsent.Streams), "size", bytesText(o.Unsent.Bytes),
		"length", o.Unsent.Length.String())
	add(o.Downloads.Count > 0, "cli.server.downloaded", "count", strconv.Itoa(o.Downloads.Count), "size", bytesText(o.Downloads.Bytes))
	add(o.Private.Count > 0, "cli.server.private", "count", strconv.Itoa(o.Private.Count), "size", bytesText(o.Private.Bytes))
	add(o.Waiting() > 0, "cli.server.waiting", "queued", number(o.Jobs[domain.JobQueued]), "blocked", number(o.Jobs[domain.JobBlocked]),
		"login", number(o.Jobs[domain.JobNeedsSession]))
	add(o.Refused > 0, "cli.server.refused", "count", number(o.Refused))
	add(o.Held, "cli.server.held")
	add(o.Channels > 0, "cli.server.channels", "count", number(o.Channels))
	return lines
}

func bytesText(n int64) string { return config.ByteSize(max(n, 0)).String() } // #nosec G115 -- not negative

func newServerSupportCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	var parts, output string
	cmd := &cobra.Command{
		Use:   "support --output <file>",
		Short: "Make a file for developers, without keys, logins and names",
		Long: "Pack versions, settings, counts and messages of the server into one tar.gz file for\n" +
			"developers. Keys, tokens, cookies, logins, links, names and chat IDs are left out, and\n" +
			"the finished file is searched for them; when something is found, there is no file.\n\n" +
			"With --parts the log and the definition of the service go in, too. The installer\n" +
			"collects them: use `sudo yt2aorg-server --logs` for an installed service.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.Care == nil {
				return errNotWired
			}
			if output == "" {
				return errors.New(u.t("cli.server.support_output"))
			}
			// A mistake in config.yaml may be the fault that somebody looks for.
			cfg, paths, problem := commandConfig(cmd, deps, *configPath)
			var mistake *configError
			if problem != nil {
				if !errors.As(problem, &mistake) {
					return problem
				}
				cfg = config.Default()
				var err error
				if paths, err = deps.Paths(); err != nil {
					return err
				}
			}
			return withInput(parts, cmd.InOrStdin(), func(in io.Reader) error {
				return withOutput(output, cmd.OutOrStdout(), func(out io.Writer) error {
					return deps.Care.Support(cmd.Context(), cfg, problem, paths, in, out)
				})
			})
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "the new file, or - for standard output")
	cmd.Flags().StringVar(&parts, "parts", "", "tar file with the log and the definition of the service, or - for standard input")
	return cmd
}

func newServerTakeOverCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "take-over <folder or file>",
		Short: "Continue with the job list and channels of another server",
		Long: "Take over the job list and the watched channels from the data folder of another\n" +
			"server, or from a backup of it (jobs.sqlite, or a tar or tar.gz file that holds it).\n" +
			"The source is not changed. Uploads that archive.org refused stay refused, and what was\n" +
			"sent already is not sent again. Logins, keys, settings and videos are not taken over.\n\n" +
			"A server that has work of its own keeps it, and takes only the uploads that were cut\n" +
			"off and the refusals. The other server must be stopped, and must not run again.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withCare(cmd, deps, *configPath, func(care ServerCare, cfg config.Config, paths config.Paths) error {
				taken, err := care.TakeOver(cmd.Context(), cfg, paths, args[0], cmd.InOrStdin())
				if err != nil {
					return err
				}
				return printLines(cmd.OutOrStdout(), u.takenLines(taken))
			})
		},
	}
}

func (u *ui) takenLines(taken TakenOver) []string {
	var jobs int64
	for _, count := range taken.From.Jobs {
		jobs += count
	}
	lines := []string{u.t("cli.server.taken_uploads", "uploads", strconv.Itoa(taken.Uploads), "refused", strconv.FormatInt(taken.From.Refused, 10))}
	if taken.Whole {
		lines[0] = u.t("cli.server.taken_all", "jobs", strconv.FormatInt(jobs, 10), "channels", strconv.FormatInt(taken.From.Channels, 10),
			"refused", strconv.FormatInt(taken.From.Refused, 10))
	}
	if taken.From.Held {
		lines = append(lines, u.t("cli.server.held"))
	}
	if taken.From.Unsent.Segments > 0 {
		lines = append(lines, u.t("cli.server.taken_unsent", "streams", strconv.FormatInt(taken.From.Unsent.Streams, 10),
			"size", bytesText(taken.From.Unsent.Bytes)))
	}
	return append(lines, u.t("cli.server.taken_after"))
}

func newServerBackupCmd(deps Deps, configPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "backup <file>",
		Short: "Write a complete, checked copy of the job list to a new file",
		Long: "Write a complete copy of the job list to a new file, or to standard output with -.\n" +
			"The server may go on meanwhile. The copy is checked before it is written; its format\n" +
			"and its SHA-256 checksum are printed on standard error.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withCare(cmd, deps, *configPath, func(care ServerCare, cfg config.Config, paths config.Paths) error {
				return withOutput(args[0], cmd.OutOrStdout(), func(out io.Writer) error {
					saved, err := care.Backup(cmd.Context(), cfg, paths, out)
					if errors.Is(err, fs.ErrNotExist) {
						_, err = fmt.Fprintln(cmd.ErrOrStderr(), "format 0")
						return err
					}
					if err != nil {
						return err
					}
					_, err = fmt.Fprintf(cmd.ErrOrStderr(), "format %d\nsha256 %s\n", saved.Format, saved.SHA256)
					return err
				})
			})
		},
	}
}

func newServerRestoreCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "restore <file>",
		Short: "Replace the job list by a copy; the server must be stopped",
		Long: "Replace the job list by a copy that `yt2aorg server backup` made, or one from standard\n" +
			"input with -. Stop the server first. Everything since the copy is forgotten.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withCare(cmd, deps, *configPath, func(care ServerCare, cfg config.Config, paths config.Paths) error {
				err := withInput(args[0], cmd.InOrStdin(), func(in io.Reader) error {
					return care.PutBack(cmd.Context(), cfg, paths, in)
				})
				if err != nil {
					return err
				}
				return printLines(cmd.OutOrStdout(), []string{u.t("cli.server.restored")})
			})
		},
	}
}

func newServerInitCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	var silent bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Prepare a new server: careful settings, keys and the Telegram bot",
		Long: "Write a first config.yaml with pauses that suit the address of a rented server, and\n" +
			"ask for the archive.org keys and the Telegram bot. What you type is not shown. Leave an\n" +
			"answer empty to do it later. What is there already is never changed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withCare(cmd, deps, *configPath, func(care ServerCare, cfg config.Config, paths config.Paths) error {
				created, err := care.Prepare(paths)
				if err != nil {
					return err
				}
				if created {
					if err := printLines(cmd.OutOrStdout(), []string{u.t("cli.server.prepared", "path", paths.ConfigFile())}); err != nil {
						return err
					}
				}
				if silent {
					return nil
				}
				if deps.Setup == nil || deps.Prompt == nil {
					return errNotWired
				}
				if err := askServerKeys(cmd, deps, u); err != nil {
					return err
				}
				return askServerBot(cmd, deps, u, cfg, paths)
			})
		},
	}
	cmd.Flags().BoolVar(&silent, "non-interactive", false, "do not ask questions")
	return cmd
}

func askServerKeys(cmd *cobra.Command, deps Deps, u *ui) error {
	if deps.Setup.HasCredentials() {
		return nil
	}
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintln(out, "\n"+u.t("cli.setup.keys_where"))
	access, err := deps.Prompt.Secret(cmd.Context(), u.t("cli.server.access_prompt"))
	if err != nil {
		return err
	}
	if access = strings.TrimSpace(access); access == "" {
		return printLines(out, []string{u.t("cli.server.keys_later")})
	}
	secret, err := deps.Prompt.Secret(cmd.Context(), u.t("cli.setup.secret_prompt"))
	if err != nil {
		return err
	}
	if secret = strings.TrimSpace(secret); secret == "" {
		return errBothKeys
	}
	return saveKeys(cmd, deps, u, out, access, secret)
}

func askServerBot(cmd *cobra.Command, deps Deps, u *ui, cfg config.Config, paths config.Paths) error {
	if deps.Care.HasBot(cfg, paths) {
		return nil
	}
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintln(out, "\n"+u.t("cli.server.bot_where"))
	token, err := deps.Prompt.Secret(cmd.Context(), u.t("cli.server.bot_prompt"))
	if err != nil {
		return err
	}
	if token = strings.TrimSpace(token); token == "" {
		return printLines(out, []string{u.t("cli.server.bot_later")})
	}
	var admin int64
	if len(cfg.Telegram.Users) == 0 {
		answer, err := deps.Prompt.Line(cmd.Context(), u.t("cli.server.bot_user_prompt"))
		if err != nil {
			return err
		}
		if answer = strings.TrimSpace(answer); answer != "" {
			if admin, err = strconv.ParseInt(answer, 10, 64); err != nil || admin <= 0 {
				return errors.New(u.t("cli.server.bot_user_wrong"))
			}
		}
	}
	err = deps.Care.SaveBot(cfg, paths, token, admin)
	if err != nil && !errors.Is(err, ErrBotSettings) {
		return err
	}
	lines := []string{u.t("cli.server.bot_saved")}
	if err != nil || admin == 0 && len(cfg.Telegram.Users) == 0 {
		lines = append(lines, u.t("cli.server.bot_user_missing", "path", paths.ConfigFile()))
	}
	return printLines(out, lines)
}
