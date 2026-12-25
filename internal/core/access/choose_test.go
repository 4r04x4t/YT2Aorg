package access

import (
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func session(id string, change func(*domain.Session)) domain.Session {
	s := domain.Session{ID: id, Name: id, Owner: domain.OwnerOf(7), Site: site}
	if change != nil {
		change(&s)
	}
	return s
}

func TestChoose(t *testing.T) {
	plain := session("plain", nil)
	age := session("age", func(s *domain.Session) { s.AgeVerified = true })
	member := session("member", func(s *domain.Session) { s.Member = true; s.Channels = []string{channel} })
	everywhere := session("everywhere", func(s *domain.Session) { s.Member = true })
	all := session("all", func(s *domain.Session) { s.Member, s.AgeVerified = true, true })
	with := func(s domain.Session, change func(*domain.Session)) domain.Session { change(&s); return s }
	for _, tt := range []struct {
		name     string
		sessions []domain.Session
		need     domain.SessionNeed
		wish     string
		avoid    []string
		want     string
	}{
		{name: "none"},
		{name: "any login", sessions: []domain.Session{plain}, want: "plain"},
		{name: "the least valuable account first", sessions: []domain.Session{all, member, age, plain}, need: domain.SessionNeed{Channel: channel}, want: "plain"},
		{name: "age", sessions: []domain.Session{plain, member, age}, need: domain.SessionNeed{AgeVerified: true}, want: "age"},
		{name: "age without a fitting one", sessions: []domain.Session{plain, member}, need: domain.SessionNeed{AgeVerified: true}},
		{name: "member", sessions: []domain.Session{plain, age, member}, need: domain.SessionNeed{Member: true, Channel: channel}, want: "member"},
		{name: "member of another channel", sessions: []domain.Session{member}, need: domain.SessionNeed{Member: true, Channel: other}},
		{name: "member of every channel", sessions: []domain.Session{everywhere}, need: domain.SessionNeed{Member: true, Channel: other}, want: "everywhere"},
		{name: "channel still unknown", sessions: []domain.Session{member}, need: domain.SessionNeed{Member: true}, want: "member"},
		{name: "a session for one channel is not used elsewhere", sessions: []domain.Session{member}, need: domain.SessionNeed{Channel: other}},
		{name: "nor when nobody knows where", sessions: []domain.Session{member}},
		{name: "age and member", sessions: []domain.Session{age, member, all}, need: domain.SessionNeed{Member: true, AgeVerified: true, Channel: channel}, want: "all"},
		{name: "expired", sessions: []domain.Session{with(plain, func(s *domain.Session) { s.ExpiresAt = when })}},
		{name: "not yet expired", sessions: []domain.Session{with(plain, func(s *domain.Session) { s.ExpiresAt = when.Add(time.Second) })}, want: "plain"},
		{name: "resting", sessions: []domain.Session{with(plain, func(s *domain.Session) {
			s.Health = domain.SessionHealth{Problem: domain.SessionRests, RestUntil: when.Add(time.Minute)}
		})}},
		{name: "rested", sessions: []domain.Session{with(plain, func(s *domain.Session) {
			s.Health = domain.SessionHealth{Problem: domain.SessionRests, RestUntil: when}
		})}, want: "plain"},
		{name: "logged out", sessions: []domain.Session{with(plain, func(s *domain.Session) { s.Health.Problem = domain.SessionLoggedOut })}},
		{name: "meant for a proxy", sessions: []domain.Session{with(plain, func(s *domain.Session) { s.Health.Problem = domain.SessionPinned })}},
		{name: "another user's", sessions: []domain.Session{with(plain, func(s *domain.Session) { s.Owner = domain.OwnerOf(8) })}},
		{name: "the administrator's", sessions: []domain.Session{with(plain, func(s *domain.Session) { s.Owner = domain.OwnerOf(0) })}},
		{name: "nobody's", sessions: []domain.Session{with(plain, func(s *domain.Session) { s.Owner = domain.Owner{} })}},
		{name: "another site", sessions: []domain.Session{with(plain, func(s *domain.Session) { s.Site = "example.com" })}},
		{name: "the one that worked before", sessions: []domain.Session{plain, all}, wish: "all", need: domain.SessionNeed{Channel: channel}, want: "all"},
		{name: "but only while it fits", sessions: []domain.Session{plain, age}, wish: "plain", need: domain.SessionNeed{AgeVerified: true}, want: "age"},
		{name: "already tried", sessions: []domain.Session{plain}, avoid: []string{"plain"}},
		{name: "the longest unused", sessions: []domain.Session{
			with(plain, func(s *domain.Session) { s.UsedAt = when }), session("older", func(s *domain.Session) { s.UsedAt = when.Add(-time.Hour) }),
		}, want: "older"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := strings.Clone(tt.wish)
			got, ok := Choose(tt.sessions, Wish{Owner: domain.OwnerOf(7), Site: site, Need: tt.need, Prefer: before, Avoid: tt.avoid}, when)
			if ok != (tt.want != "") || got.ID != tt.want {
				t.Errorf("got %q, want %q", got.ID, tt.want)
			}
		})
	}
}

func TestChooseForNobody(t *testing.T) {
	sessions := []domain.Session{session("a", func(s *domain.Session) { s.Owner = domain.Owner{} })}
	if got, ok := Choose(sessions, Wish{Site: site}, when); ok {
		t.Errorf("nobody got session %q", got.ID)
	}
}

func TestUseOf(t *testing.T) {
	member := session("m", func(s *domain.Session) { s.Member, s.AgeVerified, s.Channels = true, true, []string{channel} })
	for _, tt := range []struct {
		name    string
		channel string
		want    Use
	}{
		{"its channel", channel, Use{Login: true, AgeVerified: true, Member: true}},
		{"another channel", other, Use{Login: true, AgeVerified: true}},
		{"unknown channel", "", Use{Login: true, AgeVerified: true}},
	} {
		if got := useOf(member, tt.channel); got != tt.want {
			t.Errorf("%s: got %+v, want %+v", tt.name, got, tt.want)
		}
	}
}
