package wire

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/webstate"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

// webLogin creates a login link for the web interface of the server that runs
// on the data directory of this user. For root without a server of its own it
// is the installed service.
func (w *wiring) webLogin(ctx context.Context, cfg config.Config, paths config.Paths) (cli.WebLink, error) {
	host, data := w.host(), paths.Data
	service := w.serviceDir(data)
	if host.UserID() == 0 && service != "" && !w.runningHere(ctx, data) {
		data, service = service, ""
	}
	if err := w.becomeOwner(data); err != nil {
		return cli.WebLink{}, err
	}
	server, err := runningServer(ctx, data)
	if errors.Is(err, webstate.ErrNotRunning) {
		return cli.WebLink{}, w.notRunning(cfg, paths, data, service)
	}
	if err != nil {
		return cli.WebLink{}, err
	}
	state, err := webstate.Open(data, nil)
	if err != nil {
		return cli.WebLink{}, err
	}
	defer func() { _ = state.Close() }()
	ttl := time.Duration(server.LoginSeconds) * time.Second
	token, _, err := (&app.WebAccess{Store: state, LoginTTL: ttl}).IssueLink(ctx, app.LocalAdmin())
	if err != nil {
		return cli.WebLink{}, err
	}
	link := cli.WebLink{URL: loginLink(server.Base, token), Minutes: int(ttl.Minutes())}
	if !server.Public {
		link.Tunnel, link.TunnelHost = webTunnel(server.Listen, w.sys.Getenv)
	}
	return link, nil
}

// serviceDir finds the data directory of an installed service that is not data
// itself. Only the directory can be seen: it is closed for others.
func (w *wiring) serviceDir(data string) string {
	for _, dir := range w.host().ServiceDirs {
		if dir != data && existingDir(dir) {
			return dir
		}
	}
	return ""
}

// serviceCommand returns the command line that runs yt2aorg with args for the
// installed service, or "" when there is none besides the user of paths.
func (w *wiring) serviceCommand(paths config.Paths, args ...string) string {
	dir := w.serviceDir(paths.Data)
	if dir == "" {
		return ""
	}
	who, err := w.host().Owner(dir)
	if err != nil {
		return ""
	}
	return w.accountOf(who, dir, map[string]string{
		"YT2AORG_HOME": dir, "IA_CONFIG_FILE": path.Join(dir, "ia.ini"),
	}).asAccount(args...)
}

// accountOf is the place of another user whose files are in home.
func (w *wiring) accountOf(who owner, home string, environment map[string]string) place {
	account := w.place()
	account.userID, account.userName, account.home, account.onPath = who.user, w.host().UserName(who.user), home, false
	account.getenv = func(name string) string { return environment[name] }
	return account
}

// runningHere reports a running server of this user. A directory of somebody
// else is not opened.
func (w *wiring) runningHere(ctx context.Context, data string) bool {
	if who, err := w.host().Owner(data); err != nil || who.user != w.host().UserID() {
		return false
	}
	_, err := runningServer(ctx, data)
	return err == nil
}

// runningServer reads what the running server says about itself. It creates
// nothing where there never was a server.
func runningServer(ctx context.Context, data string) (webstate.Server, error) {
	if !webstate.Exists(data) {
		return webstate.Server{}, webstate.ErrNotRunning
	}
	state, err := webstate.Open(data, nil)
	if err != nil {
		return webstate.Server{}, err
	}
	defer func() { _ = state.Close() }()
	return state.Running(ctx)
}

// becomeOwner makes sure that the files of a server are only touched by their
// owner. Root gives up its rights first and does not give files away
// afterwards: a service that was taken over could have put a symbolic link in
// place of a directory, and root would create files anywhere.
func (w *wiring) becomeOwner(data string) error {
	host := w.host()
	who, err := host.Owner(data)
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, errNoOwner):
		return nil
	case err != nil:
		return fmt.Errorf("find the owner of %s: %w", data, err)
	case who.user == host.UserID():
		return nil
	case host.UserID() != 0:
		return &cli.WebLoginProblem{Reason: cli.WebLoginOtherUser, Path: data, Command: w.rootLogin(data)}
	}
	if err := host.Become(who); err != nil {
		account := w.accountOf(who, data, map[string]string{"YT2AORG_HOME": data})
		return &cli.WebLoginProblem{Reason: cli.WebLoginOtherUser, Path: data, Command: account.asAccount("web", "login")}
	}
	return nil
}

// rootLogin is the command for somebody who may become root.
func (w *wiring) rootLogin(data string) string {
	here := w.place()
	command := shellQuote(here.executable) + " web login"
	for _, dir := range w.host().ServiceDirs {
		if dir == data {
			return "sudo " + command
		}
	}
	return "sudo env YT2AORG_HOME=" + shellQuote(data) + " " + command
}

// notRunning explains that there is no server to log in to.
func (w *wiring) notRunning(cfg config.Config, paths config.Paths, data, service string) error {
	here := w.place()
	problem := &cli.WebLoginProblem{Reason: cli.WebLoginNotRunning, Path: data, Command: here.command("serve")}
	if data != paths.Data {
		problem.Command = here.startService(existingDir)
		return problem
	}
	if !cfg.Web.Enabled {
		problem.Reason = cli.WebLoginOff
		return problem
	}
	if service != "" {
		problem.Service = w.rootLogin(service)
	}
	return problem
}
