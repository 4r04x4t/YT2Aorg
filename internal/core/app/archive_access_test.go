package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/privatestore"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	testChannel = "UCaaaaaaaaaaaaaaaaaaaaaa"
	testCookies = "# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tlogin-secret\n.youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tsapisid-secret\n"
)

// guardedSite is a site that asks some visitors for a login. It answers by the
// name of the session, "file" for a cookies file, "" for a request without a
// login.
type guardedSite struct {
	*fakeResolver
	*fakeDownloader
	names func(domain.SessionRef) string

	mu sync.Mutex
	// refuses holds the error for each visitor. A visitor without an entry sees
	// the video.
	refuses map[string]error
	// downloadRefuses is the same for downloads.
	downloadRefuses map[string]error
	asked           []string
}

func (s *guardedSite) admit(kind string, refuses map[string]error, fetch domain.FetchOptions) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := ""
	switch {
	case !fetch.Session.IsZero():
		name = s.names(fetch.Session)
	case fetch.CookiesFile != "":
		name = "file"
	}
	s.asked = append(s.asked, kind+":"+name)
	return refuses[name]
}

func (s *guardedSite) Entries(ctx context.Context, url string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	if err := s.admit("list", s.refuses, fetch); err != nil {
		return nil, err
	}
	return s.fakeResolver.Entries(ctx, url, fetch)
}

func (s *guardedSite) Probe(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
	if err := s.admit("probe", s.refuses, fetch); err != nil {
		return domain.Info{}, err
	}
	return s.fakeResolver.Probe(ctx, url, fetch)
}

func (s *guardedSite) Download(ctx context.Context, url, dir string, fetch domain.FetchOptions) (ports.Download, error) {
	if err := s.admit("download", s.downloadRefuses, fetch); err != nil {
		return ports.Download{}, err
	}
	return s.fakeDownloader.Download(ctx, url, dir, fetch)
}

func (s *guardedSite) takeAsked() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	asked := strings.Join(s.asked, " ")
	s.asked = nil
	return asked
}

// accessBench runs queued jobs with a real store, real sessions and a real
// private folder.
type accessBench struct {
	*env
	t       *testing.T
	now     time.Time
	store   *sqlstore.Store
	site    *guardedSite
	folder  *privatestore.Store
	logins  *access.Sessions
	choices *access.Choices
	guard   *access.Guard
	job     domain.Job
	runner  *Archiver
}

// openBox stands for the encryption, which has tests of its own.
type openBox struct{}

func (openBox) Seal(plain []byte) (string, error)  { return string(plain), nil }
func (openBox) Open(sealed string) ([]byte, error) { return []byte(sealed), nil }

func newAccessBench(t *testing.T, availability string, age int) *accessBench {
	t.Helper()
	b := &accessBench{env: newEnv(), t: t, now: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return b.now }
	b.store = openDispatchStore(t, clock)
	setInfo(b.env, func(info *domain.Info) {
		info.Availability, info.AgeLimit, info.ChannelID, info.Channel = availability, age, testChannel, "Name"
	})
	b.site = &guardedSite{fakeResolver: b.resolver, fakeDownloader: b.downloader, refuses: map[string]error{},
		downloadRefuses: map[string]error{}, names: func(ref domain.SessionRef) string {
			stored, err := b.store.LoadSession(t.Context(), ref)
			if err != nil {
				t.Error(err)
			}
			return stored.Name
		}}
	b.logins = &access.Sessions{Store: b.store, Box: openBox{}, Waiters: b.store, Now: clock}
	b.choices = &access.Choices{Store: b.store, Now: clock}
	b.guard = &access.Guard{Sessions: b.store, Rules: b.store, Now: clock, OnErr: func(err error) { t.Error(err) }}
	b.folder = privatestore.New(filepath.Join(t.TempDir(), "private"))
	b.runner = b.archiver(t)
	b.runner.Resolver, b.runner.Downloader = b.site, b.site
	b.runner.Access, b.runner.Private = b.guard, b.folder
	b.job = mustDispatchEnqueue(t, b.store, domain.Job{URL: videoURL, UserID: 7, Options: domain.JobOptions{Collection: "c"}})
	return b
}

func (b *accessBench) login(name string, owner int64, change func(*access.NewSession)) access.Added {
	b.t.Helper()
	input := access.NewSession{Site: "youtube.com", Name: name, Cookies: []byte(testCookies)}
	if change != nil {
		change(&input)
	}
	added, err := b.logins.Add(b.t.Context(), domain.OwnerOf(owner), input)
	if err != nil {
		b.t.Fatal(err)
	}
	return added
}

func (b *accessBench) admin() access.Actor {
	return access.Actor{Owner: domain.OwnerOf(0), Admin: true, Name: "local administrator", Interface: "cli"}
}

func (b *accessBench) choose(mode domain.MembersMode) {
	b.t.Helper()
	target := access.Target{Site: "youtube.com", Channel: testChannel}
	var err error
	if mode == domain.MembersPublish {
		_, err = b.choices.Publish(b.t.Context(), b.admin(), target, "en", b.choices.Statement("en", target))
	} else {
		err = b.choices.Choose(b.t.Context(), b.admin(), target, mode)
	}
	if err != nil {
		b.t.Fatal(err)
	}
}

// run dispatches the job once and returns it as it was stored.
func (b *accessBench) run() domain.Job {
	b.t.Helper()
	d := Dispatcher{
		Store: b.store, Owner: "worker", Access: b.guard, Now: func() time.Time { return b.now },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return b.runner, nil },
	}
	handled, err := d.DispatchNext(b.t.Context())
	if err != nil || !handled {
		b.t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
	stored, err := b.store.Get(b.t.Context(), b.job.ID)
	if err != nil {
		b.t.Fatal(err)
	}
	return stored
}

func (b *accessBench) want(job domain.Job, state domain.JobState, kind string, uploads int) {
	b.t.Helper()
	if job.State != state || job.ErrorKind != kind || len(b.archive.uploaded) != uploads {
		b.t.Fatalf("job %s (%s: %s) with %d uploads; want %s (%s) with %d", job.State, job.ErrorKind, job.ErrorMessage,
			len(b.archive.uploaded), state, kind, uploads)
	}
}

func ageVerified(n *access.NewSession) { n.AgeVerified = true }
func member(n *access.NewSession)      { n.Member, n.Channels = true, []string{testChannel} }

func TestAgeRestrictedJobWaitsForASession(t *testing.T) {
	b := newAccessBench(t, "public", 18)
	b.site.refuses[""] = domain.ErrAgeRestricted
	b.login("other user", 8, ageVerified)
	b.want(b.run(), domain.JobNeedsSession, "session_age", 0)
	if asked := b.site.takeAsked(); asked != "probe:" {
		t.Errorf("asked %q", asked)
	}
	if added := b.login("mine", 7, ageVerified); added.Woken != 1 {
		t.Errorf("%d jobs go on", added.Woken)
	}
	job := b.run()
	b.want(job, domain.JobDone, "", 1)
	if asked := b.site.takeAsked(); asked != "probe: probe:mine download:mine" {
		t.Errorf("asked %q", asked)
	}
	if text := job.ErrorMessage + job.ItemURL; strings.Contains(text, "secret") {
		t.Errorf("the job repeats a cookie: %q", text)
	}
}

func TestMembersOnlyJobIsKeptAndThenPublished(t *testing.T) {
	b := newAccessBench(t, "subscriber_only", 0)
	b.site.refuses[""] = domain.ErrMembersOnly
	b.login("member", 7, member)
	b.choose(domain.MembersKeepPrivate)
	job := b.run()
	b.want(job, domain.JobSkipped, "kept_private", 0)
	if job.ItemURL != "" {
		t.Errorf("the job names a public page: %s", job.ItemURL)
	}
	kept := b.wantKept()

	downloads := len(b.downloader.downloaded)
	if err := b.store.Retry(t.Context(), b.job.ID, b.now); err != nil {
		t.Fatal(err)
	}
	b.want(b.run(), domain.JobSkipped, "kept_private", 0)
	if len(b.downloader.downloaded) != downloads {
		t.Error("a kept video was downloaded again")
	}

	desk := &access.Kept{Folder: b.folder, Rules: b.store, Archive: b.archive}
	if _, err := desk.Publish(t.Context(), b.admin(), kept.Identifier); !errors.Is(err, access.ErrConfirmationNeeded) || len(b.archive.uploaded) != 0 {
		t.Fatalf("published without a confirmation: %v", err)
	}
	b.choose(domain.MembersPublish)
	if _, err := desk.Publish(t.Context(), b.admin(), kept.Identifier); err != nil || len(b.archive.uploaded) != 1 {
		t.Fatalf("publish: %v, %d uploads", err, len(b.archive.uploaded))
	}
	if b.archive.infoAtUpload[kept.Identifier] != `{"scrubbed":true}` {
		t.Error("the published info.json is not the cleaned one")
	}
	if has, _ := b.folder.Has(t.Context(), kept.Identifier); has {
		t.Error("the item is still in the private folder")
	}
}

// wantKept checks the video in the private folder and returns its item.
func (b *accessBench) wantKept() domain.KeptItem {
	t := b.t
	t.Helper()
	kept, err := b.folder.Kept(t.Context(), "youtube-aaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	if kept.ChannelID != testChannel || kept.OwnerID != 7 || kept.Availability != "subscriber_only" || len(kept.Files) != 2 ||
		kept.Metadata.Get("collection") != "c" || kept.URL != videoURL {
		t.Errorf("kept %+v", kept)
	}
	for _, file := range kept.Files {
		raw, err := os.ReadFile(file.Path) // #nosec G304 -- a file of this test
		if err != nil || strings.HasSuffix(file.Name, ".json") && string(raw) != `{"scrubbed":true}` {
			t.Errorf("%s: %q, %v", file.Name, raw, err)
		}
	}
	return kept
}

func TestMembersOnlyJob(t *testing.T) {
	t.Run("nothing chosen", func(t *testing.T) {
		b := newAccessBench(t, "subscriber_only", 0)
		b.site.refuses[""] = domain.ErrMembersOnly
		b.login("member", 7, member)
		b.want(b.run(), domain.JobSkipped, "members_only", 0)
		if asked := b.site.takeAsked(); asked != "probe:" {
			t.Errorf("asked %q; nobody wanted the account to be used", asked)
		}
	})
	t.Run("confirmed", func(t *testing.T) {
		b := newAccessBench(t, "subscriber_only", 0)
		b.site.refuses[""] = domain.ErrMembersOnly
		b.login("member", 7, member)
		b.choose(domain.MembersPublish)
		b.want(b.run(), domain.JobDone, "", 1)
		if has, _ := b.folder.Has(t.Context(), "youtube-aaaaaaaaaaa"); has {
			t.Error("a published video was kept, too")
		}
	})
	t.Run("confirmation withdrawn before the retry", func(t *testing.T) {
		b := newAccessBench(t, "subscriber_only", 0)
		b.site.refuses[""] = domain.ErrMembersOnly
		b.login("member", 7, member)
		b.choose(domain.MembersPublish)
		b.archive.uploadErr = errors.New("archive.org is down")
		b.want(b.run(), domain.JobQueued, "unknown", 0)
		b.archive.uploadErr = nil
		b.choose(domain.MembersKeepPrivate)
		b.now = b.now.Add(time.Hour)
		b.want(b.run(), domain.JobSkipped, "kept_private", 0)
	})
	t.Run("no session", func(t *testing.T) {
		b := newAccessBench(t, "subscriber_only", 0)
		b.site.refuses[""] = domain.ErrMembersOnly
		b.choose(domain.MembersKeepPrivate)
		b.want(b.run(), domain.JobNeedsSession, "session_member", 0)
	})
	t.Run("no private folder", func(t *testing.T) {
		b := newAccessBench(t, "subscriber_only", 0)
		b.site.refuses[""] = domain.ErrMembersOnly
		b.login("member", 7, member)
		b.choose(domain.MembersKeepPrivate)
		b.runner.Private = nil
		b.want(b.run(), domain.JobQueued, "unknown", 0)
		if len(b.downloader.downloaded) != 0 {
			t.Error("the video was downloaded although it can go nowhere")
		}
	})
	t.Run("closed during the download", func(t *testing.T) {
		b := newAccessBench(t, "public", 0)
		info := b.downloader.infos[videoURL]
		info.Availability = "subscriber_only"
		b.downloader.infos[videoURL] = info
		b.want(b.run(), domain.JobSkipped, "members_only", 0)
	})
	t.Run("public when it was captured", func(t *testing.T) {
		b := newAccessBench(t, "subscriber_only", 0)
		b.login("member", 7, member)
		b.choose(domain.MembersKeepPrivate)
		b.site.refuses[""] = domain.ErrMembersOnly
		info := b.downloader.infos[videoURL]
		info.Availability = "public"
		b.downloader.infos[videoURL] = info
		b.want(b.run(), domain.JobDone, "", 1)
	})
}

func TestBotCheckIsAnsweredOnceWithASession(t *testing.T) {
	b := newAccessBench(t, "public", 0)
	b.site.refuses[""], b.site.refuses["mine"] = domain.ErrBotCheck, domain.ErrBotCheck
	b.login("mine", 7, nil)
	job := b.run()
	b.want(job, domain.JobQueued, "bot_check", 0)
	if asked := b.site.takeAsked(); asked != "probe: probe:mine" {
		t.Errorf("asked %q", asked)
	}
	if !job.Options.BotChecked || job.Options.Session != "" || !job.NotBefore.After(b.now) {
		t.Errorf("job = %+v", job)
	}
	if until, paused, err := b.store.PausedUntil(t.Context(), "youtube.com"); err != nil || !paused || !until.After(b.now) {
		t.Errorf("the site is not paused: %s, %v", until, err)
	}

	b.now = b.now.Add(26 * time.Hour) // the site and the session have rested
	if job = b.run(); job.State != domain.JobQueued {
		t.Errorf("state = %s", job.State)
	}
	if asked := b.site.takeAsked(); asked != "probe:" {
		t.Errorf("the second attempt asked %q, but the retry was used up", asked)
	}

	b.site.refuses = map[string]error{}
	b.now = b.now.Add(26 * time.Hour)
	b.want(b.run(), domain.JobDone, "", 1)
}

func TestLaterAttemptsStartWithTheSessionThatWorked(t *testing.T) {
	b := newAccessBench(t, "public", 0)
	b.site.refuses[""] = domain.ErrBotCheck
	b.archive.uploadErr = errors.New("archive.org is down")
	b.login("mine", 7, nil)
	job := b.run()
	b.want(job, domain.JobQueued, "unknown", 0)
	if job.Options.Session == "" || !job.Options.BotChecked {
		t.Errorf("options = %+v", job.Options)
	}
	b.site.takeAsked()
	b.archive.uploadErr = nil
	b.now = b.now.Add(2 * time.Hour)
	b.want(b.run(), domain.JobDone, "", 1)
	if asked := b.site.takeAsked(); asked != "probe:mine download:mine" {
		t.Errorf("asked %q", asked)
	}
}

func TestBotCheckDuringTheDownloadSparesTheSession(t *testing.T) {
	b := newAccessBench(t, "public", 18)
	b.site.refuses[""], b.site.downloadRefuses["mine"] = domain.ErrAgeRestricted, domain.ErrBotCheck
	b.login("mine", 7, ageVerified)
	b.want(b.run(), domain.JobQueued, "bot_check", 0)
	listed, err := b.logins.List(t.Context(), domain.OwnerOf(7))
	if err != nil || listed[0].Health.Problem != domain.SessionRests {
		t.Errorf("health = %+v, %v", listed, err)
	}
}

func TestDirectRunWithoutAVisit(t *testing.T) {
	b := newAccessBench(t, "public", 0)
	b.login("mine", 7, nil)
	b.login("local", 0, nil)
	b.site.refuses[""] = domain.ErrBotCheck
	report, err := b.runner.ArchiveMany(t.Context(), []string{videoURL}, Options{})
	if err != nil || !errors.Is(report.Results[0].Err, domain.ErrBotCheck) {
		t.Errorf("report = %+v, %v", report, err)
	}
	if asked := b.site.takeAsked(); asked != "probe:" {
		t.Errorf("asked %q; a run for nobody may use no session", asked)
	}
	report, err = b.runner.ArchiveMany(t.Context(), []string{videoURL},
		Options{Visit: b.guard.Visit(access.Visitor{Owner: domain.OwnerOf(0)})})
	if err != nil || report.Results[0].Status != StatusDone {
		t.Errorf("report = %+v, %v", report, err)
	}
}

func TestSubmitQueuesAVideoThatNeedsASession(t *testing.T) {
	b := newAccessBench(t, "public", 18)
	b.site.refuses[""] = domain.ErrAgeRestricted
	submitter := JobSubmitter{Store: b.store, Resolver: b.site, Access: b.guard}
	jobs, err := submitter.Submit(t.Context(), []string{video2URL}, Options{}, 7, 0)
	if err != nil || len(jobs) != 1 || jobs[0].Kind != domain.JobVideo {
		t.Fatalf("jobs = %+v, %v", jobs, err)
	}
	b.login("mine", 7, ageVerified)
	b.site.takeAsked()
	if _, err := submitter.Submit(t.Context(), []string{videoURL}, Options{}, 7, 0); err != nil {
		t.Fatal(err)
	}
	if asked := b.site.takeAsked(); !slices.Contains(strings.Fields(asked), "probe:mine") {
		t.Errorf("asked %q", asked)
	}
}
