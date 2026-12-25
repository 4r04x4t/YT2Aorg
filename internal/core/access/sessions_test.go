package access

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func desk() (*Sessions, *memorySessions) {
	store := &memorySessions{}
	return &Sessions{Store: store, Box: plainBox{}, Waiters: store, Now: func() time.Time { return when }}, store
}

// addMembersSession saves a session with everything that a user can say about it.
func addMembersSession(t *testing.T, sessions *Sessions) Added {
	t.Helper()
	added, err := sessions.Add(t.Context(), domain.OwnerOf(7), NewSession{
		Site: "https://www.youtube.com/", Name: "  second account ", AgeVerified: true, Member: true,
		Channels: []string{channel, "https://www.youtube.com/channel/" + other, channel},
		Cookies:  []byte(login(marker) + line(".bank.example", "auth", "bank", "0")),
	})
	if err != nil {
		t.Fatal(err)
	}
	return added
}

func TestAddSession(t *testing.T) {
	sessions, store := desk()
	store.waits = 3
	added := addMembersSession(t, sessions)
	got := added.Session
	if got.Site != site || got.Name != "second account" || !got.AgeVerified || !got.Member || !slices.Equal(got.Channels, []string{channel, other}) ||
		got.Owner != domain.OwnerOf(7) || !got.CreatedAt.Equal(when) || !got.ExpiresAt.Equal(when.Add(200*24*time.Hour)) {
		t.Errorf("stored %+v", got)
	}
	if added.Replaced || added.Foreign != 1 || added.Woken != 3 || !slices.Equal(store.woken, []string{"user 7 " + site}) {
		t.Errorf("replaced %t, foreign %d, woken %d (%v)", added.Replaced, added.Foreign, added.Woken, store.woken)
	}
	if secret := store.rows[0].Secret; strings.Contains(secret, "bank") || !strings.Contains(secret, marker) {
		t.Error("the stored cookies are not those of the site")
	}
}

func TestAddSessionAgain(t *testing.T) {
	sessions, store := desk()
	got := addMembersSession(t, sessions).Session
	first := store.rows[0]
	store.rows[0].Health = domain.SessionHealth{Problem: domain.SessionLoggedOut}
	again, err := sessions.Add(t.Context(), domain.OwnerOf(7), NewSession{Site: site, Name: "second account", Cookies: []byte(login("new"))})
	if err != nil || !again.Replaced || again.Session.ID != got.ID || len(store.rows) != 1 {
		t.Fatalf("a renewed export made a second session: %+v, %v", again, err)
	}
	if store.rows[0].Import == first.Import || store.rows[0].Health != (domain.SessionHealth{}) {
		t.Error("the new export did not start afresh")
	}
}

func TestAddSessionRefuses(t *testing.T) {
	good := NewSession{Site: site, Name: "a", Cookies: []byte(login(marker))}
	change := func(f func(*NewSession)) NewSession { n := good; f(&n); return n }
	many := make([]string, maxSessionChannels+1)
	for i := range many {
		many[i] = fmt.Sprintf("UC%022d", i)
	}
	for _, tt := range []struct {
		name  string
		owner domain.Owner
		input NewSession
		code  string
	}{
		{"nobody", domain.Owner{}, good, "owner"},
		{"no site", domain.OwnerOf(7), change(func(n *NewSession) { n.Site = "" }), "site"},
		{"a shared suffix", domain.OwnerOf(7), change(func(n *NewSession) { n.Site = "co.uk" }), "site"},
		{"a long name", domain.OwnerOf(7), change(func(n *NewSession) { n.Name = strings.Repeat("ő", 61) }), "name"},
		{"a name with a line break", domain.OwnerOf(7), change(func(n *NewSession) { n.Name = "a\nb" }), "name"},
		{"a name that reorders text", domain.OwnerOf(7), change(func(n *NewSession) { n.Name = "a\u202eb" }), "name"},
		{"a handle instead of an ID", domain.OwnerOf(7), change(func(n *NewSession) { n.Channels = []string{"@name"} }), "channel"},
		{"an ID with other characters", domain.OwnerOf(7), change(func(n *NewSession) { n.Channels = []string{"UC'; DROP"} }), "channel"},
		{"too many channels", domain.OwnerOf(7), change(func(n *NewSession) { n.Channels = many }), "channel"},
		{"no login in the file", domain.OwnerOf(7), change(func(n *NewSession) { n.Cookies = []byte(line(".youtube.com", "a", marker, "0")) }), "no_login"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sessions, store := desk()
			_, err := sessions.Add(t.Context(), tt.owner, tt.input)
			var input *InputError
			var file *CookieError
			switch {
			case errors.As(err, &input) && input.Code == tt.code:
			case errors.As(err, &file) && file.Code == tt.code:
			default:
				t.Fatalf("err = %v, want code %q", err, tt.code)
			}
			if len(store.rows)+len(store.woken) != 0 {
				t.Error("something was stored")
			}
			if strings.Contains(err.Error(), marker) {
				t.Errorf("the error repeats a cookie: %v", err)
			}
		})
	}
	t.Run("too many sessions", func(t *testing.T) {
		sessions, store := desk()
		for i := range maxOwnSessions {
			store.add(session(fmt.Sprint("n", i), nil))
		}
		_, err := sessions.Add(t.Context(), domain.OwnerOf(7), good)
		var input *InputError
		if !errors.As(err, &input) || input.Code != "too_many" {
			t.Errorf("err = %v", err)
		}
	})
	for name, broken := range map[string]func(*Sessions, *memorySessions){
		"encryption fails": func(s *Sessions, _ *memorySessions) { s.Box = plainBox{broken: true} },
		"no key":           func(s *Sessions, _ *memorySessions) { s.Box = nil },
		"store fails":      func(_ *Sessions, m *memorySessions) { m.fail = errStore },
	} {
		t.Run(name, func(t *testing.T) {
			sessions, store := desk()
			broken(sessions, store)
			if _, err := sessions.Add(t.Context(), domain.OwnerOf(7), good); err == nil || strings.Contains(err.Error(), marker) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

// TestChannelsOfATwitchLogin: a login for one channel is used only when its name
// is written as the metadata have it.
func TestChannelsOfATwitchLogin(t *testing.T) {
	sessions, _ := desk()
	cookies := []byte(line(".twitch.tv", "auth-token", "x", "0"))
	for _, raw := range []string{"Some_Name", "twitch.tv/some_name", "https://www.twitch.tv/Some_Name/videos"} {
		added, err := sessions.Add(t.Context(), domain.OwnerOf(7), NewSession{Site: "www.twitch.tv", Channels: []string{raw}, Cookies: cookies})
		if err != nil || len(added.Session.Channels) != 1 || added.Session.Channels[0] != "some_name" {
			t.Errorf("%s: %+v, %v", raw, added.Session, err)
		}
	}
}

func TestDefaultName(t *testing.T) {
	sessions, _ := desk()
	added, err := sessions.Add(t.Context(), domain.OwnerOf(0), NewSession{Site: site, Cookies: []byte(login("x"))})
	if err != nil || added.Session.Name != DefaultSessionName {
		t.Errorf("name = %q, %v", added.Session.Name, err)
	}
}

func TestRemoveSession(t *testing.T) {
	for _, tt := range []struct {
		name  string
		owner domain.Owner
		key   string
		left  int
		err   error
	}{
		{"by ID", domain.OwnerOf(7), "one", 3, nil},
		{"by name", domain.OwnerOf(7), "main", 3, nil},
		{"by a name that two sites share", domain.OwnerOf(7), "twice", 4, domain.ErrSessionNotFound},
		{"somebody else's", domain.OwnerOf(8), "one", 4, domain.ErrSessionNotFound},
		{"the administrator does not see it either", domain.OwnerOf(0), "one", 4, domain.ErrSessionNotFound},
		{"nobody", domain.Owner{}, "one", 4, domain.ErrSessionNotFound},
		{"nothing", domain.OwnerOf(7), "", 4, domain.ErrSessionNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sessions, store := desk()
			store.add(session("one", func(s *domain.Session) { s.Name = "main" }), session("two", nil),
				session("a", func(s *domain.Session) { s.Name = "twice" }),
				session("b", func(s *domain.Session) { s.Name, s.Site = "twice", "example.com" }))
			_, err := sessions.Remove(t.Context(), tt.owner, tt.key)
			if !errors.Is(err, tt.err) || len(store.rows) != tt.left {
				t.Errorf("err = %v, %d left; want %v, %d", err, len(store.rows), tt.err, tt.left)
			}
		})
	}
}

func TestRemovingASessionCleansUp(t *testing.T) {
	sessions, store := desk()
	cleaned := 0
	sessions.CleanUp = func() { cleaned++ }
	store.add(session("one", nil))
	if _, err := sessions.Remove(t.Context(), domain.OwnerOf(7), "one"); err != nil || cleaned != 1 {
		t.Errorf("err = %v, cleaned %d times", err, cleaned)
	}
}

func TestStateOf(t *testing.T) {
	for _, tt := range []struct {
		want   string
		change func(*domain.Session)
	}{
		{"ok", nil},
		{"ok", func(s *domain.Session) { s.ExpiresAt = when.Add(30 * 24 * time.Hour) }},
		{"expires_soon", func(s *domain.Session) { s.ExpiresAt = when.Add(6 * 24 * time.Hour) }},
		{"expired", func(s *domain.Session) { s.ExpiresAt = when }},
		{"bot_check", func(s *domain.Session) {
			s.Health = domain.SessionHealth{Problem: domain.SessionRests, RestUntil: when.Add(1)}
		}},
		{"ok", func(s *domain.Session) {
			s.Health = domain.SessionHealth{Problem: domain.SessionRests, RestUntil: when}
		}},
		{"not_accepted", func(s *domain.Session) {
			s.Health = domain.SessionHealth{Problem: domain.SessionRefused, RestUntil: when.Add(-time.Hour)}
		}},
		{"logged_out", func(s *domain.Session) { s.Health.Problem = domain.SessionLoggedOut }},
		{"pinned_proxy", func(s *domain.Session) { s.Health.Problem = domain.SessionPinned }},
	} {
		if got := StateOf(session("s", tt.change), when); got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}

func TestCheckSession(t *testing.T) {
	sessions, store := desk()
	added, err := sessions.Add(t.Context(), domain.OwnerOf(7), NewSession{Site: site, Cookies: []byte(login(marker))})
	if err != nil {
		t.Fatal(err)
	}
	if _, state, err := sessions.Check(t.Context(), domain.OwnerOf(7), added.Session.ID); err != nil || state != "ok" {
		t.Errorf("state = %q, %v", state, err)
	}
	if _, _, err := sessions.Check(t.Context(), domain.OwnerOf(8), added.Session.ID); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Errorf("another user: %v", err)
	}
	store.rows[0].Secret = "written with another key"
	if _, _, err := sessions.Check(t.Context(), domain.OwnerOf(7), added.Session.ID); !errors.Is(err, ErrSecretKey) {
		t.Errorf("err = %v, want ErrSecretKey", err)
	}
}

func TestVaultLendsAndTakesBack(t *testing.T) {
	sessions, store := desk()
	owner := domain.OwnerOf(7)
	add := func(value string) domain.SessionRef {
		t.Helper()
		added, err := sessions.Add(t.Context(), owner, NewSession{Site: site, Cookies: []byte(login(value))})
		if err != nil {
			t.Fatal(err)
		}
		return added.Session.Ref()
	}
	vault := &Vault{Sessions: store, Box: plainBox{}, Now: sessions.Now}
	lend := func(ref domain.SessionRef) Loan {
		t.Helper()
		loan, err := vault.Lend(t.Context(), ref)
		if err != nil {
			t.Fatal(err)
		}
		return loan
	}
	back := func(loan Loan, returned string) {
		t.Helper()
		if err := vault.GiveBack(t.Context(), loan, []byte(returned)); err != nil {
			t.Fatal(err)
		}
	}
	renewed := func(loan Loan, old, value string) string { return strings.ReplaceAll(string(loan.Cookies), old, value) }

	ref := add("one")
	loan := lend(ref)
	back(loan, renewed(loan, "one-ysc", "renewed"))
	if got := string(lend(ref).Cookies); !strings.Contains(got, "renewed") || !strings.Contains(got, "one-login") {
		t.Error("the renewed cookie is not in the next loan")
	}

	loan = lend(ref)
	add("two") // the user supplies a new export while a call runs
	back(loan, renewed(loan, "renewed", "late"))
	if got := string(lend(ref).Cookies); strings.Contains(got, "late") || !strings.Contains(got, "two-login") {
		t.Error("cookies of the old login were mixed into the new one")
	}

	loan = lend(ref)
	back(loan, strings.ReplaceAll(string(loan.Cookies), "LOGIN_INFO", "OTHER"))
	if got := store.rows[0].Health.Problem; got != domain.SessionLoggedOut {
		t.Errorf("problem = %q after the site ended the login", got)
	}
	if !strings.Contains(store.rows[0].Secret, "two-login") {
		t.Error("the login was thrown away")
	}

	loan = lend(ref)
	if err := store.DeleteSession(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	back(loan, renewed(loan, "two-ysc", "x"))
	if len(store.rows) != 0 {
		t.Error("a removed session came back")
	}
	if _, err := vault.Lend(t.Context(), ref); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Errorf("lending a removed session: %v", err)
	}
}

// TestVaultDropsForeignLogins: an earlier version stored the whole export.
func TestVaultDropsForeignLogins(t *testing.T) {
	_, store := desk()
	file := login("mine") + line(".bank.example", "auth", "bank-secret", "0") + line(".google.com", "SID", "google-secret", "0")
	store.rows = []domain.SealedSession{{Session: session("s", nil), Secret: "sealed:" + file, Import: "i"}}
	vault := &Vault{Sessions: store, Box: plainBox{}, Now: func() time.Time { return when }}
	ref := domain.SessionRef{ID: "s", Owner: domain.OwnerOf(7)}
	loan, err := vault.Lend(t.Context(), ref)
	if err != nil || !strings.Contains(string(loan.Cookies), "mine-login") {
		t.Fatalf("the own login is missing: %v", err)
	}
	for place, text := range map[string]string{"the file for yt-dlp": string(loan.Cookies), "the database": store.rows[0].Secret} {
		if strings.Contains(text, "bank-secret") || strings.Contains(text, "google-secret") {
			t.Errorf("%s holds the logins of other websites", place)
		}
	}
	revision := store.rows[0].Revision
	if _, err := vault.Lend(t.Context(), ref); err != nil || store.rows[0].Revision != revision {
		t.Errorf("stored again without a need: %v", err)
	}
	if err := vault.GiveBack(t.Context(), loan, []byte(strings.ReplaceAll(string(loan.Cookies), "mine-ysc", "new-ysc"))); err != nil ||
		!strings.Contains(store.rows[0].Secret, "new-ysc") {
		t.Errorf("a renewal after that was lost: %v", err)
	}
}

func TestVaultKeepsEveryRenewal(t *testing.T) {
	sessions, store := desk()
	added, err := sessions.Add(t.Context(), domain.OwnerOf(7), NewSession{Site: site, Cookies: []byte(login("x"))})
	if err != nil {
		t.Fatal(err)
	}
	vault := &Vault{Sessions: store, Box: plainBox{}, Now: sessions.Now}
	loan, err := vault.Lend(t.Context(), added.Session.Ref())
	if err != nil {
		t.Fatal(err)
	}
	const calls = 4
	var wg sync.WaitGroup
	for i := range calls {
		wg.Go(func() {
			returned := string(loan.Cookies) + line(".youtube.com", fmt.Sprint("NEW", i), "v", "0")
			if err := vault.GiveBack(t.Context(), loan, []byte(returned)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := strings.Count(store.rows[0].Secret, "\tNEW"); got != calls {
		t.Errorf("%d of %d renewals were stored", got, calls)
	}
}

func TestVaultErrors(t *testing.T) {
	sessions, store := desk()
	added, err := sessions.Add(t.Context(), domain.OwnerOf(7), NewSession{Site: site, Cookies: []byte(login(marker))})
	if err != nil {
		t.Fatal(err)
	}
	ref := added.Session.Ref()
	vault := &Vault{Sessions: store, Box: plainBox{}, Now: sessions.Now}
	loan, err := vault.Lend(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Lend(t.Context(), domain.SessionRef{ID: ref.ID, Owner: domain.OwnerOf(8)}); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Errorf("another user's loan: %v", err)
	}
	locked := &Vault{Sessions: store, Box: plainBox{broken: true}, Now: sessions.Now}
	if _, err := locked.Lend(t.Context(), ref); !errors.Is(err, ErrSecretKey) || strings.Contains(err.Error(), marker) {
		t.Errorf("wrong key: %v", err)
	}
	if err := locked.GiveBack(t.Context(), loan, []byte(strings.ReplaceAll(string(loan.Cookies), "ysc", "z"))); !errors.Is(err, ErrSecretKey) {
		t.Errorf("giving back with the wrong key: %v", err)
	}
	if _, err := (&Vault{Sessions: store}).Lend(t.Context(), ref); !errors.Is(err, ErrSecretKey) {
		t.Errorf("no key: %v", err)
	}
	store.fail = errStore
	if err := vault.GiveBack(t.Context(), loan, loan.Cookies); !errors.Is(err, errStore) {
		t.Errorf("store fails: %v", err)
	}
}
