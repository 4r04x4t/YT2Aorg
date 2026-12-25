package app

import (
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const closedVideo = "closed00001"

// closedChannel watches a channel with one video that the site shows only to
// some visitors.
type closedChannel struct {
	t        *testing.T
	now      time.Time
	store    *sqlstore.Store
	site     *guardedSite
	observer *Observer
	channel  domain.Channel
}

func newClosedChannel(t *testing.T, availability string, age int, refusal error) *closedChannel {
	t.Helper()
	c := &closedChannel{t: t, now: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return c.now }
	c.store = openDispatchStore(t, clock)
	c.channel = observerChannel(c.now)
	c.channel.UserID = 7
	if err := c.store.UpsertChannel(t.Context(), c.channel); err != nil {
		t.Fatal(err)
	}
	url := "https://www.youtube.com/watch?v=" + closedVideo
	c.site = &guardedSite{
		fakeResolver: observerResolver(map[string]domain.Info{url: {ID: closedVideo, Extractor: "youtube", WebpageURL: url, Duration: 600,
			Availability: availability, AgeLimit: age, ChannelID: c.channel.ID, FilesizeApprox: 100}}),
		refuses: map[string]error{"": refusal}, names: func(domain.SessionRef) string { return "session" },
	}
	c.observer = &Observer{
		Channels: c.store, Jobs: c.store, Resolver: c.site, Archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		Feed: &fakeChannelFeed{feeds: map[string]ports.ChannelFeedResult{
			c.channel.ID: {Items: []ports.ChannelFeedItem{{ID: closedVideo, URL: url, PublishedAt: c.now.Add(-time.Hour)}}},
		}},
		Archived: ArchivedVideos{Items: fakeItems{}},
		Access:   &access.Guard{Sessions: c.store, Rules: c.store, Now: clock}, Now: clock,
	}
	return c
}

func (c *closedChannel) login(owner int64) {
	c.t.Helper()
	sessions := &access.Sessions{Store: c.store, Box: openBox{}, Now: func() time.Time { return c.now }}
	if _, err := sessions.Add(c.t.Context(), domain.OwnerOf(owner), access.NewSession{
		Site: "youtube.com", AgeVerified: true, Member: true, Cookies: []byte(testCookies)}); err != nil {
		c.t.Fatal(err)
	}
}

func (c *closedChannel) keep() {
	c.t.Helper()
	choices := &access.Choices{Store: c.store, Now: func() time.Time { return c.now }}
	actor := access.Actor{Owner: domain.OwnerOf(0), Admin: true, Name: "local administrator", Interface: "cli"}
	if err := choices.Choose(c.t.Context(), actor, access.Target{Site: "youtube.com", Channel: c.channel.ID}, domain.MembersKeepPrivate); err != nil {
		c.t.Fatal(err)
	}
}

// scan runs the next check and returns the state of the video and its jobs.
func (c *closedChannel) scan() (state string, jobs []domain.Job) {
	c.t.Helper()
	c.now = c.now.Add(20 * time.Minute)
	mustObserverScan(c.t, c.observer)
	video, err := c.store.GetObservation(c.t.Context(), c.channel.ID, closedVideo)
	if err != nil {
		c.t.Fatal(err)
	}
	jobs, err = c.store.List(c.t.Context(), domain.JobFilter{}, domain.JobPage{})
	if err != nil {
		c.t.Fatal(err)
	}
	return video.Availability, jobs
}

func TestObserverAndClosedVideos(t *testing.T) {
	for _, tt := range []struct {
		name         string
		availability string
		age          int
		refusal      error
		prepare      func(*closedChannel)
		state        string
		jobs         int
		asked        string
	}{
		{"members, nothing chosen", "subscriber_only", 0, domain.ErrMembersOnly, func(c *closedChannel) { c.login(7) }, "subscriber_only", 0, "probe:"},
		{"members, kept", "subscriber_only", 0, domain.ErrMembersOnly, func(c *closedChannel) { c.login(7); c.keep() }, observerLoginState, 1, "probe: probe:session"},
		{"members, kept, no session", "subscriber_only", 0, domain.ErrMembersOnly, (*closedChannel).keep, "subscriber_only", 0, "probe:"},
		{"members, kept, session of another user", "subscriber_only", 0, domain.ErrMembersOnly, func(c *closedChannel) { c.login(8); c.keep() }, "subscriber_only", 0, "probe:"},
		{"members in the metadata, nothing chosen", "subscriber_only", 0, nil, func(c *closedChannel) { c.login(7) }, "subscriber_only", 0, "probe:"},
		{"age, no session", "public", 18, domain.ErrAgeRestricted, func(*closedChannel) {}, "needs_auth", 0, "probe:"},
		{"age", "public", 18, domain.ErrAgeRestricted, func(c *closedChannel) { c.login(7) }, "public", 1, "probe: probe:session"},
		{"login", "needs_auth", 0, domain.ErrLoginRequired, func(c *closedChannel) { c.login(7) }, observerLoginState, 1, "probe: probe:session"},
		{"unlisted", "unlisted", 0, nil, func(*closedChannel) {}, "unlisted", 1, "probe:"},
		{"unknown", "", 0, nil, func(*closedChannel) {}, "", 1, "probe:"},
		{"unknown with the configured cookies", "", 0, nil, func(c *closedChannel) { c.observer.Fetch.CookiesFile = "x" }, "", 1, "probe:file probe:"},
		{"only the configured cookies see it", "", 0, domain.ErrMembersOnly, func(c *closedChannel) { c.observer.Fetch.CookiesFile = "x" }, "subscriber_only", 0, "probe:file probe:"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClosedChannel(t, tt.availability, tt.age, tt.refusal)
			tt.prepare(c)
			state, jobs := c.scan()
			if state != tt.state || len(jobs) != tt.jobs {
				t.Errorf("state %q with %d jobs, want %q with %d", state, len(jobs), tt.state, tt.jobs)
			}
			if asked := c.site.takeAsked(); asked != tt.asked {
				t.Errorf("asked %q, want %q", asked, tt.asked)
			}
			if len(jobs) == 1 && (jobs[0].Options.Source != c.channel.ID || jobs[0].UserID != 7) {
				t.Errorf("job = %+v", jobs[0])
			}
		})
	}
}

func TestObserverLooksAgainWhenAVideoMayBeReachable(t *testing.T) {
	t.Parallel()
	c := newClosedChannel(t, "subscriber_only", 0, domain.ErrMembersOnly)
	c.scan()
	c.site.takeAsked()
	if _, jobs := c.scan(); len(jobs) != 0 || c.site.takeAsked() != "" {
		t.Fatal("a closed video is asked about at every check")
	}
	c.keep()
	c.login(7)
	if _, jobs := c.scan(); len(jobs) != 1 {
		t.Fatalf("%d jobs after the choice and the login, asked %q", len(jobs), c.site.takeAsked())
	}
	// The job kept the video. It is not queued again when it is looked at later.
	leased, ok, err := c.store.Lease(t.Context(), "w", time.Minute)
	if err != nil || !ok {
		t.Fatalf("lease: %t, %v", ok, err)
	}
	leased.State, leased.ErrorKind = domain.JobSkipped, keptPrivateKind
	if err := c.store.Complete(t.Context(), leased); err != nil {
		t.Fatal(err)
	}
	c.now = c.now.Add(3 * 24 * time.Hour)
	if _, jobs := c.scan(); len(jobs) != 1 || !strings.Contains(c.site.takeAsked(), "probe") {
		t.Errorf("%d jobs for a kept video", len(jobs))
	}
}

// failRecording lets the only job, a recording, fail after its first part was archived.
func (c *closedChannel) failRecording() {
	c.t.Helper()
	job, ok, err := c.store.Lease(c.t.Context(), "w", time.Minute)
	if err != nil || !ok {
		c.t.Fatalf("lease: %t, %v", ok, err)
	}
	segment := domain.LiveSegment{JobID: job.ID, Sequence: 1, Name: "s-000001.mkv", StartedAt: c.now, EndedAt: c.now}
	if err := c.store.SaveLiveSegment(c.t.Context(), segment); err != nil {
		c.t.Fatal(err)
	}
	if err := c.store.MarkLiveSegmentUploaded(c.t.Context(), job.ID, 1, c.now); err != nil {
		c.t.Fatal(err)
	}
	job.State = domain.JobFailed
	if err := c.store.Complete(c.t.Context(), job); err != nil {
		c.t.Fatal(err)
	}
}

// A recording failed, and by now only members can see the video. The channel keeps
// such videos, so its job gets one more try. When that fails too, the video is dealt
// with: it does not count as one that may become reachable.
func TestObserverEndsWithAClosedRecordingThatFailed(t *testing.T) {
	t.Parallel()
	c := newClosedChannel(t, "public", 0, nil)
	c.keep()
	c.login(7)
	url := "https://www.youtube.com/watch?v=" + closedVideo
	stream := c.site.fakeResolver.infos[url]
	stream.LiveStatus = "is_live"
	c.site.fakeResolver.infos[url] = stream
	if _, jobs := c.scan(); len(jobs) != 1 || jobs[0].Kind != domain.JobLive {
		t.Fatalf("jobs = %+v, want a recording", jobs)
	}
	c.failRecording()
	stream.LiveStatus, stream.Availability = "was_live", "subscriber_only"
	c.site.fakeResolver.infos[url], c.site.refuses[""] = stream, domain.ErrMembersOnly
	c.now = c.now.Add(time.Hour)
	if state, jobs := c.scan(); len(jobs) != 1 || jobs[0].State != domain.JobQueued || state != ports.ObservationLive {
		t.Fatalf("state %q, jobs %+v; want another try", state, jobs)
	}
	c.now = c.now.Add(time.Minute)
	c.failRecording()
	c.now = c.now.Add(time.Hour)
	if state, jobs := c.scan(); len(jobs) != 1 || jobs[0].State != domain.JobFailed || state != observerLoginState {
		t.Errorf("state %q, jobs %+v; want %q and the failed job", state, jobs, observerLoginState)
	}
}

// TestObserverIsNotStoppedByAWaitingJobOfSomebodyElse: that job waits for a login
// of another user, who may never add one.
func TestObserverIsNotStoppedByAWaitingJobOfSomebodyElse(t *testing.T) {
	t.Parallel()
	c := newClosedChannel(t, "public", 0, nil)
	link := "https://www.youtube.com/watch?v=" + closedVideo
	if _, err := c.store.Enqueue(t.Context(), domain.Job{URL: link, UserID: 8}); err != nil {
		t.Fatal(err)
	}
	theirs, _, err := c.store.Lease(t.Context(), "w", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	theirs.State, theirs.ErrorKind = domain.JobNeedsSession, "session_age"
	if err := c.store.Complete(t.Context(), theirs); err != nil {
		t.Fatal(err)
	}
	// It does not lend the channel its place in the daily limit either.
	c.channel.Options.DailyBytes, c.channel.DailyByteCount, c.channel.DailyDate = 250, 100, c.now.Format(time.DateOnly)
	if err := c.store.UpsertChannel(t.Context(), c.channel); err != nil {
		t.Fatal(err)
	}
	if _, jobs := c.scan(); len(jobs) != 1 {
		t.Fatalf("%d jobs although the daily limit is reached", len(jobs))
	}
	c.now = c.now.Add(24 * time.Hour)
	_, jobs := c.scan()
	if len(jobs) != 2 || jobs[0].UserID+jobs[1].UserID != 7+8 {
		t.Errorf("jobs = %+v, want one for the owner of the channel", jobs)
	}
}
