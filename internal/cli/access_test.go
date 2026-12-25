package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/privatestore"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	accessChannel = "UCaaaaaaaaaaaaaaaaaaaaaa"
	cookieMarker  = "s3cr3t-c00kie-value"
	goodCookies   = "# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\t" + cookieMarker + "\n" +
		".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\t" + cookieMarker + "\n.bank.example\tTRUE\t/\tTRUE\t0\tauth\tbank-secret\n"
)

type openBox struct{}

func (openBox) Seal(plain []byte) (string, error) { return "v1:" + string(plain), nil }
func (openBox) Open(sealed string) ([]byte, error) {
	return []byte(strings.TrimPrefix(sealed, "v1:")), nil
}

// publicArchive accepts every upload.
type publicArchive struct {
	ports.Archive
	uploads []string
	fail    error
}

func (a *publicArchive) Find(context.Context, domain.Info) (domain.ExistingItem, bool, error) {
	return domain.ExistingItem{}, false, nil
}

func (a *publicArchive) Upload(_ context.Context, item domain.Item) error {
	if a.fail == nil {
		a.uploads = append(a.uploads, item.Identifier)
	}
	return a.fail
}

func (a *publicArchive) Verify(context.Context, domain.Item) error { return nil }

// accessBench runs commands against real stores.
type accessBench struct {
	t       *testing.T
	store   *sqlstore.Store
	folder  *privatestore.Store
	archive *publicArchive
	prompt  *fakePrompt
	look    func(context.Context, domain.SessionRef, string) (domain.Info, error)
	service *fakeChannelService
	lang    string
	closed  int
	// beside is the command of a service with its own data, or empty.
	beside string
}

func newAccessBench(t *testing.T) *accessBench {
	t.Helper()
	store, err := sqlstore.Open(t.Context(), filepath.Join(t.TempDir(), "jobs.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &accessBench{t: t, store: store, folder: privatestore.New(filepath.Join(t.TempDir(), "private")), archive: &publicArchive{},
		prompt: &fakePrompt{}, service: &fakeChannelService{channels: []domain.Channel{{ID: "site-1", URL: "https://www.example.com/list"}}}}
}

func (b *accessBench) run(args ...string) (code int, out, errOut string) {
	b.t.Helper()
	return runWith(b.t, Deps{
		Lang: b.lang, Prompt: b.prompt,
		ServiceCommand: func(_ config.Paths, args ...string) string {
			if b.beside == "" {
				return ""
			}
			return b.beside + " " + strings.Join(args, " ")
		},
		NewChannels: func(context.Context, config.Config, config.Paths) (ChannelService, error) { return b.service, nil },
		NewAccess: func(context.Context, config.Config, config.Paths) (*Access, error) {
			return &Access{
				Actor:    access.Actor{Owner: domain.OwnerOf(0), Admin: true, Name: "local administrator root", Interface: "cli"},
				Sessions: &access.Sessions{Store: b.store, Box: openBox{}, Waiters: b.store},
				Choices:  &access.Choices{Store: b.store},
				Kept:     &access.Kept{Folder: b.folder, Rules: b.store, Archive: b.archive},
				Look:     b.look, Close: func() error { b.closed++; return nil },
			}, nil
		},
	}, args...)
}

func (b *accessBench) cookies(content string) string {
	b.t.Helper()
	path := filepath.Join(b.t.TempDir(), "cookies.txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		b.t.Fatal(err)
	}
	return path
}

func (b *accessBench) rules() domain.MembersRules {
	b.t.Helper()
	rules, err := b.store.MembersRules(b.t.Context())
	if err != nil {
		b.t.Fatal(err)
	}
	return rules
}

func contains(t *testing.T, text string, wanted ...string) {
	t.Helper()
	for _, want := range wanted {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in:\n%s", want, text)
		}
	}
}

func TestSessionsCommands(t *testing.T) {
	b := newAccessBench(t)
	code, out, errOut := b.run("sessions", "list")
	if code != ExitOK {
		t.Fatalf("list: %d %s", code, errOut)
	}
	contains(t, out, "no login sessions", "sessions add")

	path := b.cookies(goodCookies)
	code, out, errOut = b.run("sessions", "add", path, "--site", "youtube.com", "--name", "second", "--age-verified", "--member", "--channel", accessChannel)
	if code != ExitOK {
		t.Fatalf("add: %d %s", code, errOut)
	}
	contains(t, errOut, "separate account", "ban")
	contains(t, out, "Saved the login “second” for youtube.com", "other websites in the file: 1", "Delete "+path)
	all := out + errOut

	code, out, errOut = b.run("sessions", "list")
	if code != ExitOK {
		t.Fatalf("list: %d %s", code, errOut)
	}
	contains(t, out, "second", "youtube.com", "age-verified, member, only for "+accessChannel, "no known problem")
	all += out

	code, out, _ = b.run("sessions", "check", "second")
	if code != ExitOK {
		t.Fatalf("check: %d", code)
	}
	contains(t, out, "“second”: no known problem", "only at the saved copy", "--url")

	b.look = func(_ context.Context, ref domain.SessionRef, link string) (domain.Info, error) {
		if ref.IsZero() || link != "https://youtu.be/x" {
			t.Errorf("looked with %+v at %s", ref, link)
		}
		return domain.Info{Title: "Members\x1b[31m film"}, nil
	}
	if code, out, _ = b.run("sessions", "check", "second", "--url", "https://youtu.be/x"); code != ExitOK || strings.Contains(out, "\x1b") {
		t.Errorf("check with a link: %d %q", code, out)
	}
	b.look = func(context.Context, domain.SessionRef, string) (domain.Info, error) {
		return domain.Info{}, domain.ErrAgeRestricted
	}
	if code, _, errOut = b.run("sessions", "check", "second", "--url", "https://youtu.be/x"); code != ExitError {
		t.Errorf("a login without access passed: %s", errOut)
	}
	contains(t, errOut, "does not show this video")

	if code, _, errOut = b.run("sessions", "remove", "second", "--user", "42"); code != ExitError {
		t.Error("another user's name removed the session")
	}
	contains(t, errOut, "no such login session")
	if code, out, _ = b.run("sessions", "remove", "second"); code != ExitOK {
		t.Errorf("remove: %d", code)
	}
	contains(t, out, "Deleted the login “second”")
	for _, secret := range []string{cookieMarker, "bank-secret", "bank.example"} {
		if strings.Contains(all, secret) {
			t.Errorf("%q was printed", secret)
		}
	}
	if b.closed == 0 {
		t.Error("the database was not closed")
	}
}

func TestSessionsAddForATelegramUser(t *testing.T) {
	b := newAccessBench(t)
	if code, _, errOut := b.run("sessions", "add", b.cookies(goodCookies), "--site", "youtube.com", "--user", "42"); code != ExitOK {
		t.Fatal(errOut)
	}
	if sessions, err := b.store.ListSessions(t.Context(), domain.OwnerOf(42)); err != nil || len(sessions) != 1 {
		t.Errorf("sessions = %v, %v", sessions, err)
	}
	if sessions, _ := b.store.ListSessions(t.Context(), domain.OwnerOf(0)); len(sessions) != 0 {
		t.Error("the administrator got it, too")
	}
	if code, _, errOut := b.run("sessions", "list", "--user", "-5"); code != ExitError || !strings.Contains(errOut, "-5 is not the ID") {
		t.Errorf("negative ID: %d %s", code, errOut)
	}
}

func TestSessionsAddExplainsBadFiles(t *testing.T) {
	b := newAccessBench(t)
	for _, tt := range []struct {
		name, content, site, want string
	}{
		{"no login", ".youtube.com\tTRUE\t/\tTRUE\t0\tPREF\t" + cookieMarker + "\n", "youtube.com", "no login"},
		{"text", "SID=" + cookieMarker, "youtube.com", "Line 1 is not from a cookies.txt"},
		{"other site", goodCookies, "vimeo.com", "no cookies of this website"},
		{"site", goodCookies, "you tube", "is not a website"},
		{"too large", strings.Repeat("#", 2<<20), "youtube.com", "too large"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			code, out, errOut := b.run("sessions", "add", b.cookies(tt.content), "--site", tt.site)
			if code != ExitError || strings.Contains(out+errOut, cookieMarker) {
				t.Errorf("code %d, output %s%s", code, out, errOut)
			}
			contains(t, errOut, tt.want)
		})
	}
	code, _, errOut := b.run("sessions", "add", filepath.Join(t.TempDir(), "missing.txt"), "--site", "youtube.com")
	if code != ExitError || strings.Count(errOut, "missing.txt") != 1 {
		t.Errorf("missing file: %d %s", code, errOut)
	}
	if code, _, errOut = b.run("sessions", "add", t.TempDir(), "--site", "youtube.com"); code != ExitError {
		t.Errorf("a directory was read: %s", errOut)
	}
}

// setMembersOnly runs `channels set --members-only` with these answers to its questions.
func (b *accessBench) setMembersOnly(id, mode string, answers ...string) (code int, out, errOut string) {
	b.prompt.lines, b.prompt.asked = answers, nil
	return b.run("channels", "set", id, "--members-only", mode)
}

func TestMembersOnlyChoice(t *testing.T) {
	b := newAccessBench(t)
	set := b.setMembersOnly
	code, out, errOut := set(accessChannel, "keep-private")
	if code != ExitOK || len(b.prompt.asked) != 0 {
		t.Fatalf("%d %s", code, errOut)
	}
	contains(t, out, accessChannel+" (youtube.com): keep on the server")
	if b.service.updated.ID != "" {
		t.Error("the other settings of the channel were written, too")
	}

	for name, answer := range map[string]string{"yes": "yes", "empty": "", "another channel": "UCbbbbbbbbbbbbbbbbbbbbbb"} {
		if code, out, _ = set(accessChannel, "publish", answer); code != ExitOK {
			t.Errorf("%s: %d", name, code)
		}
		contains(t, out, "I own this content or have the creator's permission", "Nothing was changed")
		if rules := b.rules(); len(rules.Confirmations) != 0 || rules.Rules[0].Mode != domain.MembersKeepPrivate {
			t.Fatalf("%s confirmed: %+v", name, rules)
		}
	}
	if code, _, _ = set(accessChannel, "publish"); code != ExitError || len(b.rules().Confirmations) != 0 {
		t.Error("confirmed without an answer")
	}
}

func TestMembersOnlyConfirmation(t *testing.T) {
	b := newAccessBench(t)
	code, out, errOut := b.setMembersOnly(accessChannel, "publish", accessChannel)
	if code != ExitOK {
		t.Fatalf("%d %s", code, errOut)
	}
	contains(t, out, "publish on archive.org")
	rules := b.rules()
	if len(rules.Confirmations) != 1 {
		t.Fatalf("rules = %+v", rules)
	}
	proof := rules.Confirmations[0]
	if proof.UserName != "local administrator root" || proof.Interface != "cli" || proof.Language != "en" ||
		!strings.Contains(out, proof.Statement) || time.Since(proof.ConfirmedAt) > time.Minute {
		t.Errorf("proof = %+v", proof)
	}
	if code, _, errOut = b.setMembersOnly(accessChannel, "skip"); code != ExitOK {
		t.Error(errOut)
	}
	code, out, _ = b.run("channels", "choices")
	if code != ExitOK {
		t.Fatal(code)
	}
	contains(t, out, accessChannel+" (youtube.com): skip", "local administrator root", "withdrawn")
}

func TestMembersOnlyNeedsOneChannel(t *testing.T) {
	b := newAccessBench(t)
	set := b.setMembersOnly
	for id, mode := range map[string]string{"all": "publish", "site-1": "publish", "@handle": "skip"} {
		if code, _, errOut := set(id, mode, id); code != ExitError || !strings.Contains(errOut, "Name one channel") {
			t.Errorf("%s: %d %s", id, code, errOut)
		}
	}
	if rules := b.rules(); len(rules.Rules)+len(rules.Confirmations) != 0 {
		t.Errorf("rules = %+v", rules)
	}
	if code, _, _ := set("site-1", "keep-private"); code != ExitOK || !hasRule(b.rules(), "example.com", "site-1") {
		t.Errorf("a watched source: %d %+v", code, b.rules())
	}
	if code, _, _ := set("all", "keep-private"); code != ExitOK || !hasRule(b.rules(), "", "") {
		t.Errorf("all: %d", code)
	}
	if code, _, errOut := set(accessChannel, "maybe"); code != ExitError || !strings.Contains(errOut, "skip, keep-private or publish") {
		t.Errorf("unknown mode: %s", errOut)
	}
	code, out, _ := b.run("channels", "choices")
	if code != ExitOK {
		t.Fatal(code)
	}
	contains(t, out, "site-1 (example.com): keep", "all other channels: keep")
}

func hasRule(rules domain.MembersRules, site, channel string) bool {
	for _, rule := range rules.Rules {
		if rule.Site == site && rule.Channel == channel {
			return true
		}
	}
	return false
}

func TestMembersOnlyTogetherWithOtherSettings(t *testing.T) {
	b := newAccessBench(t)
	b.service.channels = []domain.Channel{{ID: accessChannel, Collection: "old"}}
	code, _, errOut := b.run("channels", "set", accessChannel, "--members-only", "keep-private", "--collection", "new")
	if code != ExitOK || b.service.updated.Collection != "new" || len(b.rules().Rules) != 1 {
		t.Errorf("%d %s: channel %+v, rules %+v", code, errOut, b.service.updated, b.rules())
	}
}

func TestConfirmationInHungarian(t *testing.T) {
	b := newAccessBench(t)
	b.lang, b.prompt.lines = "hu", []string{accessChannel}
	code, out, errOut := b.run("channels", "set", accessChannel, "--members-only", "publish")
	if code != ExitOK {
		t.Fatal(errOut)
	}
	contains(t, out, "megvan az alkotó engedélye")
	if proof := b.rules().Confirmations[0]; proof.Language != "hu" || !strings.Contains(out, proof.Statement) {
		t.Errorf("proof = %+v", proof)
	}
}

func (b *accessBench) keep(id string) {
	b.t.Helper()
	path := filepath.Join(b.t.TempDir(), "v.mkv")
	if err := os.WriteFile(path, []byte("film"), 0o600); err != nil {
		b.t.Fatal(err)
	}
	if err := b.folder.Keep(b.t.Context(), domain.KeptItem{
		Item:  domain.Item{Identifier: id, Files: []domain.File{{Name: "v.mkv", Path: path, Size: 4}}},
		Title: "Film", Site: "youtube.com", VideoID: "vid", ChannelID: accessChannel, Channel: "Name",
		Availability: "subscriber_only", CapturedAt: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		b.t.Fatal(err)
	}
}

func TestPrivateCommands(t *testing.T) {
	b := newAccessBench(t)
	if code, out, _ := b.run("private", "list"); code != ExitOK || !strings.Contains(out, "empty") {
		t.Errorf("list: %d %s", code, out)
	}
	b.keep("youtube-vid")
	code, out, _ := b.run("private", "list")
	if code != ExitOK {
		t.Fatal(code)
	}
	contains(t, out, "youtube-vid", "2026-12-23", "Name", "Film", "kept")

	b.prompt.lines = []string{"no"}
	if code, out, _ = b.run("private", "publish", "youtube-vid"); code != ExitOK || len(b.archive.uploads) != 0 {
		t.Fatalf("published without a confirmation: %d", code)
	}
	contains(t, out, "about the video vid", "Nothing was changed")
	b.prompt.lines = []string{"vid"}
	if code, out, _ = b.run("private", "publish", "youtube-vid"); code != ExitOK || len(b.archive.uploads) != 1 {
		t.Fatalf("publish: %d %s", code, out)
	}
	contains(t, out, "https://archive.org/details/youtube-vid")
	if has, _ := b.folder.Has(t.Context(), "youtube-vid"); has {
		t.Error("the copy is still there")
	}

	b.keep("youtube-vid2")
	b.prompt.lines = []string{""}
	if code, _, _ = b.run("private", "remove", "youtube-vid2"); code != ExitOK {
		t.Fatal(code)
	}
	if has, _ := b.folder.Has(t.Context(), "youtube-vid2"); !has {
		t.Error("deleted without an answer")
	}
	b.prompt.lines = []string{"youtube-vid2"}
	if code, _, _ = b.run("private", "remove", "youtube-vid2"); code != ExitOK {
		t.Fatal(code)
	}
	if has, _ := b.folder.Has(t.Context(), "youtube-vid2"); has {
		t.Error("not deleted")
	}
	code, _, errOut := b.run("private", "publish", "youtube-vid2")
	if code != ExitError || !strings.Contains(errOut, "no such video") {
		t.Errorf("unknown item: %d %s", code, errOut)
	}
}

func TestWithdrawAConfirmation(t *testing.T) {
	b := newAccessBench(t)
	b.keep("youtube-vid")
	b.prompt.lines = []string{"vid"}
	b.archive.fail = errors.New("archive.org is down")
	if code, _, _ := b.run("private", "publish", "youtube-vid"); code != ExitError || len(b.rules().Confirmations) != 1 {
		t.Fatalf("publish: exit %d, %+v", code, b.rules())
	}
	b.archive.fail = nil
	id := b.rules().Confirmations[0].ID
	_, out, _ := b.run("channels", "choices")
	contains(t, out, id, "This is about the video vid")
	_, out, _ = b.run("private", "list")
	contains(t, out, "may be published")
	_, out, _ = b.run("channels", "set", "all", "--members-only", "skip")
	contains(t, out, "all other channels: skip", "can still be published: 1", "choices withdraw <ID>")

	if code, _, errOut := b.run("channels", "choices", "withdraw", "nonsense"); code != ExitError || !strings.Contains(errOut, "no such confirmation") {
		t.Errorf("unknown: exit %d, %s", code, errOut)
	}
	code, out, errOut := b.run("channels", "choices", "withdraw", id)
	if code != ExitOK {
		t.Fatalf("withdraw: %s", errOut)
	}
	contains(t, out, "Withdrawn:", "video vid", "no longer published")
	_, out, _ = b.run("channels", "choices")
	contains(t, out, "(withdrawn ")
	if code, _, _ := b.run("private", "publish", "youtube-vid"); code == ExitOK || len(b.archive.uploads) != 0 {
		t.Errorf("published after the confirmation was withdrawn: exit %d", code)
	}
	if _, out, _ = b.run("channels", "set", "all", "--members-only", "skip"); strings.Contains(out, "still be published") {
		t.Errorf("speaks of withdrawn confirmations: %s", out)
	}
}

func TestWithdrawTheConfirmationOfAChannel(t *testing.T) {
	b := newAccessBench(t)
	b.prompt.lines = []string{accessChannel}
	if code, _, errOut := b.run("channels", "set", accessChannel, "--members-only", "publish"); code != ExitOK {
		t.Fatal(errOut)
	}
	_, out, _ := b.run("channels", "choices")
	contains(t, out, accessChannel+" (youtube.com): publish on archive.org")
	if code, _, errOut := b.run("channels", "choices", "withdraw", b.rules().Confirmations[0].ID); code != ExitOK {
		t.Fatal(errOut)
	}
	_, out, _ = b.run("channels", "choices")
	contains(t, out, accessChannel+" (youtube.com): keep on the server, do not publish")
}

func TestChoiceForAnotherSite(t *testing.T) {
	b := newAccessBench(t)
	_, out, _ := b.run("channels", "set", "vimeo.com/user1", "--members-only", "keep-private")
	contains(t, out, "user1 (vimeo.com)", "only if yt-dlp reports exactly this channel ID for the videos of vimeo.com")
	for _, known := range []string{"https://www.twitch.tv/Name/videos", accessChannel} {
		if _, out, _ = b.run("channels", "set", known, "--members-only", "keep-private"); strings.Contains(out, "Note:") || out == "" {
			t.Errorf("%s: %s", known, out)
		}
	}
	if !hasRule(b.rules(), "twitch.tv", "name") {
		t.Errorf("rules = %+v", b.rules().Rules)
	}
}

func TestJobsThatWaitForALoginSayWhatToDo(t *testing.T) {
	for kind, want := range map[string]string{
		"session_age": "yt2aorg sessions add", "session_login": "yt2aorg sessions add", "session_member": "--member", "session_unreadable": "secret.key",
	} {
		job := domain.Job{ID: "j1", URL: "https://www.example.test/a", State: domain.JobNeedsSession, Existing: true, ErrorKind: kind, ErrorMessage: "raw"}
		service := &fakeJobService{jobs: []domain.Job{job}, added: []domain.Job{job}}
		_, out, _ := runWith(t, jobsDeps("en", service), "jobs", "add", job.URL)
		contains(t, out, "job j1, which waits for a login", want, "starts by itself")
		_, out, _ = runWith(t, jobsDeps("en", service), "jobs", "show", "j1")
		contains(t, out, want)
	}
}

// The command in the hint can be used as it is: it names the website, and the Telegram
// user whose job waits. A login of the administrator would not help that job.
func TestLoginHintsAreCompleteCommands(t *testing.T) {
	for _, lang := range i18n.Supported() {
		for kind, want := range map[string]string{
			"session_age": " --age-verified", "session_login": "", "session_member": " --member", "age_restricted": " --age-verified",
		} {
			job := domain.Job{ID: "j1", URL: "https://www.example.test/a", State: domain.JobNeedsSession, ErrorKind: kind, UserID: 42}
			service := &fakeJobService{jobs: []domain.Job{job}}
			_, out, _ := runWith(t, jobsDeps(lang, service), "jobs", "show", "j1")
			contains(t, out, "yt2aorg sessions add cookies.txt --site example.test"+want+" --user 42")
			service.jobs[0].UserID = 0
			_, out, _ = runWith(t, jobsDeps(lang, service), "jobs", "show", "j1")
			if strings.Contains(out, "--user") {
				t.Errorf("%s, %s: a job of the administrator:\n%s", lang, kind, out)
			}
		}
	}
}

func TestAccessCommandsWithoutAnAssembly(t *testing.T) {
	for _, args := range [][]string{{"sessions", "list"}, {"private", "list"}, {"channels", "choices"}, {"channels", "set", accessChannel, "--members-only", "skip"}} {
		if code, _, errOut := runWith(t, Deps{}, args...); code != ExitError || !strings.Contains(errOut, "not available") {
			t.Errorf("%v: %d %s", args, code, errOut)
		}
	}
	broken := Deps{NewAccess: func(context.Context, config.Config, config.Paths) (*Access, error) { return nil, access.ErrSecretKey }}
	if code, _, errOut := runWith(t, broken, "sessions", "list"); code != ExitError || !strings.Contains(errOut, "secret.key") {
		t.Errorf("no key: %d %s", code, errOut)
	}
}

// TestEveryAccessHintIsTranslated covers the keys that are built at run time.
func TestEveryAccessHintIsTranslated(t *testing.T) {
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, err := range []error{
		domain.ErrKeptPrivate, domain.ErrPrivateContent, domain.ErrMembersOnly, &domain.SessionNeededError{},
		&domain.SessionNeededError{Need: domain.SessionNeed{AgeVerified: true}}, &domain.SessionNeededError{Need: domain.SessionNeed{Member: true}},
		&domain.SessionNeededError{RestsUntil: time.Now()}, &domain.SessionNeededError{Unreadable: true}, domain.ErrAccessUnclear, domain.ErrLoginExposed,
	} {
		keys = append(keys, hintKey(err))
	}
	for _, lang := range i18n.Supported() {
		for _, key := range keys {
			if text := bundle.T(lang, key, nil); key == "" || text == key {
				t.Errorf("%s: %q has no text", lang, key)
			}
		}
	}
}

func TestOldMembersFlagDecidesNothing(t *testing.T) {
	h := newHarness(t)
	if code := h.run("archive", vURL, "--include-members-only", "--dry-run"); code != ExitError && code != ExitOK {
		t.Fatalf("code = %d", code)
	}
	contains(t, h.stderr.String(), "--members-only")
}

// A list can be limited to the jobs that wait for a login, its totals name them, and
// their state has a name in every language.
func TestJobsListKnowsJobsThatWaitForALogin(t *testing.T) {
	t.Parallel()
	for lang, want := range map[string][]string{
		"en": {"Waiting for a login: 2.", "yt2aorg sessions add cookies.txt --site example.test --age-verified", "yt2aorg sessions add cookies.txt --site example.test --member", "\tneeds_session\t"},
		"hu": {"Bejelentkezésre vár: 2.", "yt2aorg sessions add cookies.txt --site example.test --age-verified", "yt2aorg sessions add cookies.txt --site example.test --member", "\tbejelentkezésre vár\t"},
	} {
		service := &countingJobs{
			fakeJobService: &fakeJobService{jobs: []domain.Job{
				{ID: "j", URL: "https://example.test/v", State: domain.JobNeedsSession, ErrorKind: "session_age"},
				{ID: "k", URL: "https://example.test/w", State: domain.JobNeedsSession, ErrorKind: "session_member"},
			}},
			stats: domain.JobStats{Total: 2, ByState: map[domain.JobState]int64{domain.JobNeedsSession: 2}},
		}
		code, out, errOut := runWith(t, queueDeps(lang, service), "jobs", "list", "--state", "needs_session")
		if code != ExitOK {
			t.Fatalf("code = %d, %s", code, errOut)
		}
		requireLines(t, lang, out, want)
		service.stats.ByState = map[domain.JobState]int64{domain.JobQueued: 2}
		_, out, _ = runWith(t, queueDeps(lang, service), "jobs", "list")
		requireLines(t, lang, out, nil, want[0][:12], "cli.jobs")
	}
	_, out, _ := runWith(t, queueDeps("en", &fakeJobService{}), "jobs", "list", "--help")
	requireLines(t, "en", out, []string{"needs_session"})
}

// The rules for closed videos have reasons of their own. A Hungarian user reads all
// of them in Hungarian, for a job and for a direct run.
func TestAccessReasonsAreHungarian(t *testing.T) {
	t.Parallel()
	member := domain.SessionNeed{Member: true}
	age := domain.SessionNeed{AgeVerified: true}
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	u := &ui{bundle: bundle, lang: "hu"}
	for want, err := range map[string]error{
		"korhatáros":         &domain.SessionNeededError{Site: "youtube.com", Need: age, Cause: domain.ErrAgeRestricted},
		"csak bejelentkezés": &domain.SessionNeededError{Site: "youtube.com", Cause: domain.ErrLoginRequired},
		"működő tagi":        &domain.SessionNeededError{Site: "youtube.com", Need: member, Cause: domain.ErrMembersOnly},
		"egy ideig pihen":    &domain.SessionNeededError{Site: "youtube.com", RestsUntil: time.Now()},
		"nem nyitható meg":   &domain.SessionNeededError{Site: "youtube.com", Unreadable: true},
		"privát mappájába":   domain.ErrKeptPrivate,
		"privát videó":       domain.ErrPrivateContent,
		"nem derült ki":      domain.ErrAccessUnclear,
		"más felhasználói":   domain.ErrLoginExposed,
	} {
		if text := u.reasonText(err); !strings.Contains(text, want) {
			t.Errorf("%v: %q, want %q", err, text, want)
		}
	}
}
