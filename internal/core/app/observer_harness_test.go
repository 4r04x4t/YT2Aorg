package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// observerJobs is an in-memory job store that follows the contract of
// ports.JobStore, including the change of kind of a job that is not running.
type observerJobs struct {
	ports.JobStore
	ports.LiveSegmentStore
	now       func() time.Time
	jobs      []*domain.Job
	recorded  map[string]bool
	cooldowns map[string]time.Time
}

func newObserverJobs(now func() time.Time) *observerJobs {
	return &observerJobs{now: now, recorded: map[string]bool{}, cooldowns: map[string]time.Time{}}
}

func (s *observerJobs) Enqueue(_ context.Context, job domain.Job) (domain.Job, error) {
	for _, existing := range s.jobs {
		if existing.URL != job.URL || !observedJobUnfinished(*existing) {
			continue
		}
		if recorded := existing.Kind == domain.JobLive && s.recorded[existing.ID]; !observedJobRunning(*existing) && !recorded {
			existing.Kind = job.Kind
		}
		found := *existing
		found.Existing = true
		return found, nil
	}
	job.ID = fmt.Sprintf("job-%03d", len(s.jobs)+1)
	job.State, job.CreatedAt, job.UpdatedAt = domain.JobQueued, s.now(), s.now()
	stored := job
	s.jobs = append(s.jobs, &stored)
	return job, nil
}

func (s *observerJobs) List(_ context.Context, filter domain.JobFilter, page domain.JobPage) ([]domain.Job, error) {
	var found []domain.Job
	for i := len(s.jobs) - 1; i >= 0; i-- {
		if strings.Contains(s.jobs[i].URL, filter.Query) {
			found = append(found, *s.jobs[i])
		}
	}
	return found[min(page.Offset, len(found)):], nil
}

func (s *observerJobs) find(id string) *domain.Job {
	for _, job := range s.jobs {
		if job.ID == id {
			return job
		}
	}
	return nil
}

// take leases the next due job. It is not called Lease, because the week
// simulation uses it in place of the queue's own method.
func (s *observerJobs) take() (domain.Job, bool) {
	for _, job := range s.jobs {
		if job.State == domain.JobQueued && !job.NotBefore.After(s.now()) {
			job.State, job.Attempts = domain.JobLeased, job.Attempts+1
			return *job, true
		}
	}
	return domain.Job{}, false
}

func (s *observerJobs) Complete(_ context.Context, job domain.Job) error {
	stored := s.find(job.ID)
	stored.State, stored.UpdatedAt = job.State, s.now()
	return nil
}

func (s *observerJobs) Defer(_ context.Context, job domain.Job, notBefore time.Time) error {
	stored := s.find(job.ID)
	stored.State, stored.NotBefore, stored.Attempts = domain.JobQueued, notBefore, stored.Attempts-1
	return nil
}

func (s *observerJobs) Retry(_ context.Context, id string, notBefore time.Time) error {
	job := s.find(id)
	if observedJobUnfinished(*job) && job.State != domain.JobBlocked {
		return domain.ErrJobNotFound
	}
	job.State, job.NotBefore, job.Attempts = domain.JobQueued, notBefore, 0
	return nil
}

func (s *observerJobs) RescheduleJob(_ context.Context, id string, notBefore time.Time) error {
	if job := s.find(id); job.State == domain.JobQueued && job.Attempts == 0 {
		job.NotBefore = notBefore
	}
	return nil
}

func (s *observerJobs) SaveLiveSegment(_ context.Context, segment domain.LiveSegment) error {
	s.recorded[segment.JobID] = true
	return nil
}

func (s *observerJobs) MarkLiveSegmentUploaded(context.Context, string, int, time.Time) error {
	return nil
}

func (s *observerJobs) ListLiveSegments(_ context.Context, id string) ([]domain.LiveSegment, error) {
	if !s.recorded[id] {
		return nil, nil
	}
	return []domain.LiveSegment{{JobID: id, Sequence: 1, UploadedAt: s.now()}}, nil
}

func (s *observerJobs) PauseSite(_ context.Context, site string, until time.Time) error {
	s.cooldowns[site] = until
	return nil
}

func (s *observerJobs) PausedUntil(_ context.Context, site string) (time.Time, bool, error) {
	until, ok := s.cooldowns[site]
	return until, ok, nil
}

// siteVideo is one video of the simulated site over time.
type siteVideo struct {
	id string
	// published is the date the feed shows; the video is listed from then on.
	published time.Time
	short     bool
	// size is the estimate a probe returns: 1000 bytes when 0, none when negative.
	// The daily limit counts it twice, for the download and the upload.
	size   int64
	length time.Duration // told once the video can be watched
	phases []sitePhase
}

// sitePhase says what a probe finds from a point in time on.
type sitePhase struct {
	from         time.Time
	live         string
	availability string
	start        time.Time
	err          error
}

func observedUpload(id string, published time.Time) *siteVideo {
	return &siteVideo{id: id, published: published, phases: []sitePhase{{from: published}}}
}

func observedURL(id string) string { return "https://www.youtube.com/watch?v=" + id }

// observerSite is the feed, the listings and the video pages of one channel.
type observerSite struct {
	now      func() time.Time
	videos   []*siteVideo
	sections map[string][]string
	// failing holds errors by listing address, by "feed" or by video ID.
	failing map[string]error
	// during runs inside a probe, as commands and shutdowns do; listing runs
	// inside a request for the feed or a section.
	during  func(id string)
	listing func()
	// title is what the feed calls the channel.
	title string

	probed, listed []string
	feedRequests   int
}

func (s *observerSite) video(id string) *siteVideo {
	for _, video := range s.videos {
		if video.id == id {
			return video
		}
	}
	return nil
}

func (s *observerSite) Fetch(ctx context.Context, _ domain.Channel, etag, _ string) (ports.ChannelFeedResult, error) {
	s.feedRequests++
	if s.listing != nil {
		s.listing()
	}
	if err := errors.Join(ctx.Err(), s.failing["feed"]); err != nil {
		return ports.ChannelFeedResult{}, err
	}
	result := ports.ChannelFeedResult{Title: s.title}
	for i := len(s.videos) - 1; i >= 0 && len(result.Items) < 15; i-- {
		video := s.videos[i]
		if video.published.After(s.now()) {
			continue
		}
		url := observedURL(video.id)
		if video.short {
			url = observerShortsURL + video.id
		}
		result.Items = append(result.Items, ports.ChannelFeedItem{
			ID: video.id, URL: url, Title: "Video " + video.id, PublishedAt: video.published,
		})
		result.ETag += video.id
	}
	if etag != "" && etag == result.ETag {
		return ports.ChannelFeedResult{ETag: etag, NotModified: true}, nil
	}
	return result, nil
}

func (s *observerSite) Entries(ctx context.Context, url string, _ domain.FetchOptions) ([]ports.Entry, error) {
	s.listed = append(s.listed, url)
	if s.listing != nil {
		s.listing()
	}
	if err := errors.Join(ctx.Err(), s.failing[url]); err != nil {
		if errors.Is(err, errSiteHangs) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return nil, err
	}
	var entries []ports.Entry
	for _, id := range s.sections[url] {
		entries = append(entries, ports.Entry{ID: id, Extractor: "youtube", URL: observedURL(id), Title: "Video " + id})
	}
	return entries, nil
}

var errSiteHangs = errors.New("the site never finishes its answer")

func (s *observerSite) Probe(ctx context.Context, url string, _ domain.FetchOptions) (domain.Info, error) {
	id := strings.TrimPrefix(url, observedURL(""))
	s.probed = append(s.probed, id)
	if s.during != nil {
		s.during(id)
	}
	if err := errors.Join(ctx.Err(), s.failing[id]); err != nil {
		if errors.Is(err, errSiteHangs) {
			<-ctx.Done()
			return domain.Info{}, ctx.Err()
		}
		return domain.Info{}, err
	}
	phase, video := sitePhase{}, s.video(id)
	for _, next := range video.phases {
		if !next.from.After(s.now()) {
			phase = next
		}
	}
	if phase.err != nil {
		return domain.Info{}, phase.err
	}
	info := domain.Info{
		ID: id, Extractor: "youtube", WebpageURL: url, Title: "Video " + id,
		LiveStatus: phase.live, Availability: phase.availability, Filesize: 1_000,
	}
	if info.Availability == "" {
		info.Availability = "public"
	}
	if !phase.start.IsZero() {
		info.ReleaseTimestamp = phase.start.Unix()
	}
	if phase.live == "is_live" { // as yt-dlp does
		info.Title += s.now().Format(" 2006-01-02 15:04")
	}
	if video.size != 0 {
		info.Filesize = max(video.size, 0)
	}
	if phase.live == "is_live" || phase.live == "is_upcoming" {
		info.Filesize = 0
	} else {
		info.Duration = video.length.Seconds()
	}
	return info, nil
}

// observerHarness watches one channel of the simulated site with a real channel
// store and a clock that only moves when told to.
type observerHarness struct {
	t        *testing.T
	now      time.Time
	store    *sqlstore.Store
	jobs     *observerJobs
	site     *observerSite
	archive  *fakeArchive
	observer *Observer
	channel  domain.Channel
}

func newObserverHarness(t *testing.T, configure func(*domain.Channel)) *observerHarness {
	t.Helper()
	h := &observerHarness{
		t: t, now: time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC),
		archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
	}
	clock := func() time.Time { return h.now }
	h.store = openDispatchStore(t, clock)
	h.jobs = newObserverJobs(clock)
	h.site = &observerSite{now: clock, sections: map[string][]string{}, failing: map[string]error{}}
	channel := observerChannel(h.now)
	channel.Options.Sections = []string{"videos", "shorts", "streams"}
	if configure != nil {
		configure(&channel)
	}
	if err := h.store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	h.channel = mustObserverChannel(t, h.store, channel.ID)
	h.observer = &Observer{
		Channels: h.store, Jobs: h.jobs, Feed: h.site, Resolver: h.site, Archive: h.archive, Archived: ArchivedVideos{Items: fakeItems{}}, Now: clock,
	}
	return h
}

// scan moves the clock and checks the channel, which is due by then.
func (h *observerHarness) scan(after time.Duration) ObserverReport {
	h.t.Helper()
	h.now = h.now.Add(after)
	h.site.probed = nil
	report := mustObserverScan(h.t, h.observer)
	if report.Checked != 1 {
		h.t.Fatalf("the channel was not checked at %s: next check %s", h.now, h.stored().NextCheck)
	}
	return report
}

// watch checks every step for a period, as the server does, and returns the
// number of requests about videos.
func (h *observerHarness) watch(period, step time.Duration) (requests int) {
	h.t.Helper()
	for until := h.now.Add(period); h.now.Before(until); {
		h.now = h.now.Add(step)
		h.site.probed = nil
		mustObserverScan(h.t, h.observer)
		requests += len(h.site.probed)
	}
	return requests
}

// change edits the settings as "channels set" does.
func (h *observerHarness) change(edit func(*domain.Channel)) {
	h.t.Helper()
	channel := h.stored()
	edit(&channel)
	if err := (&ChannelManager{Channels: h.store, Now: h.observer.Now}).Update(h.t.Context(), channel); err != nil {
		h.t.Fatal(err)
	}
}

// older adds videos that only the listing of a section shows, because the feed
// is full of newer ones.
func (h *observerHarness) older(section string, count int) {
	url := h.channel.URL + "/" + section
	for range count {
		id := fmt.Sprintf("older%06d", len(h.site.videos))
		h.site.videos = append(h.site.videos, &siteVideo{
			id: id, published: h.now.AddDate(10, 0, 0), phases: []sitePhase{{}},
		})
		h.site.sections[url] = append(h.site.sections[url], id)
	}
}

// jobsFor counts the jobs of the channel's own user for one video.
func (h *observerHarness) jobsFor(id string) (count int) {
	for _, job := range h.jobs.jobs {
		if job.URL == observedURL(id) && job.UserID == h.channel.UserID {
			count++
		}
	}
	return count
}

func (h *observerHarness) stored() domain.Channel {
	h.t.Helper()
	return mustObserverChannel(h.t, h.store, h.channel.ID)
}

func (h *observerHarness) state(id string) string {
	h.t.Helper()
	video, err := h.store.GetObservation(h.t.Context(), h.channel.ID, id)
	if err != nil {
		h.t.Fatalf("ledger entry of %s: %v", id, err)
	}
	return video.Availability
}

// summary lists every job as kind/state in the order of creation.
func (h *observerHarness) summary() string {
	parts := make([]string, len(h.jobs.jobs))
	for i, job := range h.jobs.jobs {
		parts[i] = string(job.Kind) + "/" + string(job.State)
	}
	return strings.Join(parts, " ")
}

func (h *observerHarness) wantJobs(want string) {
	h.t.Helper()
	if got := h.summary(); got != want {
		h.t.Fatalf("jobs at %s = %q, want %q", h.now.Format(time.DateTime), got, want)
	}
}

func (h *observerHarness) wantState(id, want string) {
	h.t.Helper()
	if got := h.state(id); got != want {
		h.t.Fatalf("state of %s at %s = %q, want %q", id, h.now.Format(time.DateTime), got, want)
	}
}
