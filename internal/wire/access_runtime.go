package wire

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type runtimeAccessStore interface {
	ListProxies(context.Context, domain.ProxyFilter) ([]domain.Proxy, error)
	GetProxy(context.Context, string) (domain.Proxy, error)
}

type accessArchiveRunner struct {
	inner    app.ArchiveJobRunner
	store    runtimeAccessStore
	sessions *access.SessionPool
	proxies  *access.ProxyPool
	job      domain.Job
}

func (s *sharedArchiver) previewFetch(
	ctx context.Context,
	userID int64,
	rawURL string,
	fetch domain.FetchOptions,
) (domain.FetchOptions, error) {
	return s.scopedFetch(ctx, userID, "", rawURL, fetch)
}

func (s *sharedArchiver) channelFetch(
	ctx context.Context,
	channel domain.Channel,
	fetch domain.FetchOptions,
) (domain.FetchOptions, error) {
	return s.scopedFetch(ctx, channel.UserID, channel.ID, channel.URL, fetch)
}

func (s *sharedArchiver) scopedFetch(
	ctx context.Context,
	userID int64,
	channelID, rawURL string,
	fetch domain.FetchOptions,
) (domain.FetchOptions, error) {
	runner := accessArchiveRunner{
		store: s.accessStore, sessions: s.sessions, proxies: s.proxies,
		job: domain.Job{UserID: userID, URL: rawURL, Options: domain.JobOptions{ChannelID: channelID}},
	}
	options := app.Options{Fetch: fetch, IncludeMembersOnly: s.cfg.IncludeMembersOnly}
	if _, _, _, _, err := runner.selectAccess(ctx, &options); err != nil {
		return domain.FetchOptions{}, err
	}
	return options.Fetch, nil
}

func (r *accessArchiveRunner) ArchiveMany(
	ctx context.Context,
	urls []string,
	options app.Options,
) (app.Report, error) {
	session, selectedSession, proxy, selectedProxy, err := r.selectAccess(ctx, &options)
	if err != nil {
		return app.Report{}, err
	}

	report, runErr := r.inner.ArchiveMany(ctx, urls, options)
	botCheck := hasAccessError(report, runErr, domain.ErrBotCheck)
	timeout := hasAccessError(report, runErr, domain.ErrAccessTimeout)
	if !botCheck && !timeout && r.shouldDeferAge(ctx, options, session, report, runErr) {
		return r.deferCoolingAgeSession(ctx, report, runErr)
	}
	if ctx.Err() != nil || (!botCheck && (!timeout || !selectedProxy)) {
		return report, runErr
	}
	if err := r.markAccessFailure(ctx, session, proxy, selectedSession, selectedProxy, botCheck); err != nil {
		return report, errors.Join(
			r.wrapAccessFailure(runErr, session.ID, proxy.ID, botCheck, timeout && selectedProxy),
			err, r.reportAccessFailure(report, session.ID, proxy.ID, botCheck, timeout && selectedProxy),
		)
	}
	wrap := func(err error) error {
		return r.wrapAccessFailure(err, session.ID, proxy.ID, botCheck, timeout && selectedProxy)
	}
	runErr = wrap(runErr)
	for i := range report.Results {
		report.Results[i].Err = wrap(report.Results[i].Err)
	}
	return report, runErr
}

func (r *accessArchiveRunner) reportAccessFailure(
	report app.Report, sessionID, proxyID string, botCheck, timeout bool,
) error {
	for _, result := range report.Results {
		if errors.Is(result.Err, domain.ErrBotCheck) || (timeout && errors.Is(result.Err, domain.ErrAccessTimeout)) {
			return r.wrapAccessFailure(result.Err, sessionID, proxyID, botCheck, timeout)
		}
	}
	return nil
}

func (r *accessArchiveRunner) shouldDeferAge(
	ctx context.Context, options app.Options, session domain.CookieSession, report app.Report, runErr error,
) bool {
	return ctx.Err() == nil && !options.Fetch.CookiesExplicit && !session.AgeVerified &&
		r.sessions != nil && domain.ValidAccessOwner(r.job.UserID) &&
		hasAccessError(report, runErr, domain.ErrAgeRestricted)
}

func (r *accessArchiveRunner) deferCoolingAgeSession(
	ctx context.Context, report app.Report, runErr error,
) (app.Report, error) {
	filter := domain.SessionFilter{UserID: r.job.UserID, Site: accessSite(r.job.URL), ChannelID: r.job.Options.ChannelID}
	until, err := r.sessions.NextCooldown(ctx, filter, access.SessionRequirements{AgeVerified: true})
	if err != nil {
		return report, errors.Join(runErr, fmt.Errorf("check cookie session cooldown: %w", err))
	}
	if until.IsZero() {
		return report, runErr
	}
	wrap := func(err error) error {
		if errors.Is(err, domain.ErrAgeRestricted) {
			return &domain.AccessCooldown{Cause: err, Until: until}
		}
		return err
	}
	runErr = wrap(runErr)
	for i := range report.Results {
		report.Results[i].Err = wrap(report.Results[i].Err)
	}
	return report, runErr
}

func (r *accessArchiveRunner) markAccessFailure(
	ctx context.Context,
	session domain.CookieSession,
	proxy domain.Proxy,
	selectedSession, selectedProxy, botCheck bool,
) error {
	var sessionErr error
	if botCheck && selectedSession {
		sessionErr = r.sessions.MarkFailure(ctx, session)
	}
	if selectedProxy {
		return errors.Join(sessionErr, r.proxies.MarkFailure(ctx, proxy))
	}
	return sessionErr
}

func (r *accessArchiveRunner) wrapAccessFailure(err error, sessionID, proxyID string, botCheck, timeout bool) error {
	if !errors.Is(err, domain.ErrBotCheck) && (!timeout || !errors.Is(err, domain.ErrAccessTimeout)) {
		return err
	}
	if !botCheck {
		sessionID = r.job.Options.LastFailedSession
	}
	return &domain.AccessFailure{Cause: err, SessionID: sessionID, ProxyID: proxyID}
}

func (r *accessArchiveRunner) selectAccess(
	ctx context.Context,
	options *app.Options,
) (domain.CookieSession, bool, domain.Proxy, bool, error) {
	excluded := make(map[string]bool)
	var earliest time.Time
	for {
		session, selectedSession, err := r.selectSession(ctx, options, excluded)
		if err != nil {
			return domain.CookieSession{}, false, domain.Proxy{}, false, err
		}
		if !selectedSession && len(excluded) == 0 {
			if err := r.coolingSessionAfterFailure(ctx, options); err != nil {
				return domain.CookieSession{}, false, domain.Proxy{}, false, err
			}
		}
		if !selectedSession && len(excluded) != 0 {
			filter := domain.SessionFilter{UserID: r.job.UserID, Site: accessSite(r.job.URL), ChannelID: r.job.Options.ChannelID}
			until, cooldownErr := r.sessions.NextCooldown(ctx, filter, access.SessionRequirements{Member: options.IncludeMembersOnly})
			if cooldownErr != nil {
				return domain.CookieSession{}, false, domain.Proxy{}, false, fmt.Errorf("check cookie session cooldown: %w", cooldownErr)
			}
			if !until.IsZero() && (earliest.IsZero() || until.Before(earliest)) {
				earliest = until
			}
			if !earliest.IsZero() {
				err = &domain.AccessCooldown{Cause: domain.ErrPinnedProxyUnavailable, Until: earliest}
			} else {
				err = domain.ErrPinnedProxyUnavailable
			}
			return domain.CookieSession{}, false, domain.Proxy{}, false, err
		}
		proxy, selectedProxy, err := r.selectProxy(ctx, session, options)
		if !selectedSession || !errors.Is(err, domain.ErrPinnedProxyUnavailable) {
			return session, selectedSession, proxy, selectedProxy, err
		}
		earliest = pinnedRecoveryTime(session, err, earliest)
		excluded[session.ID] = true
	}
}

func (r *accessArchiveRunner) coolingSessionAfterFailure(ctx context.Context, options *app.Options) error {
	if r.job.Options.LastFailedSession == "" || options.Fetch.CookiesExplicit ||
		r.sessions == nil || !domain.ValidAccessOwner(r.job.UserID) {
		return nil
	}
	filter := domain.SessionFilter{UserID: r.job.UserID, Site: accessSite(r.job.URL), ChannelID: r.job.Options.ChannelID}
	until, err := r.sessions.NextCooldown(ctx, filter, access.SessionRequirements{Member: options.IncludeMembersOnly})
	if err != nil {
		return fmt.Errorf("check cookie session cooldown: %w", err)
	}
	if !until.IsZero() {
		return &domain.AccessCooldown{Cause: access.ErrNoHealthySession, Until: until}
	}
	return nil
}

func pinnedRecoveryTime(session domain.CookieSession, err error, earliest time.Time) time.Time {
	var cooldown *domain.AccessCooldown
	if errors.As(err, &cooldown) &&
		(session.ExpiresAt.IsZero() || session.ExpiresAt.After(cooldown.Until)) &&
		(earliest.IsZero() || cooldown.Until.Before(earliest)) {
		return cooldown.Until
	}
	return earliest
}

func (r *accessArchiveRunner) selectSession(
	ctx context.Context,
	options *app.Options,
	excluded map[string]bool,
) (domain.CookieSession, bool, error) {
	if options.Fetch.CookiesExplicit || !domain.ValidAccessOwner(r.job.UserID) || r.sessions == nil {
		return domain.CookieSession{}, false, nil
	}
	filter := domain.SessionFilter{UserID: r.job.UserID, Site: accessSite(r.job.URL), ChannelID: r.job.Options.ChannelID}
	requirements := access.SessionRequirements{AgeVerified: true, Member: options.IncludeMembersOnly}
	session, err := r.sessions.SelectAvoidExcluding(ctx, filter, requirements, r.job.ID, r.job.Options.LastFailedSession, excluded)
	if errors.Is(err, access.ErrNoHealthySession) {
		requirements.AgeVerified = false
		session, err = r.sessions.SelectAvoidExcluding(ctx, filter, requirements, r.job.ID, r.job.Options.LastFailedSession, excluded)
	}
	if errors.Is(err, access.ErrNoHealthySession) {
		return domain.CookieSession{}, false, nil
	}
	if err != nil {
		return domain.CookieSession{}, false, fmt.Errorf("select cookie session: %w", err)
	}
	options.Fetch.CookieData = session.Cookies
	options.Fetch.CookiesFile = ""
	options.Fetch.AgeVerified = session.AgeVerified
	options.Fetch.Member = session.Member
	return session, true, nil
}

func (r *accessArchiveRunner) selectProxy(
	ctx context.Context,
	session domain.CookieSession,
	options *app.Options,
) (domain.Proxy, bool, error) {
	if options.Fetch.ProxyExplicit || !domain.ValidAccessOwner(r.job.UserID) {
		return domain.Proxy{}, false, nil
	}
	if r.store == nil || r.proxies == nil {
		if session.ProxyID != "" {
			return domain.Proxy{}, false, domain.ErrPinnedProxyUnavailable
		}
		return domain.Proxy{}, false, nil
	}
	filter := domain.ProxyFilter{UserID: r.job.UserID, Site: accessSite(r.job.URL), ChannelID: r.job.Options.ChannelID}
	if session.ProxyID != "" {
		proxy, selected, err := r.pinnedProxy(ctx, session, filter)
		if err != nil {
			return domain.Proxy{}, false, err
		}
		if selected {
			options.Fetch.Proxy = proxy.URL
			return proxy, true, nil
		}
		if !proxy.CooldownUntil.IsZero() {
			return domain.Proxy{}, false, &domain.AccessCooldown{
				Cause: domain.ErrPinnedProxyUnavailable, Until: proxy.CooldownUntil,
			}
		}
		return domain.Proxy{}, false, domain.ErrPinnedProxyUnavailable
	}
	proxy, err := r.proxies.SelectAvoid(ctx, filter, r.job.ID, r.job.Options.LastFailedProxy)
	if err == nil {
		options.Fetch.Proxy = proxy.URL
		return proxy, true, nil
	}
	if !errors.Is(err, access.ErrNoHealthyProxy) {
		return domain.Proxy{}, false, fmt.Errorf("select proxy: %w", err)
	}
	poolErr := err
	all, err := r.store.ListProxies(ctx, filter)
	if err != nil {
		return domain.Proxy{}, false, fmt.Errorf("list proxies: %w", err)
	}
	if len(all) > 0 {
		return domain.Proxy{}, false, r.proxyUnavailableError(all, filter, poolErr)
	}
	return domain.Proxy{}, false, nil
}

func (r *accessArchiveRunner) proxyUnavailableError(all []domain.Proxy, filter domain.ProxyFilter, cause error) error {
	now := time.Now()
	if r.proxies.Now != nil {
		now = r.proxies.Now()
	}
	var earliest time.Time
	for _, candidate := range all {
		until := r.proxies.EffectiveCooldown(candidate)
		if candidate.UserID != filter.UserID || !candidate.Enabled ||
			!proxySiteMatches(candidate, filter) || !until.After(now) {
			continue
		}
		if earliest.IsZero() || until.Before(earliest) {
			earliest = until
		}
	}
	if !earliest.IsZero() {
		return &domain.AccessCooldown{Cause: cause, Until: earliest}
	}
	return cause
}

func (r *accessArchiveRunner) pinnedProxy(
	ctx context.Context,
	session domain.CookieSession,
	filter domain.ProxyFilter,
) (domain.Proxy, bool, error) {
	proxy, err := r.store.GetProxy(ctx, session.ProxyID)
	if errors.Is(err, domain.ErrAccessNotFound) {
		return domain.Proxy{}, false, nil
	}
	if err != nil {
		return domain.Proxy{}, false, fmt.Errorf("load session proxy: %w", err)
	}
	if proxy.UserID != r.job.UserID || !proxy.Enabled || !proxySiteMatches(proxy, filter) {
		return domain.Proxy{}, false, nil
	}
	current := time.Now()
	if r.proxies.Now != nil {
		current = r.proxies.Now()
	}
	proxy.CooldownUntil = r.proxies.EffectiveCooldown(proxy)
	if !proxy.CooldownUntil.IsZero() && proxy.CooldownUntil.After(current) {
		return proxy, false, nil
	}
	return proxy, true, nil
}

func proxySiteMatches(proxy domain.Proxy, filter domain.ProxyFilter) bool {
	if proxy.Site != "" && proxy.Site != filter.Site {
		return false
	}
	return proxy.ChannelID == "" || proxy.ChannelID == filter.ChannelID
}

func accessSite(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host, err := domain.NormalizeAccessSite(parsed.Hostname())
	if err != nil {
		return ""
	}
	return host
}

func hasAccessError(report app.Report, err, kind error) bool {
	if errors.Is(err, kind) {
		return true
	}
	for _, result := range report.Results {
		if errors.Is(result.Err, kind) {
			return true
		}
	}
	return false
}
