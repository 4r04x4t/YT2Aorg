package access

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// siteResolver lets a fakeSite answer both kinds of request.
type siteResolver struct{ *fakeSite }

func (r siteResolver) Probe(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
	return r.probe(ctx, url, fetch)
}

func (r siteResolver) Entries(ctx context.Context, url string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	info, err := r.probe(ctx, url, fetch)
	if err != nil {
		return nil, err
	}
	return []ports.Entry{{ID: info.ID, URL: link}}, nil
}

func TestResolverUsesTheSessionsOfItsUser(t *testing.T) {
	sessions := &memorySessions{}
	sessions.add(session("age", func(s *domain.Session) { s.AgeVerified = true }))
	web := &fakeSite{answers: map[string]any{"": domain.ErrAgeRestricted, "age": info("public", 18)}}
	guard := newGuard(sessions, &memoryRules{})
	resolver := guard.Resolver(siteResolver{web}, someone())
	entries, err := resolver.Entries(t.Context(), "https://youtu.be/"+video, domain.FetchOptions{})
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, %v", entries, err)
	}
	if found, err := resolver.Probe(t.Context(), link, domain.FetchOptions{}); err != nil || found.ID != video {
		t.Errorf("probe = %+v, %v", found, err)
	}
	if asked := strings.Join(web.asked, ","); asked != ",age,age" {
		t.Errorf("asked by %q", asked)
	}
	other := guard.Resolver(siteResolver{web}, Visitor{Owner: domain.OwnerOf(8)})
	if _, err := other.Probe(t.Context(), link, domain.FetchOptions{}); !errors.Is(err, domain.ErrSessionNeeded) {
		t.Errorf("another user: %v", err)
	}
}

func TestResolverWithoutAGuard(t *testing.T) {
	inner := siteResolver{&fakeSite{}}
	if got := (*Guard)(nil).Resolver(inner, someone()); got != ports.Resolver(inner) {
		t.Errorf("got %T", got)
	}
}
