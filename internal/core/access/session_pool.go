package access

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ErrNoHealthySession reports that no unexpired session meets the requested policy.
var ErrNoHealthySession = errors.New("no healthy cookie session is available")

type sessionStore interface {
	ListSessions(context.Context, domain.SessionFilter) ([]domain.CookieSession, error)
	SetSessionHealth(context.Context, string, int64, time.Time) error
}

// SessionRequirements filters sessions for age-restricted or member content.
type SessionRequirements struct {
	AgeVerified bool
	Member      bool
}

// SessionPool rotates among eligible sessions and pins one session per job.
type SessionPool struct {
	Store    sessionStore
	Now      func() time.Time
	Cooldown time.Duration

	mu          sync.Mutex
	cursor      map[string]int
	sticky      map[string]string
	avoid       map[string]string
	failedUntil map[string]time.Time
}

// Select picks an unexpired session matching the ownership and policy filters.
func (p *SessionPool) Select(
	ctx context.Context,
	filter domain.SessionFilter,
	requirements SessionRequirements,
	jobID string,
) (domain.CookieSession, error) {
	return p.SelectAvoid(ctx, filter, requirements, jobID, "")
}

// SelectAvoid prefers a different session from avoidID when alternatives exist.
func (p *SessionPool) SelectAvoid(
	ctx context.Context,
	filter domain.SessionFilter,
	requirements SessionRequirements,
	jobID, avoidID string,
) (domain.CookieSession, error) {
	return p.SelectAvoidExcluding(ctx, filter, requirements, jobID, avoidID, nil)
}

// SelectAvoidExcluding also excludes sessions whose pinned proxies are unavailable.
func (p *SessionPool) SelectAvoidExcluding(
	ctx context.Context,
	filter domain.SessionFilter,
	requirements SessionRequirements,
	jobID, avoidID string,
	excluded map[string]bool,
) (domain.CookieSession, error) {
	if p.Store == nil {
		return domain.CookieSession{}, errors.New("cookie session store is unavailable")
	}
	if !domain.ValidAccessOwner(filter.UserID) {
		return domain.CookieSession{}, errors.New("cookie session selection requires an owner")
	}
	now := time.Now()
	if p.Now != nil {
		now = p.Now()
	}
	sessions, err := p.Store.ListSessions(ctx, filter)
	if err != nil {
		return domain.CookieSession{}, err
	}
	sessions = scopedSessions(sessions, filter)
	eligible := eligibleSessions(sessions, requirements, now)
	available := eligible[:0]
	for _, session := range eligible {
		if !excluded[session.ID] {
			available = append(available, session)
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	return p.selectHealthy(available, sessionFilterKey(filter), jobID, avoidID, now)
}

// NextCooldown returns the earliest recovery time for a matching cooling session.
func (p *SessionPool) NextCooldown(
	ctx context.Context,
	filter domain.SessionFilter,
	requirements SessionRequirements,
) (time.Time, error) {
	if p.Store == nil || !domain.ValidAccessOwner(filter.UserID) {
		return time.Time{}, errors.New("cookie session cooldown requires a store and owner")
	}
	now := time.Now()
	if p.Now != nil {
		now = p.Now()
	}
	sessions, err := p.Store.ListSessions(ctx, filter)
	if err != nil {
		return time.Time{}, err
	}
	sessions = eligibleSessions(scopedSessions(sessions, filter), requirements, now)
	var earliest time.Time
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, session := range sessions {
		until := session.CooldownUntil
		if p.failedUntil[session.ID].After(until) {
			until = p.failedUntil[session.ID]
		}
		if !session.ExpiresAt.IsZero() && !session.ExpiresAt.After(until) {
			continue
		}
		if until.After(now) && (earliest.IsZero() || until.Before(earliest)) {
			earliest = until
		}
	}
	return earliest, nil
}

func (p *SessionPool) selectHealthy(
	eligible []domain.CookieSession,
	key, jobID, avoidID string,
	now time.Time,
) (domain.CookieSession, error) {
	stickyKey := key + "\x00" + jobID
	healthy := eligible[:0]
	for _, session := range eligible {
		if !session.CooldownUntil.After(now) && !p.failedUntil[session.ID].After(now) {
			healthy = append(healthy, session)
		}
	}
	eligible = healthy
	if len(eligible) == 0 {
		return domain.CookieSession{}, ErrNoHealthySession
	}
	if avoidID == "" {
		avoidID = p.avoid[stickyKey]
	}
	if jobID != "" {
		if selected, ok := p.stickySession(eligible, stickyKey); ok {
			if len(eligible) == 1 || selected.ID != avoidID {
				return selected, nil
			}
		}
	}
	if p.cursor == nil {
		p.cursor = make(map[string]int)
	}
	index := p.cursor[key] % len(eligible)
	if len(eligible) > 1 && eligible[index].ID == avoidID {
		index = (index + 1) % len(eligible)
	}
	selected := eligible[index]
	p.cursor[key] = (index + 1) % len(eligible)
	if jobID != "" {
		if p.sticky == nil {
			p.sticky = make(map[string]string)
		}
		p.sticky[stickyKey] = selected.ID
		delete(p.avoid, stickyKey)
	}
	return selected, nil
}

// MarkFailure temporarily excludes a session so the next attempt can rotate.
func (p *SessionPool) MarkFailure(ctx context.Context, session domain.CookieSession) error {
	if p.Store == nil {
		return errors.New("cookie session store is unavailable")
	}
	if session.ID == "" {
		return nil
	}
	cooldown := p.Cooldown
	if cooldown <= 0 {
		cooldown = 5 * time.Minute
	}
	now := time.Now()
	if p.Now != nil {
		now = p.Now()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.Store.SetSessionHealth(ctx, session.ID, session.UserID, now.Add(cooldown)); err != nil {
		return err
	}
	if p.failedUntil == nil {
		p.failedUntil = make(map[string]time.Time)
	}
	p.failedUntil[session.ID] = now.Add(cooldown)
	for key, id := range p.sticky {
		if id == session.ID {
			if p.avoid == nil {
				p.avoid = make(map[string]string)
			}
			p.avoid[key] = id
			delete(p.sticky, key)
		}
	}
	return nil
}

func scopedSessions(sessions []domain.CookieSession, filter domain.SessionFilter) []domain.CookieSession {
	scoped := sessions[:0]
	for _, session := range sessions {
		if session.UserID != filter.UserID {
			continue
		}
		if session.Site != "" && session.Site != filter.Site {
			continue
		}
		if session.ChannelID != "" && session.ChannelID != filter.ChannelID {
			continue
		}
		scoped = append(scoped, session)
	}
	return scoped
}

func eligibleSessions(
	sessions []domain.CookieSession,
	requirements SessionRequirements,
	now time.Time,
) []domain.CookieSession {
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].ID < sessions[j].ID })
	eligible := make([]domain.CookieSession, 0, len(sessions))
	for _, session := range sessions {
		if !session.ExpiresAt.IsZero() && !session.ExpiresAt.After(now) {
			continue
		}
		if requirements.AgeVerified && !session.AgeVerified {
			continue
		}
		if requirements.Member && !session.Member {
			continue
		}
		eligible = append(eligible, session)
	}
	return eligible
}

func (p *SessionPool) stickySession(sessions []domain.CookieSession, key string) (domain.CookieSession, bool) {
	selected := p.sticky[key]
	for _, session := range sessions {
		if session.ID == selected && selected != "" {
			return session, true
		}
	}
	return domain.CookieSession{}, false
}

func sessionFilterKey(filter domain.SessionFilter) string {
	return strconv.FormatInt(filter.UserID, 10) + "\x00" + filter.Site + "\x00" + filter.ChannelID
}
