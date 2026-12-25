package access

import (
	"errors"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestForesee(t *testing.T) {
	keep := []domain.MembersRule{{Site: site, Channel: channel, Mode: domain.MembersKeepPrivate}}
	publish := []domain.MembersRule{{Site: site, Channel: channel, Mode: domain.MembersPublish}}
	proof := []domain.Confirmation{confirmed(domain.ConfirmChannel, channel)}
	age := session("age", func(s *domain.Session) { s.AgeVerified = true })
	member := session("member", func(s *domain.Session) { s.Member = true; s.Channels = []string{channel} })
	for _, tt := range []struct {
		name     string
		info     domain.Info
		refusal  error
		sessions []domain.Session
		rules    []domain.MembersRule
		proofs   []domain.Confirmation
		file     bool
		want     string
	}{
		{name: "public", info: info("public", 0)},
		{name: "unlisted", info: info("unlisted", 0)},
		{name: "unknown", info: info("", 0)},
		{name: "another problem", refusal: domain.ErrUnavailable},
		{name: "age, no session", refusal: domain.ErrAgeRestricted, want: "session_age"},
		{name: "age, session", refusal: domain.ErrAgeRestricted, sessions: []domain.Session{age}},
		{name: "age, only another kind of session", info: info("public", 18), sessions: []domain.Session{member}, want: "session_age"},
		{name: "age, cookies file", info: info("public", 18), file: true},
		{name: "age, refused with the cookies file", refusal: domain.ErrAgeRestricted, file: true, want: "session_age"},
		{name: "login", refusal: domain.ErrLoginRequired, want: "session_login"},
		{name: "what the resolver reports", refusal: &domain.SessionNeededError{Cause: domain.ErrAgeRestricted}, want: "session_age"},
		{name: "members, nothing chosen", refusal: domain.ErrMembersOnly, sessions: []domain.Session{member}, want: "skip"},
		{name: "members, kept", info: info("subscriber_only", 0), sessions: []domain.Session{member}, rules: keep, want: "keep"},
		{name: "members, kept, no session", refusal: domain.ErrMembersOnly, rules: keep, want: "session_member"},
		{name: "members, confirmed", info: info("subscriber_only", 0), sessions: []domain.Session{member}, rules: publish, proofs: proof},
		{name: "members, confirmation missing", info: info("subscriber_only", 0), sessions: []domain.Session{member}, rules: publish, want: "keep"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sessions := &memorySessions{}
			sessions.add(tt.sessions...)
			var fetch domain.FetchOptions
			if tt.file {
				fetch.CookiesFile = "x"
			}
			guard := newGuard(sessions, &memoryRules{all: domain.MembersRules{Rules: tt.rules, Confirmations: tt.proofs}})
			got, err := guard.Foresee(t.Context(), someone(), link, fetch, tt.info, tt.refusal)
			if err != nil || got != tt.want {
				t.Errorf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
	broken := newGuard(&memorySessions{fail: errStore}, &memoryRules{})
	if _, err := broken.Foresee(t.Context(), someone(), link, domain.FetchOptions{}, domain.Info{}, domain.ErrAgeRestricted); !errors.Is(err, errStore) {
		t.Errorf("sessions cannot be read: %v", err)
	}
	broken = newGuard(&memorySessions{}, &memoryRules{fail: errStore})
	if _, err := broken.Foresee(t.Context(), someone(), link, domain.FetchOptions{}, info("private", 0), nil); !errors.Is(err, errStore) {
		t.Errorf("choices cannot be read: %v", err)
	}
	if got, err := (*Guard)(nil).Foresee(t.Context(), someone(), link, domain.FetchOptions{}, info("private", 0), nil); err != nil || got != NoteSkip {
		t.Errorf("without a guard: %q, %v", got, err)
	}
}
