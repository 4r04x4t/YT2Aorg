package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/privatestore"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// privateBench records a stream for members with a session that has access.
func privateBench(t *testing.T, mode domain.MembersMode) (*liveBench, *privatestore.Store, func() Result) {
	t.Helper()
	b := newLiveBench(t)
	folder := privatestore.New(filepath.Join(t.TempDir(), "private"))
	guard := &access.Guard{Sessions: b.store, Rules: b.store, Now: b.now}
	choices := &access.Choices{Store: b.store, Now: b.now}
	actor := access.Actor{Owner: domain.OwnerOf(0), Admin: true, Name: "local administrator", Interface: "cli"}
	target := access.Target{Site: "youtube.com", Channel: testChannel}
	var err error
	if mode == domain.MembersPublish {
		_, err = choices.Publish(t.Context(), actor, target, "en", choices.Statement("en", target))
	} else {
		err = choices.Choose(t.Context(), actor, target, mode)
	}
	if err != nil {
		t.Fatal(err)
	}
	b.fetch.CookiesFile = "/session/cookies.txt" // has access to everything
	return b, folder, func() Result {
		t.Helper()
		return keptRun(b, guard, folder, true)
	}
}

// keptRun is one run of the bench with a private folder. stored tells whether the
// job store gets the outcome.
func keptRun(b *liveBench, guard *access.Guard, folder *privatestore.Store, stored bool) Result {
	b.t.Helper()
	runner := b.runner()
	runner.Access, runner.Private = guard, folder
	report, err := runner.ArchiveMany(b.t.Context(), []string{liveURL}, Options{
		Fetch: b.fetch, Visit: guard.Visit(access.Visitor{Owner: domain.OwnerOf(7)}),
	})
	if err != nil {
		b.t.Fatal(err)
	}
	if stored && errors.Is(report.Results[0].Err, domain.ErrKeptPrivate) || stored && report.Results[0].Status == StatusDone {
		runner.OutcomeStored(b.t.Context())
	}
	return report.Results[0]
}

// The server is killed after everything is in the private folder and before the job
// store has the outcome. The stream is not recorded again, and nobody publishes it.
func TestKeptRecordingIsNotRepeated(t *testing.T) {
	for name, then := range map[string]siteAnswer{
		"open to everybody by now": membersStream("public", "was_live"),
		"video deleted":            refused(domain.ErrUnavailable),
	} {
		t.Run(name, func(t *testing.T) {
			b, folder, run := privateBench(t, domain.MembersKeepPrivate)
			guard := &access.Guard{Sessions: b.store, Rules: b.store, Now: b.now}
			b.site.then(membersStream("subscriber_only", "is_live"))
			b.recorder.plays(segments("one"))
			b.want(keptRun(b, guard, folder, false), StatusSkipped, domain.ErrKeptPrivate)
			if (&liveRun{dir: b.dir()}).cleaned() {
				t.Fatal("the work directory is gone before the outcome is stored")
			}
			b.site.then(then)
			b.want(run(), StatusSkipped, domain.ErrKeptPrivate)
			if n := len(b.recorder.requests); n != 1 || len(b.archive.calls) != 0 {
				t.Errorf("recorded %d times, calls of archive.org: %v", n, b.archive.calls)
			}
			b.wantCleaned()
		})
	}
}

func membersStream(availability, status string) siteAnswer {
	a := answer(availability, status)
	a.info.ChannelID = testChannel
	return a
}

// Like TestLedgerBehindTheDisk for footage that is kept: the private folder knows
// that it holds the segment.
func TestKeptLedgerBehindTheDisk(t *testing.T) {
	for name, tc := range map[string]struct {
		size   int64 // that the ledger knows
		status Status
		want   error
	}{
		"kept": {3, StatusSkipped, domain.ErrKeptPrivate}, "other size": {4, StatusFailed, nil},
	} {
		t.Run(name, func(t *testing.T) {
			b, folder, _ := privateBench(t, domain.MembersKeepPrivate)
			guard := &access.Guard{Sessions: b.store, Rules: b.store, Now: b.now}
			power := errors.New("power")
			b.site.then(membersStream("subscriber_only", "is_live"))
			b.recorder.plays(interrupted(power, "one"))
			b.want(keptRun(b, guard, folder, false), StatusFailed, power)
			segments1, err := b.store.ListLiveSegments(t.Context(), b.job.ID)
			if err != nil || len(segments1) != 1 {
				t.Fatalf("ledger = %v, %v", segments1, err)
			}
			b.store = openDispatchStore(t, b.now)
			segment := segments1[0]
			segment.UploadedAt, segment.Size = time.Time{}, tc.size
			if _, err := b.store.Enqueue(t.Context(), b.job); err != nil {
				t.Fatal(err)
			}
			if err := b.store.SaveLiveSegment(t.Context(), segment); err != nil {
				t.Fatal(err)
			}
			b.tries = 1
			b.recorder.plays(segments("two"))
			result := keptRun(b, guard, folder, true)
			if result.Status != tc.status || tc.want != nil && !errors.Is(result.Err, tc.want) {
				t.Errorf("result = %s, %v; want %s, %v", result.Status, result.Err, tc.status, tc.want)
			}
			if len(b.archive.calls) != 0 {
				t.Errorf("archive.org was contacted: %v", b.archive.calls)
			}
		})
	}
}

func TestLiveKeepsAStreamForMembers(t *testing.T) {
	b, folder, run := privateBench(t, domain.MembersKeepPrivate)
	stopped := errors.New("connection reset")
	b.site.then(membersStream("subscriber_only", "is_live"))
	b.recorder.plays(interrupted(stopped, "one"), endedWithChat("two"))
	b.want(run(), StatusFailed, stopped)
	if has, err := folder.Has(t.Context(), liveID); err != nil || has {
		t.Fatalf("half a recording counts as complete: %t, %v", has, err)
	}
	// The stream is opened later. The recording stays where it is.
	b.site.then(membersStream("public", "is_live"), membersStream("public", "was_live"))
	result := run()
	b.want(result, StatusSkipped, domain.ErrKeptPrivate)
	if result.ItemURL != "" {
		t.Errorf("the result names a public page: %s", result.ItemURL)
	}
	if len(b.archive.calls) != 0 {
		t.Fatalf("archive.org was contacted: %v", b.archive.calls)
	}
	kept, err := folder.Kept(t.Context(), liveID)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, file := range kept.Files {
		names[file.Name] = true
	}
	if !names[segmentName(1)] || !names[segmentName(2)] || len(names) < 3 {
		t.Errorf("files = %v, want both segments and the chat", names)
	}
	if kept.ChannelID != testChannel || kept.Availability != "subscriber_only" || kept.OwnerID != 7 || kept.Metadata.Get("title") == "" {
		t.Errorf("kept = %+v", kept)
	}
	b.wantCleaned()
}

func TestLivePublishesAConfirmedStreamForMembers(t *testing.T) {
	b, folder, run := privateBench(t, domain.MembersPublish)
	b.site.then(membersStream("subscriber_only", "is_live"))
	b.recorder.plays(segments("one"))
	b.want(run(), StatusDone, nil)
	b.wantArchived(map[string]string{segmentName(1): "one"})
	if has, _ := folder.Has(t.Context(), liveID); has {
		t.Error("a published stream was kept, too")
	}
}

func TestLiveDoesNotMixPublicAndPrivateFootage(t *testing.T) {
	b, folder, run := privateBench(t, domain.MembersKeepPrivate)
	b.site.then(membersStream("public", "is_live"), membersStream("public", "is_live"), membersStream("subscriber_only", "is_live"))
	b.recorder.plays(segments("one", "two"))
	b.want(run(), StatusBlocked, domain.ErrMembersOnly)
	b.wantArchived(map[string]string{segmentName(1): "one"})
	if has, _ := folder.Has(t.Context(), liveID); has {
		t.Error("part of a public recording went into the private folder")
	}
}

func TestLiveWithoutAPrivateFolder(t *testing.T) {
	b, _, _ := privateBench(t, domain.MembersKeepPrivate)
	b.site.then(membersStream("subscriber_only", "is_live"))
	runner := b.runner()
	runner.Access = &access.Guard{Sessions: b.store, Rules: b.store, Now: b.now}
	report, err := runner.ArchiveMany(t.Context(), []string{liveURL}, Options{Fetch: b.fetch})
	if err != nil {
		t.Fatal(err)
	}
	b.want(report.Results[0], StatusFailed, errNoPrivateFolder)
	if len(b.recorder.requests) != 0 || len(b.archive.calls) != 0 {
		t.Error("the stream was recorded or published")
	}
}

func TestLiveUsesTheSessionOfTheOwner(t *testing.T) {
	b := newLiveBench(t)
	sessions := &access.Sessions{Store: b.store, Box: openBox{}, Now: b.now}
	added, err := sessions.Add(t.Context(), domain.OwnerOf(7), access.NewSession{Site: "youtube.com", AgeVerified: true, Cookies: []byte(testCookies)})
	if err != nil {
		t.Fatal(err)
	}
	guard := &access.Guard{Sessions: b.store, Rules: b.store, Now: b.now}
	site := &guardedSite{fakeResolver: &fakeResolver{infos: map[string]domain.Info{liveURL: running().info}},
		names: func(ref domain.SessionRef) string { return ref.ID }, refuses: map[string]error{"": domain.ErrAgeRestricted}}
	b.recorder.plays(segments("one"))
	runner := b.runner()
	runner.Resolver, runner.Access = site, guard
	report, err := runner.ArchiveMany(t.Context(), []string{liveURL}, Options{Visit: guard.Visit(access.Visitor{Owner: domain.OwnerOf(7)})})
	if err != nil {
		t.Fatal(err)
	}
	b.want(report.Results[0], StatusDone, nil)
	if got := b.recorder.requests[0].Fetch.Session; got != added.Session.Ref() {
		t.Errorf("the recorder got session %+v", got)
	}

	other := newLiveBench(t)
	runner = other.runner()
	runner.Resolver, runner.Access = site, guard
	report, err = runner.ArchiveMany(t.Context(), []string{liveURL}, Options{Visit: guard.Visit(access.Visitor{Owner: domain.OwnerOf(8)})})
	if err != nil {
		t.Fatal(err)
	}
	other.want(report.Results[0], StatusBlocked, domain.ErrSessionNeeded)
}

// TestLiveKeepsFootageWithoutItsState: when only the file is missing that says
// who could see the footage, today's answer must not publish it.
func TestLiveKeepsFootageWithoutItsState(t *testing.T) {
	stopped := errors.New("connection reset")
	for name, finished := range map[string][]string{
		"a segment is in the private folder": {"one"}, "no segment was finished": nil,
	} {
		t.Run(name, func(t *testing.T) {
			b, folder, run := privateBench(t, domain.MembersKeepPrivate)
			b.site.then(membersStream("subscriber_only", "is_live"))
			b.recorder.plays(interrupted(stopped, finished...), endedWithChat("two"))
			b.want(run(), StatusFailed, stopped)
			b.leaveBehind("private leftover")
			if err := os.Remove(filepath.Join(b.dir(), liveStateFile)); err != nil {
				t.Fatal(err)
			}
			b.site.then(membersStream("public", "is_live"), membersStream("public", "was_live"))
			b.want(run(), StatusSkipped, domain.ErrKeptPrivate)
			if len(b.archive.calls) != 0 {
				t.Errorf("archive.org was contacted: %v", b.archive.calls)
			}
			if has, err := folder.Has(t.Context(), liveID); err != nil || !has {
				t.Errorf("the recording is not in the private folder: %v", err)
			}
		})
	}
}

// TestLiveIgnoresAnAbandonedPrivateRecording: a public stream is published, also
// when another job once began to keep it.
func TestLiveIgnoresAnAbandonedPrivateRecording(t *testing.T) {
	b, folder, run := privateBench(t, domain.MembersKeepPrivate)
	if err := folder.Recording(domain.KeptItem{Item: domain.Item{Identifier: liveID}}).Begin(t.Context()); err != nil {
		t.Fatal(err)
	}
	b.site.then(membersStream("public", "is_live"))
	b.recorder.plays(segments("one"))
	b.want(run(), StatusDone, nil)
	b.wantArchived(map[string]string{segmentName(1): "one"})
}

// turningSite is a site that does not say who may see a stream. After some
// answers it refuses visitors without a login.
type turningSite struct {
	*fakeResolver
	open  int
	asked []bool // whether there was a login
}

func (s *turningSite) Probe(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
	login := !fetch.Session.IsZero() || fetch.CookiesFile != ""
	s.asked = append(s.asked, login)
	if !login {
		if s.open == 0 {
			return domain.Info{}, domain.ErrMembersOnly
		}
		s.open--
	}
	return s.fakeResolver.Probe(ctx, url, fetch)
}

// TestLiveStopsWhenOnlySubscribersMayWatch: the login of a subscriber still sees
// the stream, and the site says nothing. What follows must not be published.
func TestLiveStopsWhenOnlySubscribersMayWatch(t *testing.T) {
	for _, tt := range []struct {
		name string
		mode domain.MembersMode
		file bool
	}{
		{"session", domain.MembersSkip, false}, {"session, kept", domain.MembersKeepPrivate, false},
		{"cookies file", domain.MembersSkip, true}, {"cookies file, kept", domain.MembersKeepPrivate, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b, folder, _ := privateBench(t, tt.mode)
			sessions := &access.Sessions{Store: b.store, Box: openBox{}, Now: b.now}
			if _, err := sessions.Add(t.Context(), domain.OwnerOf(7), access.NewSession{Site: "youtube.com", Member: true, Cookies: []byte(testCookies)}); err != nil {
				t.Fatal(err)
			}
			info := membersStream("", "is_live").info
			site := &turningSite{fakeResolver: &fakeResolver{infos: map[string]domain.Info{liveURL: info}}, open: 2}
			b.recorder.plays(segments("one", "two", "three"))
			runner := b.runner()
			runner.Resolver, runner.Private = site, folder
			runner.Access = &access.Guard{Sessions: b.store, Rules: b.store, Now: b.now}
			options := Options{Visit: runner.Access.Visit(access.Visitor{Owner: domain.OwnerOf(7)})}
			if tt.file {
				options.Fetch.CookiesFile = "/session/cookies.txt"
			}
			report, err := runner.ArchiveMany(t.Context(), []string{liveURL}, options)
			if err != nil {
				t.Fatal(err)
			}
			b.want(report.Results[0], StatusBlocked, domain.ErrMembersOnly)
			b.wantArchived(map[string]string{segmentName(1): "one"})
			if has, _ := folder.Has(t.Context(), liveID); has {
				t.Error("part of a public recording went into the private folder")
			}
			if !tt.file && !b.recorder.requests[0].Fetch.Session.IsZero() {
				t.Error("an open stream was recorded with the login")
			}
		})
	}
}
