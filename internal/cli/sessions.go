package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// maxCookieInput is more than any cookies file that is accepted, so that a
// larger one is refused with the right message.
const maxCookieInput = 2 << 20

type sessionsFlags struct {
	configPath string
	user       int64
}

func newSessionsCmd(deps Deps, u *ui) *cobra.Command {
	var flags sessionsFlags
	cmd := &cobra.Command{
		Use:   "sessions",
		Short: "Manage your login sessions for age-restricted, login-only and members-only videos",
		Args:  cobra.NoArgs,
	}
	cmd.PersistentFlags().StringVar(&flags.configPath, "config", "", "configuration file (default: <config dir>/config.yaml)")
	cmd.PersistentFlags().Int64Var(&flags.user, "user", 0, "Telegram ID of the user the session belongs to (default: this computer's administrator)")
	cmd.AddCommand(
		newSessionsAddCmd(deps, u, &flags),
		newSessionsListCmd(deps, u, &flags),
		newSessionsRemoveCmd(deps, u, &flags),
		newSessionsCheckCmd(deps, u, &flags),
	)
	return cmd
}

// owner returns whose sessions are meant. The administrator of the computer can
// read the database anyway, so they may name another user.
func (f *sessionsFlags) owner() (domain.Owner, error) {
	owner := domain.OwnerOf(f.user)
	if _, known := owner.ID(); !known {
		return domain.Owner{}, &access.InputError{Code: "owner", Value: strconv.FormatInt(f.user, 10)}
	}
	return owner, nil
}

// run opens the use cases on behalf of the user that --user names.
func (f *sessionsFlags) run(cmd *cobra.Command, deps Deps, u *ui, run func(*Access, domain.Owner) error) error {
	owner, err := f.owner()
	if err != nil {
		return u.accessError(err)
	}
	return withAccess(cmd, deps, u, f.configPath, func(service *Access) error { return run(service, owner) })
}

func newSessionsAddCmd(deps Deps, u *ui, parent *sessionsFlags) *cobra.Command {
	var input access.NewSession
	cmd := &cobra.Command{
		Use:   "add <cookies.txt>",
		Short: "Save the login from an exported cookies.txt, encrypted",
		Long: "Save the login of one website from a cookies.txt that you exported from your browser.\n" +
			"The file is named here, never its content. Use - to read it from standard input.\n" +
			"A login with the same name for the same website is replaced and keeps its marks.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cookies, err := readCookies(cmd.InOrStdin(), args[0])
			if err != nil {
				return errors.New(u.t("cli.sessions.unreadable", "path", sanitize(args[0]), "reason", err.Error()))
			}
			input.Cookies = cookies
			return parent.run(cmd, deps, u, func(service *Access, owner domain.Owner) error {
				if _, err := fmt.Fprintln(cmd.ErrOrStderr(), u.t("access.account_warning")); err != nil {
					return err
				}
				added, err := service.Sessions.Add(cmd.Context(), owner, input)
				if err != nil {
					return err
				}
				u.noteOwnQueue(cmd, deps, "sessions", "add")
				return u.printAddedSession(cmd.OutOrStdout(), added, args[0])
			})
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&input.Site, "site", "", "website of the login, for example youtube.com")
	flags.StringVar(&input.Name, "name", "", "name for this login (default: "+access.DefaultSessionName+")")
	flags.BoolVar(&input.AgeVerified, "age-verified", false, "the account may watch age-restricted videos")
	flags.BoolVar(&input.Member, "member", false, "the account has access to members-only, premium or private videos")
	flags.StringArrayVar(&input.Channels, "channel", nil, "use this login only for this channel ID (repeatable)")
	_ = cmd.MarkFlagRequired("site")
	return cmd
}

func readCookies(stdin io.Reader, path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(io.LimitReader(stdin, maxCookieInput))
	}
	file, err := os.Open(path) // #nosec G304 -- the file the user names
	if err != nil {
		return nil, withoutPath(err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("not a regular file")
	}
	if err != nil {
		return nil, withoutPath(err)
	}
	return io.ReadAll(io.LimitReader(file, maxCookieInput))
}

// withoutPath returns the reason of a file error. The message names the path.
func withoutPath(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}

func (u *ui) printAddedSession(out io.Writer, added access.Added, path string) error {
	session := added.Session
	key := "cli.sessions.added"
	if added.Replaced {
		key = "cli.sessions.renewed"
	}
	lines := []string{u.t(key, "name", sanitize(session.Name), "site", session.Site, "id", session.ID)}
	if session.ExpiresAt.IsZero() {
		lines = append(lines, u.t("access.no_expiry"))
	} else {
		lines = append(lines, u.t("access.expiry", "time", session.ExpiresAt.UTC().Format(time.DateOnly)))
	}
	if kept := u.flagsText(added.Kept); kept != "-" {
		lines = append(lines, u.t("cli.sessions.kept", "flags", kept, "id", session.ID))
	}
	if added.Foreign > 0 {
		lines = append(lines, u.t("access.foreign", "count", strconv.Itoa(added.Foreign)))
	}
	if added.Woken > 0 {
		lines = append(lines, u.t("access.woken", "count", strconv.Itoa(added.Woken)))
	}
	if path != "-" {
		lines = append(lines, u.t("cli.sessions.delete_file", "path", sanitize(path)))
	}
	return printLines(out, lines)
}

func printLines(out io.Writer, lines []string) error {
	for _, line := range lines {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	return nil
}

func newSessionsListCmd(deps Deps, u *ui, parent *sessionsFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List your login sessions and their state",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return parent.run(cmd, deps, u, func(service *Access, owner domain.Owner) error {
				sessions, err := service.Sessions.List(cmd.Context(), owner)
				if err != nil {
					return err
				}
				if len(sessions) == 0 {
					u.noteOwnQueue(cmd, deps, "sessions", "list")
					return printLines(cmd.OutOrStdout(), []string{u.t("cli.sessions.empty")})
				}
				lines := []string{u.t("cli.sessions.header")}
				for _, session := range sessions {
					expires := "-"
					if !session.ExpiresAt.IsZero() {
						expires = session.ExpiresAt.UTC().Format(time.DateOnly)
					}
					lines = append(lines, fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s", session.ID, sanitize(session.Name),
						session.Site, u.flagsText(session), expires, u.stateText(session, time.Now())))
				}
				return printLines(cmd.OutOrStdout(), lines)
			})
		},
	}
}

func newSessionsRemoveCmd(deps Deps, u *ui, parent *sessionsFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <id or name>",
		Short: "Delete a login session and its cookies",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return parent.run(cmd, deps, u, func(service *Access, owner domain.Owner) error {
				removed, err := service.Sessions.Remove(cmd.Context(), owner, args[0])
				if err != nil {
					return err
				}
				return printLines(cmd.OutOrStdout(), []string{
					u.t("cli.sessions.removed", "name", sanitize(removed.Name), "site", removed.Site)})
			})
		},
	}
}

func newSessionsCheckCmd(deps Deps, u *ui, parent *sessionsFlags) *cobra.Command {
	var link string
	cmd := &cobra.Command{
		Use:   "check <id or name>",
		Short: "Check a login session, with --url also at the website",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return parent.run(cmd, deps, u, func(service *Access, owner domain.Owner) error {
				session, _, err := service.Sessions.Check(cmd.Context(), owner, args[0])
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				lines := []string{u.t("cli.sessions.checked",
					"name", sanitize(session.Name), "state", u.stateText(session, time.Now()))}
				if link == "" {
					lines = append(lines, u.t("cli.sessions.check_hint", "id", session.ID))
				}
				if err := printLines(out, lines); err != nil || link == "" {
					return err
				}
				if service.Look == nil {
					return errNotWired
				}
				info, err := service.Look(cmd.Context(), session.Ref(), link)
				if err != nil {
					return errors.New(u.t("cli.sessions.no_access", "reason", sanitize(err.Error())))
				}
				return printLines(out, []string{u.t("cli.sessions.access", "title", sanitize(info.Title))})
			})
		},
	}
	cmd.Flags().StringVar(&link, "url", "", "link to a video that only this account can see")
	return cmd
}
