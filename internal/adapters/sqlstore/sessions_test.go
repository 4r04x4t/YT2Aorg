package sqlstore

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func sealed(name string, change func(*domain.SealedSession)) domain.SealedSession {
	s := domain.SealedSession{Secret: "v1:secret-" + name, Import: "import-" + name, Session: domain.Session{
		Owner: domain.OwnerOf(7), Name: name, Site: "youtube.com", AgeVerified: true, Member: true, Channels: []string{"UCa", "UCb"},
		ExpiresAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}}
	if change != nil {
		change(&s)
	}
	return s
}

func newSessions(t *testing.T, now *time.Time) *Store {
	t.Helper()
	store, err := Open(t.Context(), t.TempDir()+"/jobs.sqlite", WithNow(func() time.Time { return *now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func putSession(t *testing.T, store *Store, s domain.SealedSession) (stored domain.Session, replaced bool) {
	t.Helper()
	stored, replaced, err := store.PutSession(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	return stored, replaced
}

func TestSessionsAreStoredPerOwner(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := newSessions(t, &now)
	mine, replaced := putSession(t, store, sealed("main", nil))
	if mine.ID == "" || replaced || !mine.CreatedAt.Equal(now) {
		t.Fatalf("stored %+v, replaced %t", mine, replaced)
	}
	theirs, _ := putSession(t, store, sealed("main", func(s *domain.SealedSession) { s.Owner = domain.OwnerOf(8) }))
	local, _ := putSession(t, store, sealed("main", func(s *domain.SealedSession) { s.Owner = domain.OwnerOf(0); s.Channels = nil }))
	if theirs.ID == mine.ID || local.ID == mine.ID {
		t.Fatal("two users share a session")
	}
	for owner, want := range map[domain.Owner]string{domain.OwnerOf(7): mine.ID, domain.OwnerOf(8): theirs.ID, domain.OwnerOf(0): local.ID} {
		listed, err := store.ListSessions(t.Context(), owner)
		if err != nil || len(listed) != 1 || listed[0].ID != want {
			t.Errorf("%v: %+v, %v", owner, listed, err)
		}
	}
	if listed, err := store.ListSessions(t.Context(), domain.Owner{}); err != nil || len(listed) != 0 {
		t.Errorf("nobody has sessions: %+v, %v", listed, err)
	}
}

func TestSessionIsLoadedAsItWasStored(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := newSessions(t, &now)
	mine, _ := putSession(t, store, sealed("main", nil))
	loaded, err := store.LoadSession(t.Context(), mine.Ref())
	want := sealed("main", nil)
	if loaded.ID != mine.ID || !loaded.CreatedAt.Equal(now) || !loaded.UpdatedAt.Equal(now) {
		t.Errorf("loaded %+v, want %+v", loaded.Session, mine)
	}
	if err != nil || loaded.Secret != want.Secret || loaded.Import != want.Import || !slices.Equal(loaded.Channels, want.Channels) ||
		loaded.Name != "main" || !loaded.AgeVerified || !loaded.Member || !loaded.ExpiresAt.Equal(want.ExpiresAt) {
		t.Errorf("loaded %+v, %v", loaded, err)
	}
}

func TestSessionHealth(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := newSessions(t, &now)
	mine, _ := putSession(t, store, sealed("main", nil))
	health := domain.SessionHealth{Problem: domain.SessionRests, Failures: 2, RestUntil: now.Add(time.Hour)}
	if err := store.SetSessionHealth(t.Context(), mine.Ref(), health, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if listed, _ := store.ListSessions(t.Context(), domain.OwnerOf(7)); listed[0].Health != health || !listed[0].UsedAt.IsZero() {
		t.Errorf("health = %+v", listed[0])
	}
	if err := store.SetSessionHealth(t.Context(), mine.Ref(), domain.SessionHealth{}, now); err != nil {
		t.Fatal(err)
	}
	if listed, _ := store.ListSessions(t.Context(), domain.OwnerOf(7)); listed[0].Health != (domain.SessionHealth{}) || !listed[0].UsedAt.Equal(now) {
		t.Errorf("after a success: %+v", listed[0])
	}

}

func TestRenewedSessionStartsAfresh(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := newSessions(t, &now)
	mine, _ := putSession(t, store, sealed("main", nil))
	health := domain.SessionHealth{Problem: domain.SessionRests, Failures: 2, RestUntil: now.Add(time.Hour)}
	created := now
	now = now.Add(time.Hour)
	_ = store.SetSessionHealth(t.Context(), mine.Ref(), health, time.Time{})
	renewed, replaced := putSession(t, store, sealed("main", func(s *domain.SealedSession) { s.Secret, s.Import, s.Member = "v1:new", "import-new", false }))
	if !replaced || renewed.ID != mine.ID || !renewed.CreatedAt.Equal(created) || !renewed.UpdatedAt.Equal(now) || renewed.Member || renewed.Health != (domain.SessionHealth{}) {
		t.Errorf("renewed %+v, replaced %t", renewed, replaced)
	}
	if loaded, err := store.LoadSession(t.Context(), mine.Ref()); err != nil || loaded.Secret != "v1:new" || loaded.Import != "import-new" {
		t.Errorf("loaded %+v, %v", loaded, err)
	}
}

func TestSessionsOfOthersDoNotExist(t *testing.T) {
	now := time.Now()
	store := newSessions(t, &now)
	mine, _, err := store.PutSession(t.Context(), sealed("main", nil))
	if err != nil {
		t.Fatal(err)
	}
	for name, ref := range map[string]domain.SessionRef{
		"another user": {ID: mine.ID, Owner: domain.OwnerOf(8)}, "the administrator": {ID: mine.ID, Owner: domain.OwnerOf(0)},
		"nobody": {ID: mine.ID}, "an unknown ID": {ID: "x", Owner: domain.OwnerOf(7)},
	} {
		_, loadErr := store.LoadSession(t.Context(), ref)
		for call, err := range map[string]error{
			"load":    loadErr,
			"change":  store.ChangeCookies(t.Context(), ref, domain.CookieChange{Import: "import-main", Secret: "x"}),
			"health":  store.SetSessionHealth(t.Context(), ref, domain.SessionHealth{Problem: "x"}, now),
			"session": store.DeleteSession(t.Context(), ref),
		} {
			if !errors.Is(err, domain.ErrSessionNotFound) {
				t.Errorf("%s by %s: %v", call, name, err)
			}
		}
	}
	if loaded, err := store.LoadSession(t.Context(), mine.Ref()); err != nil || loaded.Secret != "v1:secret-main" || loaded.Health.Problem != "" {
		t.Errorf("the session was changed: %+v, %v", loaded, err)
	}
	if err := store.DeleteSession(t.Context(), mine.Ref()); err != nil {
		t.Fatal(err)
	}
	if count := store.one(t, `SELECT COUNT(*) FROM cookie_sessions`); count != "0" {
		t.Errorf("%s sessions are left", count)
	}
}

func TestPutSessionRefusesHalfSessions(t *testing.T) {
	now := time.Now()
	store := newSessions(t, &now)
	for name, change := range map[string]func(*domain.SealedSession){
		"no owner": func(s *domain.SealedSession) { s.Owner = domain.Owner{} }, "no name": func(s *domain.SealedSession) { s.Name = "" },
		"no site": func(s *domain.SealedSession) { s.Site = "" }, "no cookies": func(s *domain.SealedSession) { s.Secret = "" },
		"no import": func(s *domain.SealedSession) { s.Import = "" },
	} {
		if _, _, err := store.PutSession(t.Context(), sealed("a", change)); err == nil {
			t.Errorf("%s: stored", name)
		}
	}
}

func TestChangeCookiesNeedsTheCurrentOnes(t *testing.T) {
	now := time.Now()
	store := newSessions(t, &now)
	mine, _, err := store.PutSession(t.Context(), sealed("main", nil))
	if err != nil {
		t.Fatal(err)
	}
	load := func() domain.SealedSession {
		t.Helper()
		loaded, err := store.LoadSession(t.Context(), mine.Ref())
		if err != nil {
			t.Fatal(err)
		}
		return loaded
	}
	first := load()
	change := domain.CookieChange{Import: first.Import, Revision: first.Revision, Secret: "v1:renewed", ExpiresAt: now.Add(time.Hour)}
	if err := store.ChangeCookies(t.Context(), mine.Ref(), change); err != nil {
		t.Fatal(err)
	}
	second := load()
	if second.Secret != "v1:renewed" || second.Revision == first.Revision || !second.ExpiresAt.Equal(change.ExpiresAt) {
		t.Errorf("after the change: %+v", second)
	}
	if err := store.ChangeCookies(t.Context(), mine.Ref(), change); !errors.Is(err, domain.ErrSessionChanged) {
		t.Errorf("an outdated change: %v", err)
	}
	if _, _, err := store.PutSession(t.Context(), sealed("main", func(s *domain.SealedSession) { s.Import = "import-2" })); err != nil {
		t.Fatal(err)
	}
	change.Revision = load().Revision
	if err := store.ChangeCookies(t.Context(), mine.Ref(), change); !errors.Is(err, domain.ErrSessionChanged) {
		t.Errorf("a change to an earlier import: %v", err)
	}
}

// park makes a job of user that waits for a login.
func park(t *testing.T, store *Store, url string, user int64) domain.Job {
	t.Helper()
	job := mustEnqueue(t, store, domain.Job{URL: url, UserID: user})
	if parked := endNext(t, store, domain.JobNeedsSession, "session_age"); parked.ID != job.ID {
		t.Fatalf("another job was parked: %+v", parked)
	}
	return job
}

func TestWaitingJobStaysUntilThereIsASession(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := newSessions(t, &now)
	mine := park(t, store, "https://www.youtube.com/watch?v=a", 7)
	if again, err := store.Enqueue(t.Context(), domain.Job{URL: mine.URL, UserID: 7}); err != nil || !again.Existing || again.ID != mine.ID {
		t.Errorf("the same link made another job: %+v, %v", again, err)
	}
	if _, ok, err := store.Lease(t.Context(), "w", time.Minute); err != nil || ok {
		t.Errorf("a waiting job was leased: %t, %v", ok, err)
	}
	if pruned, err := store.Prune(t.Context(), now.Add(time.Hour)); err != nil || pruned != 0 {
		t.Errorf("%d waiting jobs were deleted, %v", pruned, err)
	}
}

func TestJobsWaitForASession(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := newSessions(t, &now)
	mine := park(t, store, "https://www.youtube.com/watch?v=a", 7)
	short := park(t, store, "https://youtu.be/b", 7)
	elsewhere := park(t, store, "https://example.com/c", 7)
	theirs := park(t, store, "https://www.youtube.com/watch?v=d", 8)

	now = now.Add(time.Minute)
	wantWoken(t, store, domain.OwnerOf(7), 2)
	wantWoken(t, store, domain.Owner{}, 0)
	for _, tt := range []struct {
		job   domain.Job
		state domain.JobState
	}{{mine, domain.JobQueued}, {short, domain.JobQueued}, {elsewhere, domain.JobNeedsSession}, {theirs, domain.JobNeedsSession}} {
		got := wantState(t, store, tt.job.ID, tt.state)
		if got.State == domain.JobQueued && (got.Attempts != 0 || got.ErrorKind != "" || !got.FinishedAt.IsZero()) {
			t.Errorf("%s does not start afresh: %+v", tt.job.URL, got)
		}
	}
	if err := store.Retry(t.Context(), theirs.ID, now); err != nil {
		t.Errorf("retry: %v", err)
	}
	if err := store.Cancel(t.Context(), elsewhere.ID); err != nil {
		t.Errorf("cancel: %v", err)
	}
	if stats, err := store.Stats(t.Context()); err != nil || stats.ByState[domain.JobQueued] != 3 || stats.ByState[domain.JobCancelled] != 1 {
		t.Errorf("stats = %+v, %v", stats, err)
	}
}

func confirmation(id string, scope domain.ConfirmationScope, target string) domain.Confirmation {
	return domain.Confirmation{ID: id, Scope: scope, Site: "youtube.com", Target: target, Statement: "I own \"this\"; DROP TABLE jobs", Language: "en",
		UserID: 7, UserName: "Telegram user 7", Interface: "bot", ConfirmedAt: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)}
}

func TestMembersRules(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := newSessions(t, &now)
	rule := func(channel string, mode domain.MembersMode) domain.MembersRule {
		r := domain.MembersRule{Site: "youtube.com", Channel: channel, Mode: mode, ChangedBy: 7, ChangedAt: now}
		if channel == "" {
			r.Site = ""
		}
		return r
	}
	set := func(r domain.MembersRule, proof *domain.Confirmation) {
		t.Helper()
		if err := store.SetMembersRule(t.Context(), r, proof); err != nil {
			t.Fatal(err)
		}
	}
	all := func() domain.MembersRules {
		t.Helper()
		rules, err := store.MembersRules(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return rules
	}
	set(rule("", domain.MembersKeepPrivate), nil)
	set(rule("UCa", domain.MembersKeepPrivate), nil)
	proof := confirmation("p1", domain.ConfirmChannel, "UCa")
	published := rule("UCa", domain.MembersPublish)
	published.Confirmation = "p1"
	set(published, &proof)
	got := all()
	if len(got.Rules) != 2 || !slices.Contains(got.Rules, published) || !slices.Contains(got.Rules, rule("", domain.MembersKeepPrivate)) {
		t.Errorf("rules = %+v", got.Rules)
	}
	if len(got.Confirmations) != 1 || got.Confirmations[0] != proof {
		t.Errorf("confirmations = %+v", got.Confirmations)
	}
	if err := store.ConfirmVideo(t.Context(), confirmation("p2", domain.ConfirmVideo, "vid")); err != nil {
		t.Fatal(err)
	}

	now = now.Add(time.Hour)
	set(rule("UCa", domain.MembersSkip), nil)
	got = all()
	for _, c := range got.Confirmations {
		if withdrawn := !c.WithdrawnAt.IsZero(); withdrawn != (c.ID == "p1") {
			t.Errorf("%s: withdrawn %t", c.ID, withdrawn)
		}
	}
	if len(got.Confirmations) != 2 {
		t.Errorf("confirmations = %+v", got.Confirmations)
	}
}

func TestPublishingCannotBeStoredWithoutAConfirmation(t *testing.T) {
	now := time.Now().UTC()
	store := newSessions(t, &now)
	rule := domain.MembersRule{Site: "youtube.com", Channel: "UCa", Mode: domain.MembersPublish, ChangedAt: now}
	proof := confirmation("p1", domain.ConfirmChannel, "UCa")
	for name, call := range map[string]func() error{
		"no confirmation": func() error { return store.SetMembersRule(t.Context(), rule, nil) },
		"for another channel": func() error {
			other := proof
			other.Target = "UCb"
			return store.SetMembersRule(t.Context(), rule, &other)
		},
		"for a video": func() error {
			other := proof
			other.Scope = domain.ConfirmVideo
			return store.SetMembersRule(t.Context(), rule, &other)
		},
		"without a text": func() error {
			other := proof
			other.Statement = ""
			return store.SetMembersRule(t.Context(), rule, &other)
		},
		"for everything": func() error {
			return store.SetMembersRule(t.Context(), domain.MembersRule{Mode: domain.MembersPublish, ChangedAt: now}, &proof)
		},
		"an unneeded confirmation": func() error {
			keep := rule
			keep.Mode = domain.MembersKeepPrivate
			return store.SetMembersRule(t.Context(), keep, &proof)
		},
		"unknown mode":         func() error { odd := rule; odd.Mode = "x"; return store.SetMembersRule(t.Context(), odd, nil) },
		"a channel as a video": func() error { return store.ConfirmVideo(t.Context(), proof) },
	} {
		if err := call(); err == nil {
			t.Errorf("%s: stored", name)
		}
	}
	if got, err := store.MembersRules(t.Context()); err != nil || len(got.Rules)+len(got.Confirmations) != 0 {
		t.Errorf("something was stored: %+v, %v", got, err)
	}
	// Even a mistake elsewhere in the program cannot write it.
	_, err := store.db.ExecContext(t.Context(), `INSERT INTO members_rules VALUES ('youtube.com', 'UCa', 'publish', NULL, 0, 'x')`)
	if err == nil {
		t.Error("the database accepts publishing without a confirmation")
	}
}

func TestConfirmationsAreEvidence(t *testing.T) {
	now := time.Now().UTC()
	store := newSessions(t, &now)
	if err := store.ConfirmVideo(t.Context(), confirmation("p1", domain.ConfirmVideo, "vid")); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`DELETE FROM publish_confirmations`, `UPDATE publish_confirmations SET statement = 'x'`,
		`UPDATE publish_confirmations SET user_id = 1`, `UPDATE publish_confirmations SET target = 'other'`,
	} {
		if _, err := store.db.ExecContext(t.Context(), statement); err == nil || !strings.Contains(err.Error(), "confirmation cannot be") {
			t.Errorf("%s: %v", statement, err)
		}
	}
}
