package cli

import (
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// WebLink is a login link for the web interface.
type WebLink struct {
	URL string
	// Minutes is how long the link works.
	Minutes int
	// Tunnel is the command that reaches the link from another computer; empty
	// when the link works there. TunnelHost reports that the user has to put the
	// server into it.
	Tunnel     string
	TunnelHost bool
}

// Reasons why there is no login link.
const (
	// WebLoginOff means that config.yaml switches the web interface off.
	WebLoginOff = "off"
	// WebLoginNotRunning means that no server offers a web interface.
	WebLoginNotRunning = "not_running"
	// WebLoginOtherUser means that the files of the server belong to another user.
	WebLoginOtherUser = "other_user"
)

// WebLoginProblem explains why there is no login link, and what to do.
type WebLoginProblem struct {
	Reason string
	// Path is the data directory of the server.
	Path string
	// Command solves the problem.
	Command string
	// Service is the command for a server that is installed as a service; empty
	// when there is none.
	Service string
}

// Error implements error.
func (p *WebLoginProblem) Error() string { return "no login link: " + p.Reason + ": " + p.Path }

func newWebCmd(deps Deps, u *ui) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "web",
		Short: "Use the web interface of the running server",
		Args:  cobra.NoArgs,
	}
	var configPath string
	login := &cobra.Command{
		Use:   "login",
		Short: "Print a link that logs you in to the web interface",
		Long: "Print a link that logs a browser in to the web interface of the running server.\n" +
			"The link works once and only for a few minutes. On a server where YT2Aorg runs as a\n" +
			"service, run this command as root; it finds the service by itself.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runWebLogin(cmd, deps, u, configPath)
		},
	}
	login.Flags().StringVar(&configPath, "config", "", "configuration file (default: <config dir>/config.yaml)")
	cmd.AddCommand(login)
	return cmd
}

func runWebLogin(cmd *cobra.Command, deps Deps, u *ui, configPath string) error {
	if deps.WebLogin == nil {
		return errNotWired
	}
	cfg, paths, err := commandConfig(cmd, deps, configPath)
	if err != nil {
		return err
	}
	link, err := deps.WebLogin(cmd.Context(), cfg, paths)
	var problem *WebLoginProblem
	if errors.As(err, &problem) {
		return errors.New(u.webLoginText(problem))
	}
	if err != nil {
		return err
	}
	u.printWebLink(cmd.OutOrStdout(), link)
	return nil
}

func (u *ui) printWebLink(out io.Writer, link WebLink) {
	_, _ = fmt.Fprintf(out, "%s\n\n  %s\n", u.t("cli.web.link", "minutes", strconv.Itoa(link.Minutes)), link.URL)
	if link.Tunnel == "" {
		return
	}
	_, _ = fmt.Fprintf(out, "\n%s\n\n  %s\n\n", u.t("cli.web.tunnel"), link.Tunnel)
	if link.TunnelHost {
		_, _ = fmt.Fprintln(out, u.t("cli.web.tunnel_host"))
	}
	_, _ = fmt.Fprintln(out, u.t("cli.web.tunnel_done"))
}

// webLoginText explains the problem and shows commands on lines of their own, so
// that they are easy to copy.
func (u *ui) webLoginText(problem *WebLoginProblem) string {
	switch problem.Reason {
	case WebLoginOff:
		return u.t("cli.web.off", "reason", u.t("cli.serve.web_reason.disabled"))
	case WebLoginOtherUser:
		return u.t("cli.web.other_user", "path", problem.Path) + "\n\n  " + problem.Command + "\n"
	}
	if problem.Service != "" {
		// The own server comes last: whoever copies the first command must not start
		// a second server with an empty queue.
		return u.t("cli.web.service_hint") + "\n\n  " + problem.Service + "\n\n" +
			u.t("cli.web.not_service", "data", problem.Path, "command", problem.Command)
	}
	return u.t("cli.web.not_running", "data", problem.Path, "command", problem.Command)
}

// printWebStatus tells where the web interface is and how to get in. It never
// prints a login link: the output of a service goes into the system log.
func (u *ui) printWebStatus(out io.Writer, status ServerStatus, cfg config.Config) {
	switch {
	case status.WebEnabled:
		_, _ = fmt.Fprintln(out, u.t("cli.serve.web_on", "url", status.WebURL))
		if status.WebTunnel != "" {
			_, _ = fmt.Fprintln(out, u.t("cli.serve.web_tunnel", "command", status.WebTunnel))
		}
		if status.WebTunnelHost {
			_, _ = fmt.Fprintln(out, u.t("cli.web.tunnel_host"))
		}
		_, _ = fmt.Fprintln(out, u.t("cli.serve.web_login", "command", status.WebLogin))
	case status.WebReason != "":
		reason := u.t("cli.serve.web_reason."+status.WebReason, "listen", cfg.Web.Listen, "path", status.WebDir)
		_, _ = fmt.Fprintln(out, u.t("cli.serve.web_off", "reason", reason))
	}
}
