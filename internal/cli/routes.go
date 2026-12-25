package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/route"
)

// Routes are the use cases of the command `routes`.
type Routes struct {
	Desk *app.RouteDesk
	// Close releases the job database and the connections.
	Close func() error
}

type routesFlags struct {
	configPath string
	json       bool
}

func newRoutesCmd(deps Deps, u *ui) *cobra.Command {
	var f routesFlags
	cmd := &cobra.Command{
		Use:   "routes",
		Short: "Show the routes to video sites, such as proxies and VPNs",
		Long: "Show which routes downloads may use, in their order, and what is wrong with them. Every\n" +
			"proxy and VPN server is asked whether it answers; no video site is.\n\n" +
			"Routes are set up in config.yaml, under routes. Without routes.order there are none. Uploads,\n" +
			"archive.org, Telegram and updates never use a route.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return f.run(cmd, deps, func(desk *app.RouteDesk, cfg config.Config) error {
				list, err := desk.List(cmd.Context(), app.LocalAdmin(), true)
				if err != nil {
					return err
				}
				return u.printRoutes(cmd.OutOrStdout(), list, cfg, f.json)
			})
		},
	}
	cmd.PersistentFlags().StringVar(&f.configPath, "config", "", "configuration file (default: <config dir>/config.yaml)")
	cmd.PersistentFlags().BoolVar(&f.json, "json", false, "print one JSON object per line, for other programs")
	cmd.AddCommand(newRoutesTestCmd(deps, u, &f), newRoutesSwitchCmd(deps, u, &f, true), newRoutesSwitchCmd(deps, u, &f, false))
	return cmd
}

func (f *routesFlags) run(cmd *cobra.Command, deps Deps, use func(*app.RouteDesk, config.Config) error) (err error) {
	if deps.NewRoutes == nil {
		return errNotWired
	}
	cfg, paths, err := commandConfig(cmd, deps, f.configPath)
	if err != nil {
		return err
	}
	routes, err := deps.NewRoutes(cmd.Context(), cfg, paths)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, routes.Close()) }()
	return use(routes.Desk, cfg)
}

func newRoutesTestCmd(deps Deps, u *ui, f *routesFlags) *cobra.Command {
	var site string
	cmd := &cobra.Command{
		Use:   "test [name]",
		Short: "Test whether routes work, how fast they are and which address sites see",
		Long: "Test one route, or all of them. The test asks the two services under routes.check and\n" +
			"downloads at most 5 MB. No video site is asked, unless you name one with --site.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return f.run(cmd, deps, func(desk *app.RouteDesk, _ config.Config) error {
				names, err := routeNames(cmd.Context(), desk, args)
				if err != nil {
					return err
				}
				failed := false
				for _, name := range names {
					if !f.json {
						_, _ = fmt.Fprintln(cmd.ErrOrStderr(), u.t("cli.routes.testing", "name", name))
						if site != "" {
							_, _ = fmt.Fprintln(cmd.ErrOrStderr(), u.t("cli.routes.asks_site", "site", sanitize(app.SiteOf(site))))
						}
					}
					result, err := desk.Test(cmd.Context(), app.LocalAdmin(), name, site)
					if err != nil {
						return err
					}
					failed = failed || !result.OK || result.SiteError != ""
					if err := u.printRouteTest(cmd.OutOrStdout(), result, f.json); err != nil {
						return err
					}
				}
				if failed {
					return errIncomplete
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&site, "site", "", "also look up this video link once through the route, which sends requests to its site")
	return cmd
}

// routeNames returns the named route, or all of them.
func routeNames(ctx context.Context, desk *app.RouteDesk, args []string) ([]string, error) {
	if desk.Gate == nil {
		return nil, errNoRoutes
	}
	if len(args) > 0 {
		return args, nil
	}
	list, err := desk.List(ctx, app.LocalAdmin(), false)
	names := make([]string, len(list))
	for i, status := range list {
		names[i] = status.Name
	}
	return names, err
}

// errNoRoutes reports a command that needs routes while there are none.
var errNoRoutes = errors.New("no routes are set up in routes.order of config.yaml")

func newRoutesSwitchCmd(deps Deps, u *ui, f *routesFlags, on bool) *cobra.Command {
	use, short, key := "off <name>", "Switch a route off until it is switched on again", "cli.routes.off"
	if on {
		use, short, key = "on <name>", "Switch a route on again", "cli.routes.on"
	}
	return &cobra.Command{
		Use: use, Short: short, Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return f.run(cmd, deps, func(desk *app.RouteDesk, _ config.Config) error {
				if desk.Gate == nil {
					return errNoRoutes
				}
				if err := desk.Switch(cmd.Context(), app.LocalAdmin(), args[0], on); err != nil {
					return err
				}
				list, err := desk.List(cmd.Context(), app.LocalAdmin(), false)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(cmd.OutOrStdout(), u.t(key, "name", args[0]))
				if err == nil && allOff(list) {
					_, err = fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.routes.all_off"))
				}
				return err
			})
		},
	}
}

func allOff(list []domain.RouteStatus) bool {
	for _, status := range list {
		if status.State != domain.RouteIsOff {
			return false
		}
	}
	return true
}

// routeLine is a route as `routes --json` prints it.
type routeLine struct {
	Type    string          `json:"type"`
	Name    string          `json:"name"`
	Kind    string          `json:"kind"`
	Via     string          `json:"via,omitempty"`
	State   string          `json:"state"`
	Problem string          `json:"problem,omitempty"`
	Line    int             `json:"line,omitempty"`
	Ignored []string        `json:"ignored,omitempty"`
	Rests   []routeRestLine `json:"rests,omitempty"`
}

type routeRestLine struct {
	Site  string    `json:"site"`
	Until time.Time `json:"until"`
}

// routeTestLine is the result of a test as `routes test --json` prints it.
type routeTestLine struct {
	Type           string `json:"type"`
	Name           string `json:"name"`
	OK             bool   `json:"ok"`
	Problem        string `json:"problem,omitempty"`
	Address        string `json:"address,omitempty"`
	DirectAddress  string `json:"direct_address,omitempty"`
	AnswerMillis   int64  `json:"answer_ms"`
	BytesPerSecond int64  `json:"bytes_per_second,omitempty"`
	Site           string `json:"site,omitempty"`
	SiteError      string `json:"site_error,omitempty"`
}

func (u *ui) printRoutes(w io.Writer, list []domain.RouteStatus, cfg config.Config, asJSON bool) error {
	if asJSON {
		for _, status := range list {
			line := routeLine{
				Type: "route", Name: status.Name, Kind: status.Kind, Via: status.Via, State: string(status.State), Problem: string(status.Problem),
				Line: status.Line, Ignored: status.Ignored,
			}
			for _, rest := range status.Rests {
				line.Rests = append(line.Rests, routeRestLine{Site: rest.Site, Until: rest.Until.UTC()})
			}
			if err := json.NewEncoder(w).Encode(line); err != nil {
				return err
			}
		}
		return nil
	}
	lines := u.routeTexts(list, cfg)
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

func (u *ui) routeTexts(list []domain.RouteStatus, cfg config.Config) []string {
	switch {
	case len(list) == 0 && cfg.Proxy != "":
		return []string{u.t("cli.routes.proxy_only"), u.t("cli.routes.scope")}
	case len(list) == 0:
		return []string{u.t("cli.routes.none")}
	}
	lines, direct := []string{u.t("cli.routes.order")}, false
	for i, status := range list {
		direct = direct || status.Kind == string(route.Direct)
		key := "cli.routes.line"
		if status.Via != "" {
			key = "cli.routes.line_via"
		}
		lines = append(lines, u.t(key, "number", strconv.Itoa(i+1), "name", status.Name, "kind", u.t("route.kind."+status.Kind),
			"via", sanitize(status.Via), "state", u.t("route.state."+string(status.State))))
		if status.Problem != "" && status.State != domain.RouteIsOff {
			key := "cli.routes.problem"
			if status.Line > 0 {
				key = "cli.routes.problem_line"
			}
			lines = append(lines, u.t(key, "problem", u.t("route.problem."+string(status.Problem)), "line", strconv.Itoa(status.Line)))
		}
		if len(status.Ignored) > 0 {
			lines = append(lines, u.t("cli.routes.ignored", "settings", strings.Join(status.Ignored, ", ")))
		}
		for _, rest := range status.Rests {
			lines = append(lines, u.t("cli.routes.rest", "site", sanitize(rest.Site), "time", u.timeLeft(rest.Until)))
		}
	}
	if !direct {
		lines = append(lines, u.t("cli.routes.no_direct"))
	}
	if allOff(list) {
		lines = append(lines, u.t("cli.routes.all_off"))
	}
	return append(lines, u.t("cli.routes.scope"))
}

func (u *ui) printRouteTest(w io.Writer, result domain.RouteTest, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(w).Encode(routeTestLine{
			Type: "route_test", Name: result.Route, OK: result.OK, Problem: string(result.Problem), Address: result.Address,
			DirectAddress: result.Direct, AnswerMillis: result.Connect.Milliseconds(), BytesPerSecond: result.BytesPerSecond,
			Site: result.Site, SiteError: result.SiteError,
		})
	}
	if !result.OK {
		_, err := fmt.Fprintln(w, u.t("cli.routes.test_failed", "name", result.Route, "problem", u.t("route.problem."+string(result.Problem))))
		return err
	}
	lines := []string{u.t("cli.routes.test_ok", "name", result.Route, "connect", result.Connect.Round(time.Millisecond).String())}
	switch result.Address {
	case "":
	case result.Direct:
		lines = append(lines, u.t("cli.routes.test_same", "address", result.Address))
	default:
		lines = append(lines, u.t("cli.routes.test_address", "address", result.Address))
		if result.Direct != "" {
			lines = append(lines, u.t("cli.routes.test_direct", "address", result.Direct))
		}
	}
	if result.BytesPerSecond > 0 {
		lines = append(lines, u.t("cli.routes.test_speed", "speed", config.ByteSize(result.BytesPerSecond).String())) // #nosec G115 -- positive
	}
	switch site := sanitize(app.SiteOf(result.Site)); {
	case result.Site == "":
	case result.SiteError == "":
		lines = append(lines, u.t("cli.routes.test_site_ok", "site", site))
	default:
		lines = append(lines, u.t("cli.routes.test_site_failed", "site", site, "error", sanitize(result.SiteError)))
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}
