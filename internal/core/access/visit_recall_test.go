package access

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// TestRecall: a video that an earlier attempt has downloaded needs no login and no
// request. For whom it was, and what is wanted now, still decide.
func TestRecall(t *testing.T) {
	keep := domain.MembersRule{Site: site, Channel: channel, Mode: domain.MembersKeepPrivate}
	publish := domain.MembersRule{Site: site, Channel: channel, Mode: domain.MembersPublish}
	member := session("member", func(s *domain.Session) { s.Member = true })
	for _, tt := range []struct {
		name         string
		availability string
		age          int
		seen         string
		rules        domain.MembersRules
		action       Action
		login        bool
		err          error
	}{
		{name: "public", availability: "public", action: Publish},
		{name: "nothing stated", action: Publish},
		{name: "age-restricted", availability: "public", age: 18, action: Publish},
		{name: "any account", availability: "needs_auth", action: Publish},
		{name: "members, nothing chosen", availability: "subscriber_only", action: Skip, err: domain.ErrMembersOnly},
		{name: "members, kept", availability: "subscriber_only", rules: domain.MembersRules{Rules: []domain.MembersRule{keep}}, action: KeepPrivate, login: true},
		{name: "members, confirmed", availability: "subscriber_only", rules: domain.MembersRules{
			Rules: []domain.MembersRule{publish}, Confirmations: []domain.Confirmation{confirmed(domain.ConfirmChannel, channel)},
		}, action: Publish, login: true},
		{name: "members, not confirmed", availability: "subscriber_only", rules: domain.MembersRules{Rules: []domain.MembersRule{publish}}, action: KeepPrivate, login: true},
		{name: "refused before", seen: "subscriber_only", action: Skip, err: domain.ErrMembersOnly},
		{name: "refused before, open since", availability: "public", seen: "subscriber_only", action: Publish},
	} {
		sessions := &memorySessions{}
		sessions.add(member)
		visitor := someone()
		visitor.Session, visitor.Seen.Audience = member.ID, tt.seen
		visit := newGuard(sessions, &memoryRules{all: tt.rules}).Visit(visitor)
		captured := info(tt.availability, tt.age)
		got, err := visit.Recall(t.Context(), link, domain.FetchOptions{}, captured)
		if got.Decision.Action != tt.action || !errors.Is(err, tt.err) || (err == nil) != (tt.err == nil) {
			t.Errorf("%s: %q, %v; want %q, %v", tt.name, got.Decision.Action, err, tt.action, tt.err)
		}
		if used := got.Fetch.Session == member.Ref(); err == nil && used != tt.login {
			t.Errorf("%s: login %v, want %v", tt.name, used, tt.login)
		}
		if again, err := visit.Settle(t.Context(), link, got.Fetch, captured); again.Action != tt.action && err == nil {
			t.Errorf("%s: before the upload %q, %v", tt.name, again.Action, err)
		}
	}
}

// TestUnusedLoginIsNotToBlame: for some content no login is ever used. Its refusal ends
// the visit, and the login does not rest.
func TestUnusedLoginIsNotToBlame(t *testing.T) {
	member := session("member", func(s *domain.Session) { s.Member, s.Channels = true, []string{channel} })
	keep := domain.MembersRule{Site: site, Channel: channel, Mode: domain.MembersKeepPrivate}
	sessions, asked := &memorySessions{}, 0
	sessions.add(member)
	visitor := someone()
	visitor.Source = channel
	visit := newGuard(sessions, &memoryRules{all: domain.MembersRules{Rules: []domain.MembersRule{keep}}}).Visit(visitor)
	_, err := visit.Look(t.Context(), link, domain.FetchOptions{}, func(_ context.Context, _ string, fetch domain.FetchOptions) (domain.Info, error) {
		asked++
		if fetch.Session.IsZero() {
			return domain.Info{}, domain.ErrMembersOnly
		}
		return domain.Info{}, fmt.Errorf("%w: %w", domain.ErrLoginUnused, domain.ErrMembersOnly)
	})
	if !errors.Is(err, domain.ErrMembersOnly) || errors.Is(err, domain.ErrSessionNeeded) || asked != 2 {
		t.Errorf("%v after %d requests", err, asked)
	}
	if health := sessions.health(member.ID); health != (domain.SessionHealth{}) || visit.Trace().Session != "" {
		t.Errorf("health %+v, session %q for the next attempt", health, visit.Trace().Session)
	}
}
