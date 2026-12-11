package access

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type sessionPoolStoreFake struct {
	sessions []domain.CookieSession
}

type unfilteredSessionStore struct {
	sessions []domain.CookieSession
}

func (s unfilteredSessionStore) ListSessions(context.Context, domain.SessionFilter) ([]domain.CookieSession, error) {
	return append([]domain.CookieSession(nil), s.sessions...), nil
}

func (s unfilteredSessionStore) SetSessionHealth(context.Context, string, int64, time.Time) error {
	return errors.New("not supported")
}

func TestSessionPoolRejectsUnownedAccess(t *testing.T) {
	pool := SessionPool{Store: unfilteredSessionStore{sessions: []domain.CookieSession{{ID: "foreign", UserID: 2}}}}
	if _, err := pool.Select(t.Context(), domain.SessionFilter{UserID: 1}, SessionRequirements{}, "job"); !errors.Is(err, ErrNoHealthySession) {
		t.Fatalf("foreign session selection error = %v", err)
	}
	if _, err := pool.Select(t.Context(), domain.SessionFilter{}, SessionRequirements{}, "job"); err == nil {
		t.Fatal("session selection without an owner succeeded")
	}
}

func TestSessionPoolRetriesOnlyHealthyChoice(t *testing.T) {
	pool := SessionPool{Store: &sessionPoolStoreFake{sessions: []domain.CookieSession{{ID: "only", UserID: 1}}}}
	session, err := pool.SelectAvoid(t.Context(), domain.SessionFilter{UserID: 1}, SessionRequirements{}, "job", "only")
	if err != nil || session.ID != "only" {
		t.Fatalf("single-session retry = %q, %v", session.ID, err)
	}
}

func TestNextCooldownIgnoresOtherOwnersAndIneligibleSessions(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	pool := SessionPool{Store: unfilteredSessionStore{sessions: []domain.CookieSession{
		{ID: "other-owner", UserID: 2, AgeVerified: true, CooldownUntil: now.Add(time.Second)},
		{ID: "other-channel", UserID: 1, Site: "youtube.com", ChannelID: "other", AgeVerified: true, CooldownUntil: now.Add(time.Second)},
		{ID: "expired", UserID: 1, Site: "youtube.com", AgeVerified: true, ExpiresAt: now, CooldownUntil: now.Add(time.Second)},
		{ID: "not-age", UserID: 1, Site: "youtube.com", CooldownUntil: now.Add(time.Second)},
		{ID: "expires-before-recovery", UserID: 1, Site: "youtube.com", AgeVerified: true, ExpiresAt: now.Add(time.Second), CooldownUntil: now.Add(time.Second)},
		{ID: "later", UserID: 1, Site: "youtube.com", AgeVerified: true, CooldownUntil: now.Add(2 * time.Minute)},
		{ID: "earlier", UserID: 1, Site: "youtube.com", AgeVerified: true, CooldownUntil: now.Add(time.Minute)},
	}}, Now: func() time.Time { return now }}
	filter := domain.SessionFilter{UserID: 1, Site: "youtube.com", ChannelID: "mine"}
	until, err := pool.NextCooldown(t.Context(), filter, SessionRequirements{AgeVerified: true})
	if err != nil || !until.Equal(now.Add(time.Minute)) {
		t.Fatalf("next cooldown = %v, error %v", until, err)
	}
	filter.UserID = 0
	if _, err := pool.NextCooldown(t.Context(), filter, SessionRequirements{}); err == nil {
		t.Fatal("cooldown lookup without owner succeeded")
	}
}

func TestNextCooldownHonorsHealthUpdateAfterStaleRead(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	session := domain.CookieSession{ID: "age", UserID: 1, AgeVerified: true}
	store := &sessionPoolStoreFake{sessions: []domain.CookieSession{session}}
	pool := SessionPool{Store: store, Now: func() time.Time { return now }, Cooldown: time.Minute}
	if err := pool.MarkFailure(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	store.sessions[0] = session
	until, err := pool.NextCooldown(t.Context(), domain.SessionFilter{UserID: 1}, SessionRequirements{AgeVerified: true})
	if err != nil || !until.Equal(now.Add(time.Minute)) {
		t.Fatalf("next cooldown = %v, error %v", until, err)
	}
}

func TestSessionPoolAvoidsPreviouslySelectedSession(t *testing.T) {
	pool := SessionPool{Store: &sessionPoolStoreFake{sessions: []domain.CookieSession{
		{ID: "a", UserID: 1}, {ID: "b", UserID: 1},
	}}}
	filter := domain.SessionFilter{UserID: 1}
	first, err := pool.Select(t.Context(), filter, SessionRequirements{}, "job")
	if err != nil {
		t.Fatal(err)
	}
	next, err := pool.SelectAvoid(t.Context(), filter, SessionRequirements{}, "job", first.ID)
	if err != nil || next.ID == first.ID {
		t.Fatalf("avoided session = %q, original %q, error %v", next.ID, first.ID, err)
	}
}

func (s *sessionPoolStoreFake) ListSessions(_ context.Context, filter domain.SessionFilter) ([]domain.CookieSession, error) {
	out := make([]domain.CookieSession, 0, len(s.sessions))
	for _, session := range s.sessions {
		if filter.UserID > 0 && session.UserID != filter.UserID {
			continue
		}
		if filter.Site != "" && session.Site != filter.Site {
			continue
		}
		if filter.ChannelID != "" && session.ChannelID != "" && session.ChannelID != filter.ChannelID {
			continue
		}
		out = append(out, session)
	}
	return out, nil
}

func (s *sessionPoolStoreFake) SetSessionHealth(_ context.Context, id string, owner int64, until time.Time) error {
	for i := range s.sessions {
		if s.sessions[i].ID == id && s.sessions[i].UserID == owner {
			s.sessions[i].CooldownUntil = until
			return nil
		}
	}
	return domain.ErrAccessNotFound
}

func TestSessionPoolRotatesAndPinsEligibleSessions(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &sessionPoolStoreFake{sessions: []domain.CookieSession{
		{ID: "expired", UserID: 1, Site: "youtube.com", AgeVerified: true, ExpiresAt: now},
		{ID: "a", UserID: 1, Site: "youtube.com", AgeVerified: true, ChannelID: "c"},
		{ID: "b", UserID: 1, Site: "youtube.com", AgeVerified: true, ChannelID: "c"},
		{ID: "not-verified", UserID: 1, Site: "youtube.com"},
		{ID: "other-user", UserID: 2, Site: "youtube.com", AgeVerified: true},
	}}
	pool := SessionPool{Store: store, Now: func() time.Time { return now }}
	filter := domain.SessionFilter{UserID: 1, Site: "youtube.com", ChannelID: "c"}
	requirements := SessionRequirements{AgeVerified: true}

	first, err := pool.Select(t.Context(), filter, requirements, "job-1")
	if err != nil {
		t.Fatal(err)
	}
	sticky, err := pool.Select(t.Context(), filter, requirements, "job-1")
	if err != nil || sticky.ID != first.ID {
		t.Fatalf("sticky session = %q, want %q; error = %v", sticky.ID, first.ID, err)
	}
	second, err := pool.Select(t.Context(), filter, requirements, "job-2")
	if err != nil || second.ID == first.ID {
		t.Fatalf("next session = %q, previous = %q; error = %v", second.ID, first.ID, err)
	}
}

func TestSessionPoolFiltersMembershipAndExpiry(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	pool := SessionPool{
		Store: &sessionPoolStoreFake{sessions: []domain.CookieSession{
			{ID: "expired", UserID: 1, Member: true, ExpiresAt: now},
			{ID: "regular", UserID: 1},
			{ID: "member", UserID: 1, Member: true},
		}},
		Now: func() time.Time { return now },
	}

	got, err := pool.Select(t.Context(), domain.SessionFilter{UserID: 1},
		SessionRequirements{Member: true}, "job")
	if err != nil || got.ID != "member" {
		t.Fatalf("member session = %q, error = %v", got.ID, err)
	}
	if _, err := pool.Select(t.Context(), domain.SessionFilter{UserID: 99}, SessionRequirements{}, "other"); !errors.Is(err, ErrNoHealthySession) {
		t.Fatalf("Select error = %v, want ErrNoHealthySession", err)
	}
}

func TestSessionPoolCoolsDownFailedSessionAndRotates(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	pool := SessionPool{
		Store: &sessionPoolStoreFake{sessions: []domain.CookieSession{
			{ID: "a", UserID: 1},
			{ID: "b", UserID: 1},
		}},
		Now:      func() time.Time { return now },
		Cooldown: time.Minute,
	}

	filter := domain.SessionFilter{UserID: 1}
	first, err := pool.Select(t.Context(), filter, SessionRequirements{}, "job")
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.MarkFailure(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	next, err := pool.Select(t.Context(), filter, SessionRequirements{}, "job")
	if err != nil || next.ID == first.ID {
		t.Fatalf("session after failure = %q, failed session = %q, error = %v", next.ID, first.ID, err)
	}
	now = now.Add(time.Minute)
	recovered, err := pool.Select(t.Context(), filter, SessionRequirements{}, "job-2")
	if err != nil || recovered.ID != first.ID {
		t.Fatalf("session after cooldown = %q, want %q; error = %v", recovered.ID, first.ID, err)
	}
}

func TestSessionPoolAvoidsFailedStickySessionAfterCooldown(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	pool := SessionPool{Store: &sessionPoolStoreFake{sessions: []domain.CookieSession{
		{ID: "a", UserID: 1}, {ID: "b", UserID: 1},
	}}, Now: func() time.Time { return now }, Cooldown: time.Minute}
	filter := domain.SessionFilter{UserID: 1}
	first, err := pool.Select(t.Context(), filter, SessionRequirements{}, "job")
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.MarkFailure(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	next, err := pool.Select(t.Context(), filter, SessionRequirements{}, "job")
	if err != nil || next.ID == first.ID {
		t.Fatalf("retry selected session %q after failure %q: %v", next.ID, first.ID, err)
	}
}

func TestSessionPoolDoesNotUseAnotherSiteOrChannel(t *testing.T) {
	pool := SessionPool{Store: &sessionPoolStoreFake{sessions: []domain.CookieSession{
		{ID: "site", UserID: 1, Site: "example.org"},
		{ID: "channel", UserID: 1, ChannelID: "channel-a"},
	}}}
	if _, err := pool.Select(t.Context(), domain.SessionFilter{UserID: 1, Site: "youtube.com"},
		SessionRequirements{}, "job"); !errors.Is(err, ErrNoHealthySession) {
		t.Fatalf("Select error = %v, want ErrNoHealthySession", err)
	}
}
