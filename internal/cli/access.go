package cli

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Access gives the commands the use cases for login sessions, for videos that
// are not for everybody, and for the private folder.
type Access struct {
	// Actor is who runs the command: the administrator of this computer.
	Actor    access.Actor
	Sessions *access.Sessions
	Choices  *access.Choices
	Kept     *access.Kept
	// Look asks a site for a video with one session.
	Look func(ctx context.Context, ref domain.SessionRef, link string) (domain.Info, error)
	// Close releases the database.
	Close func() error
}

// AccessFactory opens the database for one command.
type AccessFactory func(ctx context.Context, cfg config.Config, paths config.Paths) (*Access, error)

// withAccess opens the use cases for one command and translates their errors.
func withAccess(cmd *cobra.Command, deps Deps, u *ui, configPath string, run func(*Access) error) (err error) {
	if deps.NewAccess == nil {
		return errNotWired
	}
	cfg, paths, err := commandConfig(cmd, deps, configPath)
	if err != nil {
		return err
	}
	service, err := deps.NewAccess(cmd.Context(), cfg, paths)
	if err != nil {
		return u.accessError(err)
	}
	defer func() { err = errors.Join(err, service.Close()) }()
	return u.accessError(run(service))
}

// accessError puts an error of the access use cases into the user's language.
func (u *ui) accessError(err error) error {
	key, args := access.Message(err)
	if key == "" {
		return err
	}
	return &translatedError{text: u.bundle.T(u.lang, key, args), cause: err}
}

// translatedError is an error with a text for the user. errors.Is still finds
// its cause.
type translatedError struct {
	text  string
	cause error
}

func (e *translatedError) Error() string { return e.text }
func (e *translatedError) Unwrap() error { return e.cause }

// accessHint returns the hint for a video that the access rules stopped, or "".
func accessHint(err error) string {
	var needed *domain.SessionNeededError
	switch {
	case errors.Is(err, domain.ErrAccessUnclear):
		return "cli.hint.access_unclear"
	case errors.Is(err, domain.ErrLoginExposed):
		return "cli.hint.login_exposed"
	case errors.Is(err, domain.ErrKeptPrivate):
		return "cli.hint.kept_private"
	case errors.As(err, &needed):
		return "cli.hint.session_" + needed.Kind()
	case errors.Is(err, domain.ErrPrivateContent):
		return "cli.hint.private_content"
	case errors.Is(err, domain.ErrMembersOnly):
		return "cli.hint.members_choice"
	default:
		return ""
	}
}

// loginHint ends with the command that saves the login which a job needs. Only a login
// of the job's own user helps.
func (u *ui) loginHint(key string, job domain.Job) string {
	text := u.t(key, "site", sanitize(app.SiteOf(job.URL)))
	if job.UserID != 0 {
		text += " --user " + strconv.FormatInt(job.UserID, 10)
	}
	return text
}

// stateText describes the state of a session.
func (u *ui) stateText(session domain.Session, now time.Time) string {
	return u.t("access.state."+access.StateOf(session, now), "time", formatJobTime(session.Health.RestUntil))
}

// flagsText lists what a session may be used for.
func (u *ui) flagsText(session domain.Session) string {
	var flags []string
	if session.AgeVerified {
		flags = append(flags, u.t("access.flag.age"))
	}
	if session.Member {
		flags = append(flags, u.t("access.flag.member"))
	}
	if len(session.Channels) > 0 {
		flags = append(flags, u.t("access.flag.channels", "ids", sanitize(strings.Join(session.Channels, " "))))
	}
	if len(flags) == 0 {
		return "-"
	}
	return strings.Join(flags, ", ")
}
