package app

import (
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func anyMember(n *access.NewSession) { n.Member = true }

// enqueue adds another video of the same user and makes it the job of the bench.
func (b *accessBench) enqueue(user int64) {
	b.t.Helper()
	b.job = mustDispatchEnqueue(b.t, b.store, domain.Job{URL: video2URL, UserID: user, Options: domain.JobOptions{Collection: "c"}})
}

// The site refuses visitors without a login, and says nothing about who may see
// the video once they are logged in. Every attempt has to come to the same end.
func TestLaterAttemptsKnowTheRefusal(t *testing.T) {
	for _, refusal := range []error{domain.ErrMembersOnly, domain.ErrAccountsOnly, domain.ErrPrivateContent} {
		b := newAccessBench(t, "", 0)
		b.site.refuses[""] = refusal
		b.login("member", 7, anyMember)
		b.choose(domain.MembersKeepPrivate)
		b.site.downloadRefuses["member"] = errors.New("connection reset")
		job := b.run()
		b.want(job, domain.JobQueued, "unknown", 0)
		if job.Options.SeenAudience == "" || job.Options.Session == "" {
			t.Errorf("the job forgets what the site said: %+v", job.Options)
		}
		delete(b.site.downloadRefuses, "member")
		b.now = b.now.Add(2 * time.Hour)
		b.want(b.run(), domain.JobSkipped, "kept_private", 0)
	}
}

// A bot check hides whether the video is for everybody.
func TestVideoBehindABotCheckIsNotTakenForPublic(t *testing.T) {
	t.Run("kept", func(t *testing.T) {
		b := newAccessBench(t, "", 0)
		b.site.refuses[""] = domain.ErrBotCheck
		b.login("member", 7, anyMember)
		b.choose(domain.MembersKeepPrivate)
		b.want(b.run(), domain.JobSkipped, "kept_private", 0)
	})
	t.Run("nothing chosen", func(t *testing.T) {
		b := newAccessBench(t, "", 0)
		b.site.refuses[""] = domain.ErrBotCheck
		b.login("plain", 7, nil)
		job := b.run()
		b.want(job, domain.JobQueued, "bot_check", 0)
		if _, paused, err := b.store.PausedUntil(t.Context(), "youtube.com"); err != nil || !paused {
			t.Errorf("the site is not paused: %v", err)
		}
		// Later the site answers everybody, and the video turns out to be public.
		b.site.takeAsked()
		delete(b.site.refuses, "")
		b.now = b.now.Add(3 * time.Hour)
		b.want(b.run(), domain.JobDone, "", 1)
		if asked := b.site.takeAsked(); asked != "probe: download:" {
			t.Errorf("asked %q, want no login for a public video", asked)
		}
	})
}

// During the hour after a bot check the first request has a login already.
func TestRefusalIsSeenAlsoWhenTheFirstRequestHasALogin(t *testing.T) {
	b := newAccessBench(t, "public", 0)
	b.site.refuses[""] = domain.ErrBotCheck
	b.login("member", 7, anyMember)
	b.choose(domain.MembersKeepPrivate)
	b.want(b.run(), domain.JobDone, "", 1)
	b.site.takeAsked()

	info := b.resolver.infos[video2URL]
	info.ChannelID = testChannel
	info.Availability = ""
	b.resolver.infos[video2URL], b.downloader.infos[video2URL] = info, info
	b.site.refuses[""] = domain.ErrMembersOnly
	b.enqueue(7)
	b.want(b.run(), domain.JobSkipped, "kept_private", 1)
	if asked := b.site.takeAsked(); asked != "probe:member probe: download:member" {
		t.Errorf("asked %q", asked)
	}
}

// A login that is only spared for a while is no reason to ask the user for one.
func TestJobWaitsUntilALoginHasRested(t *testing.T) {
	b := newAccessBench(t, "public", 18)
	b.site.refuses[""], b.site.refuses["mine"] = domain.ErrAgeRestricted, domain.ErrAgeRestricted
	b.login("mine", 7, ageVerified)
	b.want(b.run(), domain.JobNeedsSession, "session_age", 0) // it does not help this one video

	delete(b.site.refuses, "mine")
	b.enqueue(7)
	job := b.run()
	b.want(job, domain.JobQueued, "session_rests", 0)
	listed, err := b.logins.List(t.Context(), domain.OwnerOf(7))
	if err != nil {
		t.Fatal(err)
	}
	if rested := listed[0].Health.RestUntil; !job.NotBefore.Equal(rested) || job.Attempts != 0 {
		t.Errorf("runs again %s after %d attempts, the login rests until %s", job.NotBefore, job.Attempts, rested)
	}
	if _, ok, err := b.store.Lease(t.Context(), "other", time.Minute, ports.LeaseFilter{}); ok || err != nil {
		t.Errorf("runs before the login has rested: %v", err)
	}
	b.now = job.NotBefore
	b.want(b.run(), domain.JobDone, "", 1)
}

func TestNewLoginAlsoWakesAJobThatWaitsForARest(t *testing.T) {
	b := newAccessBench(t, "public", 18)
	b.site.refuses[""], b.site.refuses["mine"] = domain.ErrAgeRestricted, domain.ErrAgeRestricted
	b.login("mine", 7, ageVerified)
	b.want(b.run(), domain.JobNeedsSession, "session_age", 0)
	b.enqueue(7)
	b.want(b.run(), domain.JobQueued, "session_rests", 0)
	if added := b.login("second", 7, ageVerified); added.Woken != 2 {
		t.Errorf("%d jobs go on, want both", added.Woken)
	}
	b.run()
	b.want(b.run(), domain.JobDone, "", 2)
}

// A job of one user never uses the login of another, and does not stand in the
// way of somebody who has one.
func TestSameLinkOfTwoUsers(t *testing.T) {
	b := newAccessBench(t, "public", 18)
	b.site.refuses[""] = domain.ErrAgeRestricted
	first := b.run()
	b.want(first, domain.JobNeedsSession, "session_age", 0)
	second, err := b.store.Enqueue(t.Context(), domain.Job{URL: videoURL, UserID: 0, Options: domain.JobOptions{Collection: "c"}})
	if err != nil || second.Existing || second.ID == first.ID || second.UserID != 0 {
		t.Fatalf("the second sender got %+v, %v", second, err)
	}
	b.job = second
	b.want(b.run(), domain.JobNeedsSession, "session_age", 0)
	if added := b.login("mine", 0, ageVerified); added.Woken != 1 {
		t.Errorf("%d jobs go on, want only the own one", added.Woken)
	}
	b.want(b.run(), domain.JobDone, "", 1)
	if waiting, err := b.store.Get(t.Context(), first.ID); err != nil || waiting.State != domain.JobNeedsSession || waiting.UserID != 7 {
		t.Errorf("the first job: %+v, %v", waiting, err)
	}
}

// A site that shows a video with the configured cookies but not without them,
// and gives no reason.
func TestUnclearVideoIsTriedAgainAndNotPublished(t *testing.T) {
	b := newAccessBench(t, "", 0)
	b.site.refuses[""] = errors.New("HTTP Error 500")
	b.login("mine", 7, nil)
	b.guard.Rules = b.store
	run := func() Result {
		t.Helper()
		visit := b.guard.Visit(access.Visitor{Owner: domain.OwnerOf(7), Session: b.sessionID("mine")})
		report, err := b.runner.ArchiveMany(t.Context(), []string{videoURL}, Options{Visit: visit, Collection: "c"})
		if err != nil {
			t.Fatal(err)
		}
		return report.Results[0]
	}
	if got := run(); got.Status != StatusFailed || !errors.Is(got.Err, domain.ErrAccessUnclear) || jobErrorKind(got.Err) != "access_unclear" ||
		len(b.archive.uploaded) != 0 {
		t.Errorf("got %s, %v with %d uploads", got.Status, got.Err, len(b.archive.uploaded))
	}
	delete(b.site.refuses, "")
	if got := run(); got.Status != StatusDone {
		t.Errorf("open to everybody: %s, %v", got.Status, got.Err)
	}
}

func (b *accessBench) sessionID(name string) string {
	b.t.Helper()
	found, err := b.logins.Find(b.t.Context(), domain.OwnerOf(7), name)
	if err != nil {
		b.t.Fatal(err)
	}
	return found.ID
}

func TestKindsOfAMissingLogin(t *testing.T) {
	until := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	for want, err := range map[string]error{
		"session_age":        &domain.SessionNeededError{Need: domain.SessionNeed{AgeVerified: true}},
		"session_rests":      &domain.SessionNeededError{Need: domain.SessionNeed{AgeVerified: true}, Login: "mine", RestsUntil: until},
		"session_unreadable": &domain.SessionNeededError{Need: domain.SessionNeed{AgeVerified: true}, Unreadable: true},
	} {
		if got := jobErrorKind(err); got != want {
			t.Errorf("%v: kind %q, want %q", err, got, want)
		}
	}
}
