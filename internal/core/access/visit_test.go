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

const link = "https://www.youtube.com/watch?v=" + video

// fakeSite answers by who asks: the ID of the session, "" for nobody and "file"
// for a cookies file.
type fakeSite struct {
	answers map[string]any // an error, or the domain.Info of the video
	asked   []string
}

func (s *fakeSite) probe(_ context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
	who := fetch.Session.ID
	if who == "" && fetch.CookiesFile != "" {
		who = "file"
	}
	if who != "" && who != "file" && fetch.CookiesFile != "" {
		return domain.Info{}, errors.New("a session and a cookies file at once")
	}
	s.asked = append(s.asked, who)
	switch answer := s.answers[who].(type) {
	case error:
		return domain.Info{}, answer
	case domain.Info:
		answer.ID, answer.WebpageURL = video, url
		return answer, nil
	}
	return domain.Info{}, fmt.Errorf("unexpected request by %q", who)
}

func info(availability string, age int) domain.Info {
	return domain.Info{Availability: availability, AgeLimit: age, ChannelID: channel}
}

func newGuard(sessions *memorySessions, rules *memoryRules) *Guard {
	return &Guard{Sessions: sessions, Rules: rules, Now: func() time.Time { return when }}
}

func someone() Visitor { return Visitor{Owner: domain.OwnerOf(7)} }

func TestLook(t *testing.T) {
	alike := info("", 18)
	alike.Duration = 600 // the same for everybody
	plain := session("plain", nil)
	age := session("age", func(s *domain.Session) { s.AgeVerified = true })
	age2 := session("age2", func(s *domain.Session) { s.AgeVerified = true; s.UsedAt = when })
	member := session("member", func(s *domain.Session) { s.Member = true; s.Channels = []string{channel} })
	foreign := session("foreign", func(s *domain.Session) { s.AgeVerified, s.Member = true, true; s.Owner = domain.OwnerOf(8) })
	keep := domain.MembersRule{Site: site, Channel: channel, Mode: domain.MembersKeepPrivate}
	publish := domain.MembersRule{Site: site, Channel: channel, Mode: domain.MembersPublish}
	otherKeep := domain.MembersRule{Site: site, Channel: other, Mode: domain.MembersKeepPrivate}
	proof := confirmed(domain.ConfirmChannel, channel)
	bot, refusedAge := fmt.Errorf("yt-dlp: %w", domain.ErrBotCheck), fmt.Errorf("yt-dlp: %w", domain.ErrAgeRestricted)
	refusedMember := fmt.Errorf("yt-dlp: %w", domain.ErrMembersOnly)
	for _, tt := range []struct {
		name     string
		sessions []domain.Session
		rules    []domain.MembersRule
		proofs   []domain.Confirmation
		visitor  *Visitor
		file     bool
		answers  map[string]any
		asked    string // who asked, in order
		action   Action
		err      error
	}{
		{name: "public video", sessions: []domain.Session{plain, age, member}, answers: map[string]any{"": info("public", 0)}, asked: ",", action: Publish},
		{name: "unknown availability", answers: map[string]any{"": info("", 0)}, asked: ",", action: Publish},
		{name: "unlisted with a cookies file", file: true, answers: map[string]any{"file": info("unlisted", 0)}, asked: "file,", action: Publish},
		{name: "unknown with a cookies file", file: true, answers: map[string]any{"file": alike, "": alike}, asked: "file,,", action: Publish},

		{name: "age-restricted, no session", answers: map[string]any{"": refusedAge}, asked: ",", err: domain.ErrSessionNeeded},
		{name: "age-restricted, only another user's session", sessions: []domain.Session{foreign}, answers: map[string]any{"": refusedAge}, asked: ",", err: domain.ErrSessionNeeded},
		{name: "age-restricted, session without the flag", sessions: []domain.Session{plain}, answers: map[string]any{"": refusedAge}, asked: ",", err: domain.ErrSessionNeeded},
		{name: "age-restricted with a session", sessions: []domain.Session{plain, age}, answers: map[string]any{"": refusedAge, "age": info("public", 18)}, asked: ",age,", action: Publish},
		{name: "age limit in the metadata", sessions: []domain.Session{age}, answers: map[string]any{"": info("public", 18), "age": info("public", 18)}, asked: ",age,", action: Publish},
		{name: "age limit in the metadata, no session", answers: map[string]any{"": info("public", 18)}, asked: ",", err: domain.ErrSessionNeeded},
		{name: "the first session is refused, the second helps", sessions: []domain.Session{age, age2}, answers: map[string]any{"": refusedAge, "age": refusedAge, "age2": info("public", 18)}, asked: ",age,age2,", action: Publish},
		{name: "every session is refused", sessions: []domain.Session{age, age2}, answers: map[string]any{"": refusedAge, "age": refusedAge, "age2": refusedAge}, asked: ",age,age2,", err: domain.ErrSessionNeeded},
		{name: "login only", sessions: []domain.Session{plain}, answers: map[string]any{"": domain.ErrLoginRequired, "plain": info("needs_auth", 0)}, asked: ",plain,", action: Publish},
		{name: "login only, no session", answers: map[string]any{"": domain.ErrLoginRequired}, asked: ",", err: domain.ErrLoginRequired},
		{name: "a session that reaches it but is not flagged", sessions: []domain.Session{plain, age}, answers: map[string]any{"": domain.ErrLoginRequired, "plain": info("needs_auth", 18), "age": info("needs_auth", 18)}, asked: ",plain,age,", action: Publish},

		{name: "members only, nothing chosen", sessions: []domain.Session{member}, answers: map[string]any{"": refusedMember}, asked: ",", err: domain.ErrMembersOnly},
		{name: "members only in the metadata, nothing chosen", sessions: []domain.Session{member}, answers: map[string]any{"": info("subscriber_only", 0)}, asked: ",", action: Skip, err: domain.ErrMembersOnly},
		{name: "members only with a cookies file, nothing chosen", file: true, answers: map[string]any{"file": info("subscriber_only", 0)}, asked: "file,", action: Skip, err: domain.ErrMembersOnly},
		{name: "members only, kept", sessions: []domain.Session{plain, member}, rules: []domain.MembersRule{keep}, answers: map[string]any{"": refusedMember, "member": info("subscriber_only", 0)}, asked: ",member,", action: KeepPrivate},
		{name: "members only, kept, no session", sessions: []domain.Session{plain, age}, rules: []domain.MembersRule{keep}, answers: map[string]any{"": refusedMember}, asked: ",", err: domain.ErrSessionNeeded},
		{name: "members only, confirmed", sessions: []domain.Session{member}, rules: []domain.MembersRule{publish}, proofs: []domain.Confirmation{proof}, answers: map[string]any{"": refusedMember, "member": info("subscriber_only", 0)}, asked: ",member,", action: Publish},
		{name: "members only, publish without a confirmation", sessions: []domain.Session{member}, rules: []domain.MembersRule{publish}, answers: map[string]any{"": refusedMember, "member": info("subscriber_only", 0)}, asked: ",member,", action: KeepPrivate},
		{name: "the site refuses, then does not say why", sessions: []domain.Session{member}, rules: []domain.MembersRule{keep}, answers: map[string]any{"": refusedMember, "member": info("", 0)}, asked: ",member,", action: KeepPrivate},
		{name: "found out that it is another channel", sessions: []domain.Session{session("everywhere", func(s *domain.Session) { s.Member = true })}, rules: []domain.MembersRule{otherKeep},
			answers: map[string]any{"": refusedMember, "everywhere": info("subscriber_only", 0)}, asked: ",everywhere,", action: Skip, err: domain.ErrMembersOnly},
		{name: "private, kept", sessions: []domain.Session{member}, rules: []domain.MembersRule{keep}, answers: map[string]any{"": domain.ErrPrivateContent, "member": info("private", 0)}, asked: ",member,", action: KeepPrivate},
		{name: "private, nothing chosen", sessions: []domain.Session{member}, answers: map[string]any{"": domain.ErrPrivateContent}, asked: ",", err: domain.ErrPrivateContent},
		{name: "members only of a watched channel", sessions: []domain.Session{member}, rules: []domain.MembersRule{keep}, visitor: &Visitor{Owner: domain.OwnerOf(7), Source: channel},
			answers: map[string]any{"": refusedMember, "member": info("subscriber_only", 0)}, asked: ",member,", action: KeepPrivate},

		{name: "bot check, no session", answers: map[string]any{"": bot}, asked: ",", err: domain.ErrBotCheck},
		{name: "bot check, then a session", sessions: []domain.Session{plain}, answers: map[string]any{"": bot, "plain": info("public", 0)}, asked: ",plain,", action: Publish},
		{name: "bot check, unknown availability with a session", sessions: []domain.Session{plain}, answers: map[string]any{"": bot, "plain": info("", 0)}, asked: ",plain,", action: Skip, err: domain.ErrBotCheck},
		{name: "bot check twice, although there are more sessions", sessions: []domain.Session{plain, session("plain2", nil)}, answers: map[string]any{"": bot, "plain": bot}, asked: ",plain,", err: domain.ErrBotCheck},
		{name: "bot check with a cookies file", file: true, sessions: []domain.Session{plain}, answers: map[string]any{"file": bot}, asked: "file,", err: domain.ErrBotCheck},
		{name: "bot check in a job that has used its retry", sessions: []domain.Session{plain}, visitor: &Visitor{Owner: domain.OwnerOf(7), BotChecked: true}, answers: map[string]any{"": bot}, asked: ",", err: domain.ErrBotCheck},
		{name: "bot check, then the age", sessions: []domain.Session{plain, age}, answers: map[string]any{"": bot, "plain": refusedAge, "age": info("public", 18)}, asked: ",plain,age,", action: Publish},
		{name: "the session of the last attempt", sessions: []domain.Session{plain, age}, visitor: &Visitor{Owner: domain.OwnerOf(7), Session: "age"}, answers: map[string]any{"age": info("public", 18)}, asked: "age,", action: Publish},
		{name: "the session of the last attempt is gone", sessions: []domain.Session{plain}, visitor: &Visitor{Owner: domain.OwnerOf(7), Session: "age"}, answers: map[string]any{"": info("public", 0)}, asked: ",", action: Publish},
		{name: "nobody asks", sessions: []domain.Session{session("zero", func(s *domain.Session) { s.Owner = domain.OwnerOf(0) })}, visitor: &Visitor{}, answers: map[string]any{"": bot}, asked: ",", err: domain.ErrBotCheck},

		{name: "video is gone", sessions: []domain.Session{plain}, answers: map[string]any{"": domain.ErrUnavailable}, asked: ",", err: domain.ErrUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sessions, rules := &memorySessions{}, &memoryRules{all: domain.MembersRules{Rules: tt.rules, Confirmations: tt.proofs}}
			sessions.add(tt.sessions...)
			visitor := someone()
			if tt.visitor != nil {
				visitor = *tt.visitor
			}
			web := &fakeSite{answers: tt.answers}
			fetch := domain.FetchOptions{Streams: domain.StreamsMux}
			if tt.file {
				fetch.CookiesFile = "/config/cookies.txt"
			}
			got, err := newGuard(sessions, rules).Visit(visitor).Look(t.Context(), link, fetch, web.probe)
			if asked := strings.Join(web.asked, ",") + ","; asked != tt.asked {
				t.Errorf("asked by %q, want %q", asked, tt.asked)
			}
			if !errors.Is(err, tt.err) || (err == nil) != (tt.err == nil) {
				t.Fatalf("err = %v, want %v", err, tt.err)
			}
			if tt.action != "" && got.Decision.Action != tt.action {
				t.Errorf("action = %q, want %q", got.Decision.Action, tt.action)
			}
			if err == nil && (got.Info.ID != video || got.Fetch.Streams != domain.StreamsMux || got.Fetch.Session.ID != strings.TrimSuffix(web.asked[len(web.asked)-1], "file")) {
				t.Errorf("the outcome does not describe the last request: %+v", got)
			}
		})
	}
}

func TestLookWithoutAGuard(t *testing.T) {
	var none *Guard
	web := &fakeSite{answers: map[string]any{"": info("public", 0)}}
	if got, err := none.Visit(someone()).Look(t.Context(), link, domain.FetchOptions{}, web.probe); err != nil || got.Decision.Action != Publish {
		t.Errorf("public: %+v, %v", got.Decision, err)
	}
	web.answers[""] = info("subscriber_only", 0)
	if _, err := none.Visit(someone()).Look(t.Context(), link, domain.FetchOptions{CookiesFile: "x"}, (&fakeSite{answers: map[string]any{"file": info("subscriber_only", 0)}}).probe); !errors.Is(err, domain.ErrMembersOnly) {
		t.Errorf("members only: %v", err)
	}
}

func TestLookFailsClosed(t *testing.T) {
	member := session("member", func(s *domain.Session) { s.Member = true })
	t.Run("choices cannot be read", func(t *testing.T) {
		sessions, rules := &memorySessions{}, &memoryRules{fail: errStore}
		sessions.add(member)
		web := &fakeSite{answers: map[string]any{"": info("subscriber_only", 0)}}
		got, err := newGuard(sessions, rules).Visit(someone()).Look(t.Context(), link, domain.FetchOptions{}, web.probe)
		if !errors.Is(err, errStore) || got.Decision.Action == Publish {
			t.Errorf("got %+v, %v; want the store's error and no permission", got.Decision, err)
		}
	})
	t.Run("sessions cannot be read", func(t *testing.T) {
		sessions := &memorySessions{fail: errStore}
		web := &fakeSite{answers: map[string]any{"": domain.ErrAgeRestricted}}
		_, err := newGuard(sessions, &memoryRules{}).Visit(someone()).Look(t.Context(), link, domain.FetchOptions{}, web.probe)
		if !errors.Is(err, errStore) || errors.Is(err, domain.ErrSessionNeeded) {
			t.Errorf("err = %v, want only the store's error, so that the job is tried again", err)
		}
	})
	t.Run("a public video needs neither", func(t *testing.T) {
		sessions, rules := &memorySessions{fail: errStore}, &memoryRules{fail: errStore}
		web := &fakeSite{answers: map[string]any{"": info("public", 0)}}
		if _, err := newGuard(sessions, rules).Visit(someone()).Look(t.Context(), link, domain.FetchOptions{}, web.probe); err != nil {
			t.Errorf("err = %v", err)
		}
		if sessions.listed != 0 || rules.read != 0 {
			t.Error("the stores were asked about a public video")
		}
	})
}

func TestLookStopsWithTheContext(t *testing.T) {
	sessions := &memorySessions{}
	sessions.add(session("plain", nil))
	ctx, cancel := context.WithCancel(t.Context())
	web := &fakeSite{answers: map[string]any{"": domain.ErrBotCheck}}
	_, err := newGuard(sessions, &memoryRules{}).Visit(someone()).Look(ctx, link, domain.FetchOptions{},
		func(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
			cancel()
			return web.probe(ctx, url, fetch)
		})
	if !errors.Is(err, domain.ErrBotCheck) || len(web.asked) != 1 {
		t.Errorf("err = %v after %d requests", err, len(web.asked))
	}
}

func TestSessionHealthAfterUse(t *testing.T) {
	bot := domain.ErrBotCheck
	explicit := session("s", func(s *domain.Session) { s.Member = true; s.Channels = []string{channel} })
	anywhere := session("s", func(s *domain.Session) { s.Member = true })
	keep := &memoryRules{all: domain.MembersRules{Rules: []domain.MembersRule{{Mode: domain.MembersKeepPrivate}}}}
	watched := Visitor{Owner: domain.OwnerOf(7), Source: channel}
	for _, tt := range []struct {
		name    string
		session domain.Session
		visitor Visitor
		answers map[string]any
		want    domain.SessionHealth
		used    bool
	}{
		{"it worked", session("s", func(s *domain.Session) {
			s.Health = domain.SessionHealth{Problem: domain.SessionRests, Failures: 2, RestUntil: when}
		}),
			someone(), map[string]any{"": bot, "s": info("public", 0)}, domain.SessionHealth{}, true},
		{"first bot check", session("s", nil), someone(), map[string]any{"": bot, "s": bot},
			domain.SessionHealth{Problem: domain.SessionRests, Failures: 1, RestUntil: when.Add(time.Hour)}, false},
		{"third bot check", session("s", func(s *domain.Session) { s.Health.Failures = 2 }), someone(), map[string]any{"": bot, "s": bot},
			domain.SessionHealth{Problem: domain.SessionRests, Failures: 3, RestUntil: when.Add(4 * time.Hour)}, false},
		{"many bot checks", session("s", func(s *domain.Session) { s.Health.Failures = 40 }), someone(), map[string]any{"": bot, "s": bot},
			domain.SessionHealth{Problem: domain.SessionRests, Failures: 41, RestUntil: when.Add(24 * time.Hour)}, false},
		{"the age flag was wrong", session("s", func(s *domain.Session) { s.AgeVerified = true }), someone(),
			map[string]any{"": domain.ErrAgeRestricted, "s": domain.ErrAgeRestricted},
			domain.SessionHealth{Problem: domain.SessionRefused, Failures: 1, RestUntil: when.Add(time.Hour)}, false},
		{"the login has ended", session("s", nil), someone(), map[string]any{"": domain.ErrLoginRequired, "s": domain.ErrLoginRequired},
			domain.SessionHealth{Problem: domain.SessionRefused, Failures: 1, RestUntil: when.Add(time.Hour)}, false},
		{"the membership has ended", explicit, watched, map[string]any{"": domain.ErrMembersOnly, "s": domain.ErrMembersOnly},
			domain.SessionHealth{Problem: domain.SessionRefused, Failures: 1, RestUntil: when.Add(time.Hour)}, false},
		{"nobody promised that it is a member here", anywhere, watched, map[string]any{"": domain.ErrMembersOnly, "s": domain.ErrMembersOnly},
			domain.SessionHealth{}, false},
		{"it was never meant for that", session("s", nil), someone(), map[string]any{"": bot, "s": domain.ErrAgeRestricted}, domain.SessionHealth{}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sessions := &memorySessions{}
			sessions.add(tt.session)
			web := &fakeSite{answers: tt.answers}
			_, _ = newGuard(sessions, keep).Visit(tt.visitor).Look(t.Context(), link, domain.FetchOptions{}, web.probe)
			if got := sessions.health("s"); got != tt.want {
				t.Errorf("health = %+v, want %+v", got, tt.want)
			}
			if used := !sessions.rows[0].UsedAt.IsZero(); used != tt.used {
				t.Errorf("recorded as used: %t, want %t", used, tt.used)
			}
		})
	}
}

// TestWalledSite: once a site asks nameless requests for a proof, the next video
// starts with the session, so that every video does not meet the check again.
func TestWalledSite(t *testing.T) {
	sessions := &memorySessions{}
	sessions.add(session("plain", nil))
	now := when
	guard := newGuard(sessions, &memoryRules{})
	guard.Now = func() time.Time { return now }
	web := &fakeSite{answers: map[string]any{"": domain.ErrBotCheck, "plain": info("public", 0)}}
	look := func(visitor Visitor) string {
		t.Helper()
		web.asked = nil
		_, _ = guard.Visit(visitor).Look(t.Context(), link, domain.FetchOptions{}, web.probe)
		return strings.Join(web.asked, ",")
	}
	if got := look(someone()); got != ",plain" {
		t.Fatalf("first video asked by %q", got)
	}
	if got := look(someone()); got != "plain" {
		t.Errorf("second video asked by %q, want the session at once", got)
	}
	if got := look(Visitor{Owner: domain.OwnerOf(8)}); got != "" {
		t.Errorf("another user's video asked by %q", got)
	}
	now = now.Add(wallTime)
	if got := look(someone()); got != ",plain" {
		t.Errorf("an hour later asked by %q, want a request without a login first", got)
	}
}

func TestVisitRemembersPerLink(t *testing.T) {
	sessions := &memorySessions{}
	sessions.add(session("age", func(s *domain.Session) { s.AgeVerified = true }))
	visit := newGuard(sessions, &memoryRules{}).Visit(someone())
	web := &fakeSite{answers: map[string]any{"": domain.ErrAgeRestricted, "age": info("public", 18)}}
	listed := 0
	_, err := visit.Do(t.Context(), "https://youtu.be/"+video, domain.FetchOptions{}, func(_ context.Context, fetch domain.FetchOptions) error {
		listed++
		if fetch.Session.IsZero() {
			return domain.ErrAgeRestricted
		}
		return nil
	})
	if err != nil || listed != 2 {
		t.Fatalf("listing took %d calls: %v", listed, err)
	}
	visit.Follow("https://youtu.be/"+video, link)
	if _, err := visit.Look(t.Context(), link, domain.FetchOptions{}, web.probe); err != nil || strings.Join(web.asked, ",") != "age" {
		t.Errorf("asked by %q, %v; want only the session that the listing found", web.asked, err)
	}
	if got := visit.Trace(); got != (Trace{Session: "age", Seen: Seen{AgeLimit: 18}}) {
		t.Errorf("trace = %+v", got)
	}
	web.answers[""], web.asked = info("public", 0), nil
	if _, err := visit.Look(t.Context(), link+"0", domain.FetchOptions{}, web.probe); err != nil || strings.Join(web.asked, ",") != "" || len(web.asked) != 1 {
		t.Errorf("another video was asked for by %q; it does not need the account", web.asked)
	}
	if got := (*Visit)(nil).Trace(); got != (Trace{}) {
		t.Errorf("trace without a visit = %+v", got)
	}
}

func TestTraceWithoutARequest(t *testing.T) {
	known := Visitor{Owner: domain.OwnerOf(7), Session: "s1", BotChecked: true, Seen: Seen{Audience: "private", AgeLimit: 18}}
	visit := newGuard(&memorySessions{}, &memoryRules{}).Visit(known)
	if got := visit.Trace(); got != (Trace{Session: "s1", BotChecked: true, Seen: known.Seen}) {
		t.Errorf("a run that asked nobody forgot %+v and left %+v", known, got)
	}
}

func TestTraceAfterABotCheck(t *testing.T) {
	sessions := &memorySessions{}
	sessions.add(session("plain", nil))
	visit := newGuard(sessions, &memoryRules{}).Visit(someone())
	web := &fakeSite{answers: map[string]any{"": domain.ErrBotCheck, "plain": domain.ErrBotCheck}}
	_, _ = visit.Look(t.Context(), link, domain.FetchOptions{}, web.probe)
	if got := visit.Trace(); got != (Trace{BotChecked: true}) {
		t.Errorf("trace = %+v, want only the used retry", got)
	}
}

func TestFailedDownload(t *testing.T) {
	sessions := &memorySessions{}
	sessions.add(session("age", func(s *domain.Session) { s.AgeVerified = true }))
	visit := newGuard(sessions, &memoryRules{}).Visit(someone())
	web := &fakeSite{answers: map[string]any{"": domain.ErrAgeRestricted, "age": info("public", 18)}}
	if _, err := visit.Look(t.Context(), link, domain.FetchOptions{}, web.probe); err != nil {
		t.Fatal(err)
	}
	visit.Failed(t.Context(), link, errStore)
	if got := sessions.health("age"); got != (domain.SessionHealth{}) {
		t.Errorf("another failure changed the health: %+v", got)
	}
	visit.Failed(t.Context(), link, domain.ErrBotCheck)
	if got := sessions.health("age"); got.Problem != domain.SessionRests || visit.Trace().Session != "" {
		t.Errorf("health = %+v, trace = %+v", got, visit.Trace())
	}
	visit.Failed(t.Context(), "https://www.youtube.com/watch?v=unknown0001", domain.ErrBotCheck)
}

func TestSettle(t *testing.T) {
	keep := domain.MembersRule{Site: site, Channel: channel, Mode: domain.MembersKeepPrivate}
	member := session("member", func(s *domain.Session) { s.Member = true })
	for _, tt := range []struct {
		name          string
		rules         []domain.MembersRule
		before, after domain.Info
		action        Action
		err           error
	}{
		{"still public", nil, info("public", 0), info("public", 0), Publish, nil},
		{"closed during the download", nil, info("public", 0), info("subscriber_only", 0), Skip, domain.ErrMembersOnly},
		{"closed during the download, no member session", []domain.MembersRule{keep}, info("public", 0), info("subscriber_only", 0), Wait, domain.ErrSessionNeeded},
		{"the file does not say it any more", []domain.MembersRule{keep}, info("subscriber_only", 0), info("", 0), KeepPrivate, nil},
		{"opened during the download", []domain.MembersRule{keep}, info("subscriber_only", 0), info("public", 0), Publish, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sessions := &memorySessions{}
			sessions.add(member)
			visit := newGuard(sessions, &memoryRules{all: domain.MembersRules{Rules: tt.rules}}).Visit(someone())
			web := &fakeSite{answers: map[string]any{"": tt.before, "member": tt.before}}
			got, err := visit.Look(t.Context(), link, domain.FetchOptions{}, web.probe)
			if err != nil {
				t.Fatal(err)
			}
			tt.after.ID, tt.after.WebpageURL = video, link
			requests := len(web.asked)
			decision, err := visit.Settle(t.Context(), link, got.Fetch, tt.after)
			if decision.Action != tt.action || !errors.Is(err, tt.err) || (err == nil) != (tt.err == nil) {
				t.Errorf("got %q, %v; want %q, %v", decision.Action, err, tt.action, tt.err)
			}
			if len(web.asked) != requests {
				t.Error("the decision after the download asked the site again")
			}
		})
	}
}

func TestBookkeepingProblemsDoNotStopAVideo(t *testing.T) {
	sessions := &memorySessions{}
	sessions.add(session("plain", nil))
	var reported []error
	guard := newGuard(sessions, &memoryRules{})
	guard.OnErr = func(err error) { reported = append(reported, err) }
	_, err := guard.Visit(someone()).Look(t.Context(), link, domain.FetchOptions{},
		func(_ context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
			if fetch.Session.IsZero() {
				return domain.Info{}, domain.ErrBotCheck
			}
			sessions.fail = errStore
			return domain.Info{ID: video, WebpageURL: url, Availability: "public"}, nil
		})
	if err != nil || len(reported) != 1 || !errors.Is(reported[0], errStore) {
		t.Errorf("err = %v, reported %v", err, reported)
	}
}

func TestChangedAt(t *testing.T) {
	at := func(h int) time.Time { return when.Add(time.Duration(h) * time.Hour) }
	sessions, rules := &memorySessions{}, &memoryRules{all: domain.MembersRules{Rules: []domain.MembersRule{
		{Site: site, Channel: channel, Mode: domain.MembersKeepPrivate, ChangedAt: at(-5)},
		{Site: site, Channel: other, Mode: domain.MembersSkip, ChangedAt: at(-1)},
	}}}
	sessions.add(
		session("a", func(s *domain.Session) { s.UpdatedAt = at(-3) }),
		session("b", func(s *domain.Session) { s.Site, s.UpdatedAt = "example.com", at(-2) }),
		session("c", func(s *domain.Session) { s.ExpiresAt, s.UpdatedAt = when, at(-2) }))
	sessions.add(
		session("d", func(s *domain.Session) {
			s.Owner, s.UpdatedAt = domain.OwnerOf(9), at(-9)
			s.Health = domain.SessionHealth{Problem: domain.SessionRefused, RestUntil: at(-1)}
		}),
		session("e", func(s *domain.Session) {
			s.Owner, s.UpdatedAt = domain.OwnerOf(10), at(-4)
			s.Health = domain.SessionHealth{Problem: domain.SessionRefused, RestUntil: at(1)}
		}))
	guard := newGuard(sessions, rules)
	for name, tt := range map[string]struct {
		owner domain.Owner
		want  time.Time
	}{"a new session": {domain.OwnerOf(7), at(-3)}, "only a choice": {domain.OwnerOf(8), at(-5)}, "nobody": {domain.Owner{}, at(-5)},
		"a session has rested": {domain.OwnerOf(9), at(-1)}, "a session rests": {domain.OwnerOf(10), at(-4)}} {
		if got, err := guard.ChangedAt(t.Context(), tt.owner, link); err != nil || !got.Equal(tt.want) {
			t.Errorf("%s: %s, %v; want %s", name, got, err, tt.want)
		}
	}
	if got, err := (*Guard)(nil).ChangedAt(t.Context(), domain.OwnerOf(7), link); err != nil || !got.IsZero() {
		t.Errorf("no guard: %s, %v", got, err)
	}
	sessions.fail = errStore
	if _, err := guard.ChangedAt(t.Context(), domain.OwnerOf(7), link); !errors.Is(err, errStore) {
		t.Errorf("sessions: %v", err)
	}
	rules.fail = errStore
	if _, err := guard.ChangedAt(t.Context(), domain.OwnerOf(7), link); !errors.Is(err, errStore) {
		t.Errorf("choices: %v", err)
	}
}
