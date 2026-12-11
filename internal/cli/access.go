package cli

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	localAccessOwner = domain.LocalAccessOwner
	maxCookieInput   = 1 << 20
)

func newProxiesCmd(deps Deps, u *ui) *cobra.Command {
	var configPath string
	cmd := &cobra.Command{Use: "proxies", Short: "Manage encrypted outbound proxies", Args: cobra.NoArgs}
	cmd.PersistentFlags().StringVar(&configPath, "config", "", "configuration file")
	cmd.AddCommand(
		newProxyAddCmd(deps, u, &configPath),
		newProxyListCmd(deps, u, &configPath),
		newProxyRemoveCmd(deps, u, &configPath),
		newProxyTestCmd(deps, u, &configPath),
		newRecoverLegacyCmd(deps, u, &configPath, "proxy"),
	)
	return cmd
}

func newProxyAddCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	var label, site, channel string
	var auth bool
	cmd := &cobra.Command{
		Use:   "add <proxy-endpoint>",
		Short: "Add an HTTP, HTTPS, or SOCKS5 proxy",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			parsed, err := url.Parse(args[0])
			if err != nil || parsed.User != nil {
				return errors.New("pass a proxy endpoint without credentials; use --auth to enter them securely")
			}
			if auth {
				if deps.Prompt == nil {
					return errors.New("secure proxy authentication prompt is unavailable")
				}
				username, err := deps.Prompt.Line(u.t("cli.proxies.username_prompt"))
				if err != nil {
					return err
				}
				password, err := deps.Prompt.Secret(u.t("cli.proxies.password_prompt"))
				if err != nil {
					return err
				}
				if strings.TrimSpace(username) == "" || password == "" {
					return errors.New("proxy username and password are required")
				}
				parsed.User = url.UserPassword(strings.TrimSpace(username), password)
			}
			proxy := domain.Proxy{
				Label: label, URL: parsed.String(), Site: site, ChannelID: channel,
				UserID: localAccessOwner, Enabled: true,
			}
			if err := domain.ValidateProxyURL(proxy.URL); err != nil {
				return err
			}
			return runAccess(cmd, deps, *configPath, func(service AccessService) error {
				if err := service.SaveProxy(cmd.Context(), proxy); err != nil {
					return err
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.proxies.added", "label", sanitize(label)))
				return err
			})
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&label, "label", "", "short label for this proxy")
	flags.StringVar(&site, "site", "", "site host this proxy applies to (empty uses all sites)")
	flags.StringVar(&channel, "channel", "", "optional channel ID this proxy applies to")
	flags.BoolVar(&auth, "auth", false, "prompt securely for proxy username and password")
	_ = cmd.MarkFlagRequired("label")
	return cmd
}

func newProxyListCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	var legacy bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List your proxies without revealing credentials",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runAccess(cmd, deps, *configPath, func(service AccessService) error {
				owner := localAccessOwner
				if legacy {
					owner = domain.LegacyAccessOwner
				}
				proxies, err := service.ListProxies(cmd.Context(), domain.ProxyFilter{UserID: owner})
				if err != nil {
					return err
				}
				if len(proxies) == 0 {
					_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.proxies.empty"))
					return err
				}
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.proxies.header")); err != nil {
					return err
				}
				for _, proxy := range proxies {
					if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\t%t\t%s\n",
						sanitize(proxy.ID), sanitize(proxy.Label), sanitize(proxy.Site),
						proxy.Enabled, domain.MaskProxyURL(proxy.URL)); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&legacy, "legacy", false, "show quarantined records with ambiguous ownership")
	return cmd
}

func newProxyTestCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "test <proxy-id>",
		Short: "Test proxy connectivity to YouTube",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAccess(cmd, deps, *configPath, func(service AccessService) error {
				if err := service.TestProxy(cmd.Context(), args[0], localAccessOwner); err != nil {
					return err
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.proxies.tested"))
				return err
			})
		},
	}
}

func newProxyRemoveCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <proxy-id>",
		Short: "Remove one of your proxies",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAccess(cmd, deps, *configPath, func(service AccessService) error {
				if err := service.RemoveProxy(cmd.Context(), args[0], localAccessOwner); err != nil {
					return err
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.proxies.removed"))
				return err
			})
		},
	}
}

func newSessionsCmd(deps Deps, u *ui) *cobra.Command {
	var configPath string
	cmd := &cobra.Command{Use: "sessions", Short: "Manage your private cookie sessions", Args: cobra.NoArgs}
	cmd.PersistentFlags().StringVar(&configPath, "config", "", "configuration file")
	cmd.AddCommand(
		newSessionAddCmd(deps, u, &configPath),
		newSessionListCmd(deps, u, &configPath),
		newSessionRemoveCmd(deps, u, &configPath),
		newRecoverLegacyCmd(deps, u, &configPath, "session"),
	)
	return cmd
}

func newSessionAddCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	var name, site, channel, proxyID string
	var ageVerified, member bool
	cmd := &cobra.Command{
		Use:   "add <cookies.txt>",
		Short: "Import your Netscape cookies into encrypted storage",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cookies, err := readCookieInput(args[0])
			if err != nil {
				return err
			}
			session := domain.CookieSession{
				Name: name, Site: site, ChannelID: channel, ProxyID: proxyID,
				UserID: localAccessOwner, AgeVerified: ageVerified, Member: member,
			}
			return runAccess(cmd, deps, *configPath, func(service AccessService) error {
				created, err := service.ImportSession(cmd.Context(), session, cookies)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.sessions.added", "id", sanitize(created.ID)))
				return err
			})
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&name, "name", "", "name for this session")
	flags.StringVar(&site, "site", "", "site host this session applies to")
	flags.StringVar(&channel, "channel", "", "optional channel ID this session applies to")
	flags.StringVar(&proxyID, "proxy-id", "", "optional pinned proxy ID")
	flags.BoolVar(&ageVerified, "age-verified", false, "mark this as an age-verified session")
	flags.BoolVar(&member, "member", false, "mark this as a channel-member session")
	_ = cmd.MarkFlagRequired("name")
	_ = cmd.MarkFlagRequired("site")
	return cmd
}

func newSessionListCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	var legacy bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List your cookie sessions without showing cookie data",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runAccess(cmd, deps, *configPath, func(service AccessService) error {
				owner := localAccessOwner
				if legacy {
					owner = domain.LegacyAccessOwner
				}
				sessions, err := service.ListSessions(cmd.Context(), domain.SessionFilter{UserID: owner})
				if err != nil {
					return err
				}
				if len(sessions) == 0 {
					_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.sessions.empty"))
					return err
				}
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.sessions.header")); err != nil {
					return err
				}
				for _, session := range sessions {
					expiry := u.t("cli.sessions.never")
					if !session.ExpiresAt.IsZero() {
						expiry = session.ExpiresAt.UTC().Format(time.RFC3339)
					}
					if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\t%s\t%t\t%t\t%s\n",
						sanitize(session.ID), sanitize(session.Name), sanitize(session.Site),
						sanitize(session.ChannelID), session.AgeVerified, session.Member, expiry); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&legacy, "legacy", false, "show quarantined records with ambiguous ownership")
	return cmd
}

func newRecoverLegacyCmd(deps Deps, u *ui, configPath *string, kind string) *cobra.Command {
	var ownerName string
	cmd := &cobra.Command{
		Use:   "recover-legacy <id>",
		Short: "Assign a quarantined record to its confirmed original owner",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var owner int64
			switch ownerName {
			case "local":
				owner = domain.LocalAccessOwner
			case "telegram-1":
				owner = 1
			default:
				return errors.New("specify --owner local or --owner telegram-1 after confirming who owns the record")
			}
			return runAccess(cmd, deps, *configPath, func(service AccessService) error {
				if err := service.RecoverLegacy(cmd.Context(), kind, args[0], owner); err != nil {
					return err
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.access.recovered"))
				return err
			})
		},
	}
	cmd.Flags().StringVar(&ownerName, "owner", "", "confirmed original owner: local or telegram-1")
	_ = cmd.MarkFlagRequired("owner")
	return cmd
}

func newSessionRemoveCmd(deps Deps, u *ui, configPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <session-id>",
		Short: "Remove one of your cookie sessions",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAccess(cmd, deps, *configPath, func(service AccessService) error {
				if err := service.RemoveSession(cmd.Context(), args[0], localAccessOwner); err != nil {
					return err
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.sessions.removed"))
				return err
			})
		},
	}
}

func readCookieInput(path string) (cookies []byte, err error) {
	file, err := os.Open(path) // #nosec G304 -- the user explicitly supplies the import file
	if err != nil {
		return nil, fmt.Errorf("open cookie file: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	cookies, err = io.ReadAll(io.LimitReader(file, maxCookieInput+1))
	if err != nil {
		return nil, errors.New("read cookie file")
	}
	if len(cookies) > maxCookieInput {
		return nil, errors.New("cookie file exceeds the 1 MiB limit")
	}
	return cookies, nil
}

func runAccess(
	cmd *cobra.Command,
	deps Deps,
	configPath string,
	run func(AccessService) error,
) (err error) {
	if deps.NewAccess == nil {
		return errNotWired
	}
	cfg, paths, err := commandConfig(cmd, deps, configPath)
	if err != nil {
		return err
	}
	service, err := deps.NewAccess(cmd.Context(), cfg, paths)
	if err != nil {
		return err
	}
	if service == nil {
		return errors.New("access service dependency returned nil")
	}
	defer func() { err = errors.Join(err, service.Close()) }()
	return run(service)
}
