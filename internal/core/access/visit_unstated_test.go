package access

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Most sites do not say who may see a video. Then the only sign that it is not
// for everybody is how the site treats a visitor without a login.

// unstatedCase is one video of a site that does not say who may see it.
type unstatedCase struct {
	name     string
	sessions []domain.Session
	rules    []domain.MembersRule
	proofs   []domain.Confirmation
	visitor  *Visitor
	file     bool
	walled   bool
	answers  map[string]any
	asked    string
	action   Action
	err      error
	seen     Seen
	again    string // the session that the next attempt begins with
}

// check compares what the visit has found out and what it leaves for the next
// attempt.
func (tt unstatedCase) check(t *testing.T, visit *Visit, got Outcome, err error) {
	t.Helper()
	if !errors.Is(err, tt.err) || (err == nil) != (tt.err == nil) || tt.action != "" && got.Decision.Action != tt.action {
		t.Fatalf("got %q, %v; want %q, %v", got.Decision.Action, err, tt.action, tt.err)
	}
	if tt.file && (errors.Is(err, domain.ErrBotCheck) || err == nil && got.Fetch.CookiesFile == "") {
		t.Errorf("the configured cookies were given up, or the site is paused for them: %v, %+v", err, got.Fetch)
	}
	if trace := visit.Trace(); trace.Seen != tt.seen || trace.Session != tt.again {
		t.Errorf("the next attempt begins with %+v, want session %q and %+v", trace, tt.again, tt.seen)
	}
	if err == nil && got.Fetch.Session.ID != tt.again {
		t.Errorf("the download uses session %q, want %q", got.Fetch.Session.ID, tt.again)
	}
}

func (tt unstatedCase) run(t *testing.T) {
	t.Helper()
	sessions, rules := &memorySessions{}, &memoryRules{all: domain.MembersRules{Rules: tt.rules, Confirmations: tt.proofs}}
	sessions.add(tt.sessions...)
	guard, visitor := newGuard(sessions, rules), someone()
	if tt.visitor != nil {
		visitor = *tt.visitor
	}
	if tt.walled {
		guard.setWalled(visitor.Owner, site)
	}
	web, fetch := &fakeSite{answers: tt.answers}, domain.FetchOptions{}
	if tt.file {
		fetch.CookiesFile = "/config/cookies.txt"
	}
	visit := guard.Visit(visitor)
	got, err := visit.Look(t.Context(), link, fetch, web.probe)
	if asked := strings.Join(web.asked, ",") + ","; asked != tt.asked {
		t.Errorf("asked by %q, want %q", asked, tt.asked)
	}
	tt.check(t, visit, got, err)
}

func TestLookWhereTheSiteDoesNotSay(t *testing.T) {
	plain := session("plain", nil)
	member := session("member", func(s *domain.Session) { s.Member = true })
	age := session("age", func(s *domain.Session) { s.AgeVerified = true })
	keep := []domain.MembersRule{{Mode: domain.MembersKeepPrivate}}
	publish := []domain.MembersRule{{Site: site, Channel: channel, Mode: domain.MembersPublish}}
	proof := []domain.Confirmation{confirmed(domain.ConfirmChannel, channel)}
	silent := info("", 0)
	silent.Duration = 600
	short, long := silent, silent
	short.Duration, long.Duration = 60, 3600
	broken := errors.New("connection reset")
	resume := func(id string, seen Seen) *Visitor {
		return &Visitor{Owner: domain.OwnerOf(7), Session: id, Seen: seen}
	}
	for _, tt := range []unstatedCase{
		// The first request is refused, then a login works.
		{name: "login wall", sessions: []domain.Session{plain}, answers: map[string]any{"": domain.ErrLoginRequired, "plain": silent},
			asked: ",plain,", action: Publish, again: "plain"},
		{name: "certain accounts only", sessions: []domain.Session{plain, member}, answers: map[string]any{"": domain.ErrAccountsOnly},
			asked: ",", err: domain.ErrMembersOnly, seen: Seen{Audience: "subscriber_only"}},
		{name: "certain accounts only, kept", sessions: []domain.Session{plain, member}, rules: keep, answers: map[string]any{"": domain.ErrAccountsOnly, "member": silent},
			asked: ",member,", action: KeepPrivate, seen: Seen{Audience: "subscriber_only"}, again: "member"},
		{name: "age check", sessions: []domain.Session{age}, answers: map[string]any{"": domain.ErrAgeRestricted, "age": silent},
			asked: ",age,", action: Publish, seen: Seen{AgeLimit: 18}, again: "age"},

		// The first request has a login already.
		{name: "wall, open to everybody", walled: true, sessions: []domain.Session{plain}, answers: map[string]any{"plain": silent, "": silent},
			asked: "plain,,", action: Publish},
		{name: "wall, members only", walled: true, sessions: []domain.Session{plain}, answers: map[string]any{"plain": silent, "": domain.ErrMembersOnly},
			asked: "plain,,", action: Skip, err: domain.ErrMembersOnly, seen: Seen{Audience: "subscriber_only"}},
		{name: "wall, private, kept", walled: true, sessions: []domain.Session{member}, rules: keep, answers: map[string]any{"member": silent, "": domain.ErrPrivateContent},
			asked: "member,,", action: KeepPrivate, seen: Seen{Audience: "private"}, again: "member"},
		{name: "wall, gone for others", walled: true, sessions: []domain.Session{member}, answers: map[string]any{"member": silent, "": domain.ErrUnavailable},
			asked: "member,,", action: Skip, err: domain.ErrPrivateContent, seen: Seen{Audience: "private"}},
		{name: "wall, others get a preview", walled: true, sessions: []domain.Session{plain}, answers: map[string]any{"plain": long, "": short},
			asked: "plain,,", action: Skip, err: domain.ErrMembersOnly, seen: Seen{Audience: "subscriber_only"}},
		{name: "wall, login only", walled: true, sessions: []domain.Session{plain}, answers: map[string]any{"plain": silent, "": domain.ErrLoginRequired},
			asked: "plain,,", action: Publish, again: "plain"},
		{name: "wall, age check with another account", walled: true, sessions: []domain.Session{plain, age}, answers: map[string]any{"plain": silent, "": domain.ErrAgeRestricted, "age": silent},
			asked: "plain,,age,", action: Publish, seen: Seen{AgeLimit: 18}, again: "age"},
		{name: "wall, no clear answer", walled: true, sessions: []domain.Session{plain}, answers: map[string]any{"plain": silent, "": broken},
			asked: "plain,,", action: Skip, err: domain.ErrAccessUnclear},
		{name: "wall, no clear answer, kept", walled: true, sessions: []domain.Session{plain}, rules: keep, answers: map[string]any{"plain": silent, "": broken},
			asked: "plain,,", action: KeepPrivate, again: "plain"},
		{name: "wall, no clear answer, confirmed", walled: true, sessions: []domain.Session{plain}, rules: publish, proofs: proof, answers: map[string]any{"plain": silent, "": broken},
			asked: "plain,,", action: Publish, again: "plain"},
		{name: "wall, still a bot check", walled: true, sessions: []domain.Session{plain}, answers: map[string]any{"plain": silent, "": domain.ErrBotCheck},
			asked: "plain,,", action: Skip, err: domain.ErrBotCheck},
		{name: "wall, but the site says who may see it", walled: true, sessions: []domain.Session{plain}, answers: map[string]any{"plain": info("public", 0)},
			asked: "plain,", action: Publish, again: "plain"},

		// A bot check has just been answered: the site is not asked again at once.
		{name: "bot check, kept", sessions: []domain.Session{plain}, rules: keep, answers: map[string]any{"": domain.ErrBotCheck, "plain": silent},
			asked: ",plain,", action: KeepPrivate, again: "plain"},

		// A later attempt of a job.
		{name: "retry of a members-only video", sessions: []domain.Session{member}, rules: keep, visitor: resume("member", Seen{Audience: "subscriber_only"}),
			answers: map[string]any{"member": silent}, asked: "member,", action: KeepPrivate, seen: Seen{Audience: "subscriber_only"}, again: "member"},
		{name: "retry of a private video, nothing chosen any more", sessions: []domain.Session{member}, visitor: resume("member", Seen{Audience: "private"}),
			answers: map[string]any{"member": silent}, asked: "member,", action: Skip, err: domain.ErrPrivateContent, seen: Seen{Audience: "private"}},
		{name: "retry, the session is gone, and others see something", rules: keep, visitor: resume("member", Seen{Audience: "subscriber_only"}),
			answers: map[string]any{"": silent}, asked: ",", err: domain.ErrSessionNeeded, seen: Seen{Audience: "subscriber_only"}},
		{name: "retry, it was made public", sessions: []domain.Session{member}, rules: keep, visitor: resume("member", Seen{Audience: "subscriber_only"}),
			answers: map[string]any{"member": info("public", 0)}, asked: "member,", action: Publish, again: "member"},
		{name: "retry, needs_auth opens nothing", sessions: []domain.Session{member}, rules: keep, visitor: resume("member", Seen{Audience: "subscriber_only"}),
			answers: map[string]any{"member": info("needs_auth", 0)}, asked: "member,", action: KeepPrivate, seen: Seen{Audience: "subscriber_only"}, again: "member"},
		{name: "retry of a job of an earlier version", sessions: []domain.Session{member}, rules: keep, visitor: resume("member", Seen{}),
			answers: map[string]any{"member": silent, "": domain.ErrMembersOnly}, asked: "member,,", action: KeepPrivate, seen: Seen{Audience: "subscriber_only"}, again: "member"},
		{name: "retry, the age check is gone", visitor: resume("age", Seen{AgeLimit: 18}),
			answers: map[string]any{"": silent}, asked: ",", action: Publish},
		{name: "a stored word that nobody knows", visitor: resume("", Seen{Audience: "patrons"}),
			answers: map[string]any{"": silent}, asked: ",", action: Skip, err: domain.ErrPrivateContent, seen: Seen{Audience: "private"}},

		// A cookies file from config.yaml is there from the first request on.
		{name: "cookies file, open to everybody", file: true, answers: map[string]any{"file": silent, "": silent}, asked: "file,,", action: Publish},
		{name: "cookies file, members only", file: true, answers: map[string]any{"file": silent, "": domain.ErrMembersOnly},
			asked: "file,,", action: Skip, err: domain.ErrMembersOnly, seen: Seen{Audience: "subscriber_only"}},
		{name: "cookies file, login only", file: true, answers: map[string]any{"file": silent, "": domain.ErrLoginRequired}, asked: "file,,", action: Publish},
		{name: "cookies file, others meet a bot check", file: true, answers: map[string]any{"file": silent, "": domain.ErrBotCheck},
			asked: "file,,", action: Skip, err: domain.ErrAccessUnclear},
		{name: "cookies file, others meet a bot check, kept", file: true, rules: keep, answers: map[string]any{"file": silent, "": domain.ErrBotCheck},
			asked: "file,,", action: KeepPrivate},
	} {
		t.Run(tt.name, func(t *testing.T) { tt.run(t) })
	}
}

// TestTwitchRecordingForSubscribers: yt-dlp states no availability for Twitch.
func TestTwitchRecordingForSubscribers(t *testing.T) {
	const vod = "https://www.twitch.tv/videos/1234567890"
	login := session("t", func(s *domain.Session) { s.Site = "twitch.tv" })
	subscriber := session("sub", func(s *domain.Session) { s.Site, s.Member, s.Channels = "twitch.tv", true, []string{"chan"} })
	probe := func(_ context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
		if fetch.Session.IsZero() {
			return domain.Info{}, fmt.Errorf("yt-dlp: %w", domain.ErrMembersOnly)
		}
		return domain.Info{ID: "v1", WebpageURL: url, UploaderID: "chan"}, nil
	}
	for _, tt := range []struct {
		name    string
		session domain.Session
		rules   []domain.MembersRule
		action  Action
		err     error
	}{
		{"nothing chosen", login, nil, "", domain.ErrMembersOnly},
		{"nothing chosen, member", subscriber, nil, "", domain.ErrMembersOnly},
		{"kept", subscriber, []domain.MembersRule{{Site: "twitch.tv", Channel: "chan", Mode: domain.MembersKeepPrivate}}, KeepPrivate, nil},
		{"another channel is kept", session("sub", func(s *domain.Session) { s.Site, s.Member = "twitch.tv", true }),
			[]domain.MembersRule{{Site: "twitch.tv", Channel: "other", Mode: domain.MembersKeepPrivate}}, Skip, domain.ErrMembersOnly},
	} {
		sessions := &memorySessions{}
		sessions.add(tt.session)
		got, err := newGuard(sessions, &memoryRules{all: domain.MembersRules{Rules: tt.rules}}).Visit(someone()).
			Look(t.Context(), vod, domain.FetchOptions{}, probe)
		if got.Decision.Action != tt.action || !errors.Is(err, tt.err) || (err == nil) != (tt.err == nil) {
			t.Errorf("%s: %q, %v; want %q, %v", tt.name, got.Decision.Action, err, tt.action, tt.err)
		}
	}
}

// TestStreamClosedWhileItIsRecorded: every look asks again, also when the login
// goes on working.
func TestStreamClosedWhileItIsRecorded(t *testing.T) {
	for name, file := range map[string]bool{"session": false, "cookies file": true} {
		sessions := &memorySessions{}
		sessions.add(session("plain", nil))
		guard := newGuard(sessions, &memoryRules{})
		web := &fakeSite{answers: map[string]any{"": domain.ErrLoginRequired, "plain": info("", 0), "file": info("", 0)}}
		visit, fetch := guard.Visit(someone()), domain.FetchOptions{}
		if file {
			fetch.CookiesFile = "x"
		}
		first, err := visit.Look(t.Context(), link, fetch, web.probe)
		if err != nil || first.Decision.Action != Publish {
			t.Fatalf("%s: %+v, %v", name, first.Decision, err)
		}
		web.answers[""] = domain.ErrMembersOnly
		if second, err := visit.Look(t.Context(), link, first.Fetch, web.probe); !errors.Is(err, domain.ErrMembersOnly) {
			t.Errorf("%s: closed for others, and still %+v, %v", name, second.Decision, err)
		}
	}
}

func TestCompareStopsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	_, err := newGuard(&memorySessions{}, &memoryRules{}).Visit(someone()).Look(ctx, link, domain.FetchOptions{CookiesFile: "x"},
		func(_ context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
			if fetch.CookiesFile == "" {
				cancel()
				return domain.Info{}, errors.New("killed")
			}
			return domain.Info{ID: video, WebpageURL: url}, nil
		})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

// TestRestingSession: a job waits for a login that only rests, instead of asking
// its user for one that exists.
func TestRestingSession(t *testing.T) {
	rests := func(id, problem string, until time.Time) domain.Session {
		return session(id, func(s *domain.Session) {
			s.AgeVerified, s.Health = true, domain.SessionHealth{Problem: problem, Failures: 1, RestUntil: until}
		})
	}
	in := func(d time.Duration) time.Time { return when.Add(d) }
	for _, tt := range []struct {
		name     string
		sessions []domain.Session
		answer   any
		until    time.Time
		kind     string
	}{
		{"after a bot check", []domain.Session{rests("a", domain.SessionRests, in(time.Hour))}, nil, in(time.Hour), "rests"},
		{"after a refusal for another video", []domain.Session{rests("a", domain.SessionRefused, in(2*time.Hour))}, nil, in(2 * time.Hour), "rests"},
		{"the first of several", []domain.Session{rests("a", domain.SessionRests, in(3*time.Hour)), rests("b", domain.SessionRests, in(time.Hour))}, nil, in(time.Hour), "rests"},
		{"logged out", []domain.Session{rests("a", domain.SessionLoggedOut, time.Time{})}, nil, time.Time{}, "age"},
		{"it ends before it has rested", []domain.Session{session("a", func(s *domain.Session) {
			s.AgeVerified, s.ExpiresAt = true, in(time.Hour)
			s.Health = domain.SessionHealth{Problem: domain.SessionRests, RestUntil: in(2 * time.Hour)}
		})}, nil, time.Time{}, "age"},
		{"it does not fit", []domain.Session{session("a", func(s *domain.Session) {
			s.Health = domain.SessionHealth{Problem: domain.SessionRests, RestUntil: in(time.Hour)}
		})}, nil, time.Time{}, "age"},
		{"this very video is what it was refused for", []domain.Session{session("a", func(s *domain.Session) { s.AgeVerified = true })},
			domain.ErrAgeRestricted, time.Time{}, "age"},
	} {
		sessions := &memorySessions{}
		sessions.add(tt.sessions...)
		web := &fakeSite{answers: map[string]any{"": domain.ErrAgeRestricted, "a": tt.answer}}
		_, err := newGuard(sessions, &memoryRules{}).Visit(someone()).Look(t.Context(), link, domain.FetchOptions{}, web.probe)
		var needed *domain.SessionNeededError
		if !errors.As(err, &needed) || !needed.RestsUntil.Equal(tt.until) || needed.Kind() != tt.kind || (needed.Login != "") != !tt.until.IsZero() {
			t.Errorf("%s: %v; want kind %s until %s", tt.name, err, tt.kind, tt.until)
		}
	}
}

// TestSessionThatCannotBeOpened: the secret key of the server was replaced. Such
// a session is like one that does not fit.
func TestSessionThatCannotBeOpened(t *testing.T) {
	old := session("old", func(s *domain.Session) { s.AgeVerified = true })
	newer := session("newer", func(s *domain.Session) { s.AgeVerified, s.UsedAt = true, when })
	locked := fmt.Errorf("open login session: %w", ErrSecretKey)
	many := []domain.Session{newer}
	answers := map[string]any{"": domain.ErrAgeRestricted, "newer": info("public", 18)}
	for i := range maxSessions {
		id := fmt.Sprintf("old%d", i)
		many = append(many, session(id, func(s *domain.Session) { s.AgeVerified = true }))
		answers[id] = locked
	}
	for _, tt := range []struct {
		name     string
		sessions []domain.Session
		visitor  Visitor
		answers  map[string]any
		asked    string
		err      error
		kind     string
	}{
		{"another one works", []domain.Session{old, newer}, someone(), map[string]any{"": domain.ErrAgeRestricted, "old": locked, "newer": info("public", 18)}, ",old,newer,", nil, ""},
		{"one works after many", many, someone(), answers, ",old0,old1,old2,newer,", nil, ""},
		{"none works", []domain.Session{old}, someone(), map[string]any{"": domain.ErrAgeRestricted, "old": locked}, ",old,", domain.ErrSessionNeeded, "unreadable"},
		{"bot check", []domain.Session{old}, someone(), map[string]any{"": domain.ErrBotCheck, "old": locked}, ",old,", domain.ErrBotCheck, ""},
		{"bot check, another one works", []domain.Session{old, newer}, someone(), map[string]any{"": domain.ErrBotCheck, "old": locked, "newer": info("public", 0)}, ",old,newer,", nil, ""},
		{"it was only the first choice", []domain.Session{old}, Visitor{Owner: domain.OwnerOf(7), Session: "old"}, map[string]any{"": info("public", 0), "old": locked}, "old,,", nil, ""},
	} {
		sessions := &memorySessions{}
		sessions.add(tt.sessions...)
		web := &fakeSite{answers: tt.answers}
		visit := newGuard(sessions, &memoryRules{}).Visit(tt.visitor)
		_, err := visit.Look(t.Context(), link, domain.FetchOptions{}, web.probe)
		if asked := strings.Join(web.asked, ",") + ","; asked != tt.asked || !errors.Is(err, tt.err) || (err == nil) != (tt.err == nil) {
			t.Errorf("%s: asked by %q, %v; want %q, %v", tt.name, asked, err, tt.asked, tt.err)
		}
		var needed *domain.SessionNeededError
		if errors.As(err, &needed) && needed.Kind() != tt.kind {
			t.Errorf("%s: kind %q, want %q", tt.name, needed.Kind(), tt.kind)
		}
		if tt.name == "bot check" && visit.Trace().BotChecked {
			t.Error("the bot check was not answered, but the job may not answer another one")
		}
		if got := sessions.health("old"); got.Problem != "" && got.Problem != "no such session" {
			t.Errorf("%s: noted %+v; the key may come back", tt.name, got)
		}
	}
}
