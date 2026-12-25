// Package cli builds the yt2aorg command tree. Commands stay thin: they parse
// flags and arguments and delegate the work to use cases.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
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
	u := &ui{bundle: bundle, lang: i18n.Fallback}
	root := newRootCmd(info, deps, u)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)

	if err := root.ExecuteContext(ctx); err != nil {
		if errors.Is(err, errIncomplete) {
			return ExitIncomplete
		}
		if ctx.Err() != nil {
			// The user pressed Ctrl+C. Whatever failed did so because of that.
			_, _ = fmt.Fprintln(stderr, u.t("cli.stopped"))
			return ExitError
		}
		_, _ = fmt.Fprintf(stderr, "Error: %s\n", u.errorText(err))
		return ExitError
	}
	return ExitOK
}

// errorText returns the message for an error that ends a command.
func (u *ui) errorText(err error) string {
	var cookies *cookiesError
	if errors.As(err, &cookies) {
		return u.t("cli.cookies_unusable", "path", cookies.path, "reason", cookies.cause.Error())
	}
	if errors.Is(err, app.ErrCollectionRequired) {
		return u.t("cli.collection_required", "choices", u.t("cli.collection_choices"))
	}
	var (
		state  *jobStateError
		paused *app.SitePausedError
		failed *configError
		ended  *runFailure
	)
	switch {
	case errors.Is(err, errNoLinks):
		return u.t("cli.error.no_links")
	case errors.Is(err, domain.ErrRoutesForbidden):
		return u.t("cli.error.routes_forbidden")
	case errors.Is(err, route.ErrUnknownRoute):
		return u.t("cli.error.route_unknown")
	case errors.Is(err, errNoRoutes):
		return u.t("cli.error.no_routes")
	case errors.Is(err, errBothKeys):
		return u.t("cli.error.both_keys")
	case errors.Is(err, domain.ErrJobNotFound):
		return u.t("cli.error.job_not_found")
	case errors.As(err, &state):
		return u.t("cli.error.job_state", "state", sanitize(state.state), "states", strings.Join(u.stateNames(), ", "))
	case errors.As(err, &paused):
		return u.pausedText(paused)
	case errors.As(err, &failed):
		return u.t("cli.error.config", "error", failed.Error())
	}
	if errors.As(err, &ended) {
		return ended.text
	}
	return err.Error()
}

// pausedText says until when a site is left alone after a bot check.
func (u *ui) pausedText(paused *app.SitePausedError) string {
	return u.t("cli.reason.site_paused", "site", sanitize(paused.Site), "time", u.timeLeft(paused.Until))
}

var (
	errNoLinks  = errors.New("give at least one URL or --batch-file")
	errBothKeys = errors.New("both the access key and the secret key are required")
)

// configError is a mistake in config.yaml.
type configError struct{ error }

func (e *configError) Unwrap() error { return e.error }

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
		newServerCmd(deps, u),
		newWebCmd(deps, u),
		newJobsCmd(deps, u),
		newChannelsCmd(deps, u),
		newSessionsCmd(deps, u),
		newPrivateCmd(deps, u),
		newRoutesCmd(deps, u),
	)
	return root
}
