package wire

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/budget"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/disk"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/urlcheck"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/web"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/webstate"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	corebot "github.com/4r04x4t/YT2Aorg/internal/core/bot"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// tellTelegramTimeout bounds how long a cancellation in the browser waits for
// the message in Telegram to change.
const tellTelegramTimeout = 5 * time.Second

// interfaces are the parts that the bot and the web interface share: one queue,
// one set of limits, one lookup.
type interfaces struct {
	w      *wiring
	cfg    config.Config
	paths  config.Paths
	logger *slog.Logger

	hub     *app.ProgressHub
	store   *observedStore
	lookup  *lookup
	intake  *app.Intake
	manager *app.ChannelManager
	// gate holds the workers back until the setup is complete; nil without the
	// web interface, because nobody could complete the setup then.
	gate   *app.Readiness
	access *app.WebAccess
	sites  *app.SiteDesk
	// hold is the queue hold that the dispatchers share.
	hold *app.QueueHold
	// serving reports that the web interface answers, so that login links work.
	serving atomic.Bool
}

// interfaceParts are what the interfaces have in common with the queue.
type interfaceParts struct {
	store    *sqlstore.Store
	access   *accessParts
	archived app.ArchivedVideos
	logger   *slog.Logger
}

// newInterfaces builds the shared parts. Without the web interface there is no
// gate, and the server works as it did before there was one.
func (w *wiring) newInterfaces(
	ctx context.Context, cfg config.Config, paths config.Paths, parts interfaceParts, withWeb bool,
) *interfaces {
	fetch := domain.FetchOptions{
		CookiesFile:   cfg.Cookies,
		Proxy:         cfg.Proxy,
		Streams:       domain.StreamMode(cfg.Streams),
		SleepRequests: cfg.RateLimit.SleepRequests.Std(),
	}
	logger := parts.logger
	i := &interfaces{w: w, cfg: cfg, paths: paths, logger: logger, hub: &app.ProgressHub{}}
	i.store = &observedStore{Store: parts.store, hub: i.hub}
	i.lookup = w.newLookupResolver(cfg, paths, parts.access.files)
	i.manager = &app.ChannelManager{Channels: parts.store, Resolver: i.lookup, Fetch: fetch, Now: w.sys.Now}
	i.intake = &app.Intake{
		Store:    i.store,
		Resolver: i.lookup,
		Archived: parts.archived,
		Access:   parts.access.guard,
		Listings: i.manager,
		Policy:   urlcheck.New(urlcheck.WithAllowGeneric(cfg.Telegram.AllowGenericURLs)),
		Defaults: domain.JobOptions{
			Collection: cfg.Collection, Fetch: fetch, Comments: cfg.CommentOptions(), Chat: cfg.ChatMode(),
		},
		Limits: app.IntakeLimits{
			Previews:       cfg.Telegram.MaxPendingPreviews,
			QueuedJobs:     cfg.Telegram.MaxQueuedJobs,
			EntriesPerLink: cfg.Telegram.MaxEntriesPerLink,
			Lookups:        cfg.Telegram.MaxConcurrentResolves,
			LookupTimeout:  cfg.Telegram.ResolveTimeout.Std(),
			PreviewTTL:     cfg.Telegram.PreviewTTL.Std(),
		},
	}
	if !withWeb {
		return i
	}
	denoRequired := w.denoRequired(ctx, cfg, paths)
	i.gate = &app.Readiness{
		Check: func(ctx context.Context, known map[string]app.ReadinessItem) []app.ReadinessItem {
			return w.checkReadiness(ctx, cfg, paths, known, denoRequired)
		},
		OnChange: i.readinessChanged,
		Every:    w.sys.Host.LookEvery,
	}
	i.intake.CanLookUp = i.gate.CanLookUp
	i.access = &app.WebAccess{
		Role:       allowlist(cfg.Telegram.Users),
		LoginTTL:   cfg.Web.LoginTTL.Std(),
		SessionTTL: cfg.Web.SessionTTL.Std(),
		OnError:    func(err error) { logger.Warn("web sessions could not be saved", "error", err) },
	}
	return i
}

// allowlist returns the present role of a configured user.
func allowlist(users []config.TelegramUser) func(int64) (admin, known bool) {
	return func(id int64) (bool, bool) {
		for _, user := range users {
			if user.ID == id {
				return user.Role == corebot.RoleAdmin, true
			}
		}
		return false, false
	}
}

func (i *interfaces) readinessChanged(report app.ReadinessReport) {
	if report.Ready {
		i.logger.Info("the setup is complete; the queue runs")
	} else {
		i.logger.Warn("the setup is not complete", "missing", strings.Join(report.Missing(), ","))
	}
	i.hub.ServerChanged()
	i.hub.Refresh(app.TopicOverview)
}

// holdChanged tells the page that the queue waits for a repair, or goes on.
func (i *interfaces) holdChanged() {
	i.hub.ServerChanged()
	i.hub.Refresh(app.TopicOverview)
}

// extendBot gives the bot the shared parts and, with a web interface, login
// links for it.
func (i *interfaces) extendBot(options *corebot.Options) {
	options.Intake, options.Channels, options.Uploads = i.intake, i.manager, i.holdDesk().State
	if i.access != nil {
		options.WebLink = i.webLink
	}
}

// webLink creates a login link for a Telegram user.
func (i *interfaces) webLink(ctx context.Context, userID int64) (corebot.WebLink, error) {
	if !i.serving.Load() {
		return corebot.WebLink{}, corebot.ErrWebOff
	}
	admin, known := i.access.Role(userID)
	if !known {
		return corebot.WebLink{}, corebot.ErrWebOff
	}
	actor, err := app.NewActor(userID, admin)
	if err != nil {
		return corebot.WebLink{}, err
	}
	token, _, err := i.access.IssueLink(ctx, actor)
	if err != nil {
		return corebot.WebLink{}, err
	}
	origin := i.cfg.Web.Origin()
	link := corebot.WebLink{
		URL:     loginLink(webBase(origin, i.cfg.Web.Listen), token),
		Minutes: int(i.cfg.Web.LoginTTL.Std().Minutes()),
	}
	if origin == "" {
		// Nobody can log in to the server as the bot, so its environment says
		// nothing about the address.
		link.Tunnel, _ = webTunnel(i.cfg.Web.Listen, func(string) string { return "" })
	}
	return link, nil
}

// components are the parts that run besides the queue: the check of the setup,
// the watch for keys that somebody stores in a terminal, and the web interface.
func (i *interfaces) components(
	ctx context.Context, shared *sharedArchiver, running *app.RunningJobs, cooldown *app.SiteCooldown,
	pauses *app.PauseNotices, telegramBot *corebot.Bot,
) []ServerComponent {
	i.sites = &app.SiteDesk{Store: i.store.Store, Cooldown: cooldown, Notices: pauses, Now: i.w.sys.Now, OnResume: i.siteResumed}
	i.resumeWithNewAccess(ctx)
	keys := &app.KeysDesk{
		Vault: i.w.newKeyVault(shared), Answer: shared.keyAnswer, Hold: i.hold, Every: i.w.sys.Host.LookEvery,
		OnChange: func(ctx context.Context) {
			_, _ = i.gate.Recheck(ctx, app.PartArchiveKeys)
			i.hub.ServerChanged()
			i.hub.Refresh(app.TopicOverview)
		},
	}
	return []ServerComponent{
		i.gate.Run,
		func(ctx context.Context) error {
			return keys.Run(ctx, func() bool { return !i.gate.Report().Ready })
		},
		func(ctx context.Context) error { return i.serve(ctx, i.deps(keys, running, telegramBot)) },
	}
}

// deps assembles the use cases of the web interface.
func (i *interfaces) deps(keys *app.KeysDesk, running *app.RunningJobs, telegramBot *corebot.Bot) web.Deps {
	here, cfg := i.w.place(), i.cfg
	jobs := &app.JobDesk{
		Store: running.Store(i.store), Intake: i.intake, Repair: here.job,
		Idle: func() bool { return !i.gate.Open() },
	}
	if telegramBot != nil {
		jobs.OnCancel = func(ctx context.Context, job domain.Job) {
			ctx, cancel := context.WithTimeout(ctx, tellTelegramTimeout)
			defer cancel()
			telegramBot.JobCancelled(ctx, job)
		}
	}
	channels := &app.ChannelDesk{
		Manager: i.manager, Intake: i.intake, OnChange: func() { i.hub.Refresh(app.TopicChannels) },
	}
	proxies, _ := cfg.Web.Proxies() // checked when the configuration was loaded
	uploads := i.holdDesk()
	return web.Deps{
		Access: i.access,
		View: &app.ServerView{
			Version: i.w.info.Version, StartedAt: time.Now(), Telegram: telegramBot != nil,
			VideoWorkers: max(cfg.Threads.Downloads, 1), LiveWorkers: max(cfg.Threads.Live, 1),
			Jobs: jobs, Readiness: i.gate, Hold: i.hold, Uploads: uploads.State, Disk: i.diskState, DataCap: i.dataCapState, Sites: i.sites,
		},
		Setup:           &app.SetupDesk{Readiness: i.gate, Hold: i.hold},
		Keys:            keys,
		Settings:        &app.SettingsDesk{Read: i.settings},
		Jobs:            jobs,
		Sites:           i.sites,
		Previews:        &app.PreviewBoard{Intake: i.intake, OnChange: i.hub.PreviewChanged},
		Channels:        channels,
		ChannelRequests: &app.ChannelBoard{Desk: channels, OnChange: i.hub.ChannelRequestChanged},
		Hub:             i.hub,
		LiveSegments:    i.store.ListLiveSegments,
		Version:         i.w.info.Version,
		TimeZone:        timeZone(i.w.sys.Getenv),
		Languages:       i18n.Supported(),
		Limits: web.Limits{
			MaxAttempts:   cfg.Server.MaxAttempts,
			RetentionDays: int(cfg.Server.Retention.Std().Hours() / 24),
		},
		KeysCommand: here.command("setup", "--skip-tools"),
		AddCommand: func(link string) string {
			return here.command("jobs", "add", "--collection", cmp.Or(cfg.Collection, communityCollection), plainLink(link))
		},
		Origin:  cfg.Web.Origin(),
		Local:   cfg.Web.Local(),
		Proxies: proxies,
		Logger:  i.logger,
	}
}

// siteResumed tells the page about jobs that go on after the pause of a site.
func (i *interfaces) siteResumed(jobs []string) {
	for _, id := range jobs {
		i.hub.Changed(id)
	}
	i.hub.Refresh(app.TopicOverview)
}

// resumeWithNewAccess ends the pauses after a bot check when the cookies or the
// settings have changed since: that is the repair, and the server was just
// restarted for it.
func (i *interfaces) resumeWithNewAccess(ctx context.Context) {
	if i.cfg.Cookies == "" && i.cfg.Proxy == "" {
		return
	}
	var changed time.Time
	for _, file := range []string{i.cfg.Cookies, i.paths.ConfigFile()} {
		if info, err := os.Stat(file); err == nil && info.ModTime().After(changed) {
			changed = info.ModTime()
		}
	}
	if err := i.sites.ResumeAfterChange(ctx, changed); err != nil {
		i.logger.Warn("the pause of a site could not be ended", "error", err)
	}
}

// serve runs the web interface. When it cannot start, a server that is ready
// goes on without it; one that waits for its setup ends, because nobody could
// ever complete it.
func (i *interfaces) serve(ctx context.Context, deps web.Deps) error {
	defer deps.Previews.Close()
	defer deps.ChannelRequests.Close()
	err := i.listenAndServe(ctx, deps)
	if err == nil || ctx.Err() != nil {
		return nil
	}
	status, checkErr := i.w.queueStatus(ctx, i.cfg, i.paths)
	if ctx.Err() != nil {
		return nil // the server stops
	}
	if checkErr != nil || !status.Ready {
		return fmt.Errorf("the setup is not complete and the web interface cannot start: %w", err)
	}
	i.logger.Error("the web interface is off", "error", err)
	i.gate.Release()
	return nil
}

func (i *interfaces) listenAndServe(ctx context.Context, deps web.Deps) error {
	cfg := i.cfg.Web
	if cfg.TLSCert != "" {
		certificate, err := web.LoadCertificate(cfg.TLSCert, cfg.TLSKey, i.logger)
		if err != nil {
			return err
		}
		deps.Certificate = certificate
	}
	state, err := webstate.Open(i.paths.Data, i.logger)
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	release, err := state.Lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	i.access.Store = state
	if err := i.access.Start(ctx); err != nil {
		return err
	}
	server, err := web.New(deps)
	if err != nil {
		return err
	}
	listener, err := i.w.host().Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Listen, err)
	}
	if err := state.Announce(webstate.Server{
		Listen: cfg.Listen, Base: webBase(cfg.Origin(), cfg.Listen), Public: cfg.Origin() != "",
		LoginSeconds: int(cfg.LoginTTL.Std().Seconds()), StartedAt: time.Now().UTC(),
	}); err != nil {
		return errors.Join(err, listener.Close())
	}
	i.serving.Store(true)
	defer i.serving.Store(false)
	i.logger.Info("web interface ready", "listen", cfg.Listen)
	return server.Run(ctx, listener)
}

func (i *interfaces) diskState(context.Context) *app.DiskState {
	dir, err := i.w.workDir(i.cfg, i.paths)
	if err != nil {
		return nil
	}
	free, err := disk.Free(dir)
	if err != nil {
		return nil
	}
	return &app.DiskState{Free: clampInt64(free), Reserve: clampInt64(uint64(i.cfg.Reserve))}
}

func (i *interfaces) dataCapState(ctx context.Context) *app.DataCapState {
	limit := clampInt64(uint64(i.cfg.DataCap.Limit))
	if limit == 0 {
		return nil
	}
	used := budget.New(filepath.Join(i.paths.Data, "usage.json"), limit, budget.Period(i.cfg.DataCap.Period))
	left, _, err := used.Remaining(ctx)
	if err != nil {
		return nil
	}
	now := time.Now().UTC()
	resets := time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	if i.cfg.DataCap.Period == config.PeriodDay {
		resets = time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
	}
	return &app.DataCapState{Limit: limit, Used: limit - left, Period: string(i.cfg.DataCap.Period), ResetsAt: resets}
}

// clampInt64 keeps sizes that no disk has from becoming negative.
func clampInt64(value uint64) int64 {
	return int64(min(value, 1<<62)) // #nosec G115 -- capped
}

// timeZone names the zone that schedules are written in, for example
// Europe/Budapest. Go calls it only "Local".
func timeZone(getenv func(string) string) string {
	if zone := strings.TrimPrefix(getenv("TZ"), ":"); zone != "" {
		if _, err := time.LoadLocation(zone); err == nil {
			return zone
		}
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if _, zone, ok := strings.Cut(target, "zoneinfo/"); ok {
			return zone
		}
	}
	name, offset := time.Now().Zone()
	if name == "UTC" || offset == 0 {
		return "UTC"
	}
	return time.Now().Format("UTC-07:00")
}

// serverStatus checks what the queue and the web interface need.
func (w *wiring) serverStatus(ctx context.Context, cfg config.Config, paths config.Paths) (cli.ServerStatus, error) {
	status, err := w.queueStatus(ctx, cfg, paths)
	if err != nil {
		return status, err
	}
	status.WebDir = webstate.Path(paths.Data)
	if status.WebReason = w.webProblem(ctx, cfg, paths); status.WebReason != "" {
		return status, nil
	}
	origin, here := cfg.Web.Origin(), w.place()
	status.WebEnabled, status.WebURL, status.WebLogin = true, webBase(origin, cfg.Web.Listen), here.login()
	if origin == "" {
		status.WebTunnel, status.WebTunnelHost = webTunnel(cfg.Web.Listen, w.sys.Getenv)
	}
	// With the web interface the server also waits for parts that are only
	// needed for a complete setup, and says so at once.
	items := w.readinessItems(cfg, status.Checks, w.denoRequired(ctx, cfg, paths))
	status.Ready = status.Ready && len(app.ReadinessReport{Items: items}.Missing()) == 0
	return status, nil
}

// webProblem names the reason why the web interface cannot start, or "".
func (w *wiring) webProblem(_ context.Context, cfg config.Config, paths config.Paths) string {
	if !cfg.Web.Enabled {
		return "disabled"
	}
	if cfg.Web.TLSCert != "" {
		if _, err := web.LoadCertificate(cfg.Web.TLSCert, cfg.Web.TLSKey, nil); err != nil {
			return "tls_files"
		}
	}
	state, err := webstate.Open(paths.Data, nil)
	if err != nil {
		return "state_dir"
	}
	defer func() { _ = state.Close() }()
	switch free, err := state.Free(); {
	case err != nil:
		return "state_dir"
	case !free:
		return "already_running"
	}
	listener, err := w.host().Listen("tcp", cfg.Web.Listen)
	if err != nil {
		if addressInUse(err) {
			return "address_in_use"
		}
		return "address_unusable"
	}
	_ = listener.Close()
	return ""
}

// addressInUse also knows the number that Windows uses.
func addressInUse(err error) bool {
	const windowsInUse = syscall.Errno(10048)
	var problem *net.OpError
	return errors.As(err, &problem) && (errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, windowsInUse))
}
