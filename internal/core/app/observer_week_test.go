package app

import (
	"context"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// TestObserverWeekOfABusyChannel runs a week of hourly checks, with uploads
// at any hour, more of them on some days than the daily limit allows, a
// scheduled stream that is moved, a surprise stream whose recording fails, a
// bot check and a feed outage. The server restarts between checks and in the
// middle of some. Every video must reach the archive exactly once.
func TestObserverWeekOfABusyChannel(t *testing.T) {
	t.Parallel()

	t.Run("contract", func(t *testing.T) {
		t.Parallel()
		week := newObserverWeek(t)
		week.jobs = newObserverJobs(week.clock)
		week.run()
	})
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		week := newObserverWeek(t)
		if !queueChangesKind(t) {
			t.Skip("this queue does not turn a waiting live job into a video job yet")
		}
		week.jobs = week.store
		week.durable = true
		week.run()
	})
}

func queueChangesKind(t *testing.T) bool {
	t.Helper()
	store := openDispatchStore(t, time.Now)
	mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/", Kind: domain.JobLive})
	return mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/", Kind: domain.JobVideo}).Kind == domain.JobVideo
}

// weekJobs is what the simulated worker needs besides the queue itself.
type weekJobs interface {
	ports.JobStore
	ports.LiveSegmentStore
}

type observerWeek struct {
	t         *testing.T
	now       time.Time
	path      string
	store     *sqlstore.Store
	jobs      weekJobs
	durable   bool
	site      *observerSite
	archive   *fakeArchive
	uploads   map[string]int
	recording map[string]domain.Job
	probes    int
}

const (
	weekLimit    = 6
	surpriseID   = "surprise001"
	checksPerDay = 24
)

func (w *observerWeek) clock() time.Time { return w.now }

func newObserverWeek(t *testing.T) *observerWeek {
	t.Helper()
	w := &observerWeek{
		t: t, now: time.Date(2026, time.December, 7, 0, 0, 0, 0, time.UTC),
		path:    filepath.Join(t.TempDir(), "week.sqlite"),
		archive: &fakeArchive{existing: map[string]domain.ExistingItem{}},
		uploads: map[string]int{}, recording: map[string]domain.Job{},
	}
	w.site = &observerSite{now: w.clock, sections: map[string][]string{}, failing: map[string]error{}}
	begin, random := w.now, rand.New(rand.NewPCG(7, 1)) // #nosec G404 -- a repeatable test, not a secret
	for day := range 7 {
		for i := range 3 + random.IntN(7) {
			at := begin.Add(time.Duration(day*24*60+random.IntN(24*60)) * time.Minute)
			w.site.videos = append(w.site.videos, observedUpload(fmt.Sprintf("day%dvid%04d", day, i), at))
		}
	}
	w.site.videos = append(w.site.videos,
		observedStream(begin.Add(30*time.Hour), begin.Add(68*time.Hour)),
		&siteVideo{id: surpriseID, published: begin.Add(100*time.Hour + 7*time.Minute), phases: []sitePhase{
			{from: begin.Add(100*time.Hour + 7*time.Minute), live: "is_live"},
			{from: begin.Add(103 * time.Hour), live: "post_live"},
			{from: begin.Add(105 * time.Hour), live: "was_live"},
		}})
	sortSiteVideos(w.site.videos)
	w.open()
	channel := observerChannel(w.now)
	channel.Options.Sections = []string{"videos", "shorts", "streams"}
	channel.Options.DailyVideos = weekLimit
	if err := w.store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.store.Close() })
	return w
}

func sortSiteVideos(videos []*siteVideo) {
	for i := range videos {
		for j := i; j > 0 && videos[j].published.Before(videos[j-1].published); j-- {
			videos[j], videos[j-1] = videos[j-1], videos[j]
		}
	}
}

func (w *observerWeek) open() {
	w.t.Helper()
	store, err := sqlstore.Open(w.t.Context(), w.path, sqlstore.WithNow(w.clock), sqlstore.WithoutFlush())
	if err != nil {
		w.t.Fatal(err)
	}
	w.store = store
	if w.durable {
		w.jobs = store
	}
}

func (w *observerWeek) run() {
	w.t.Helper()
	for check := range 7*checksPerDay + 36 {
		if check > 0 {
			w.now = w.now.Add(time.Hour)
		}
		if check > 7*checksPerDay { // three more days to work off the backlog
			w.now = w.now.Add(time.Hour)
		}
		w.disturb(check)
		if check%12 == 0 {
			if err := w.store.Close(); err != nil {
				w.t.Fatal(err)
			}
			w.open()
		}
		// A new observer remembers nothing but what is stored.
		observer := Observer{
			Channels: w.store, Jobs: w.jobs, Feed: w.site, Resolver: w.site, Archive: w.archive, Archived: ArchivedVideos{Items: fakeItems{}}, Now: w.clock,
		}
		ctx, stop := context.WithCancel(w.t.Context())
		switch check % 9 {
		case 4:
			w.site.listing = stop
		case 7:
			w.site.during = func(string) { stop() }
		}
		_, err := observer.Scan(ctx)
		stop()
		w.site.listing, w.site.during = nil, nil
		if err != nil && len(w.site.failing) == 0 {
			w.t.Fatalf("scan at %s: %v", w.now, err)
		}
		w.probes += len(w.site.probed)
		w.site.probed = nil
		w.work()
	}
	w.verify()
}

// disturb changes the site at fixed points of the week.
func (w *observerWeek) disturb(check int) {
	switch check {
	case 50: // the stream is moved to two hours earlier
		moved := observedStream(w.site.video(observedStreamID).published, w.now.Add(16*time.Hour))
		w.site.video(observedStreamID).phases = moved.phases
	case 4 * checksPerDay:
		for _, video := range w.site.videos {
			w.site.failing[video.id] = domain.ErrBotCheck
		}
	case 4*checksPerDay + 5:
		clear(w.site.failing)
	case 6 * checksPerDay:
		w.site.failing["feed"] = domain.ErrIncompleteDownload
	case 6*checksPerDay + 8:
		clear(w.site.failing)
	}
}

// work runs every job that is due, as the dispatcher would.
func (w *observerWeek) work() {
	w.t.Helper()
	for id, job := range w.recording {
		if w.phase(id).live != "is_live" {
			w.archived(id)
			segment := domain.LiveSegment{JobID: job.ID, Sequence: 1, Name: "one", StartedAt: w.now, EndedAt: w.now}
			w.must(w.jobs.SaveLiveSegment(w.t.Context(), segment))
			w.must(w.jobs.MarkLiveSegmentUploaded(w.t.Context(), job.ID, 1, w.now))
			w.complete(job, domain.JobDone)
			delete(w.recording, id)
		}
	}
	for {
		job, ok := w.take()
		if !ok {
			return
		}
		id := job.URL[len(observedURL("")):]
		phase := w.phase(id)
		switch {
		case job.Kind == domain.JobVideo && (phase.live == "" || phase.live == "was_live"):
			w.archived(id)
			w.complete(job, domain.JobDone)
		case job.Kind == domain.JobVideo:
			w.t.Fatalf("a video job was created for %s while it is %s", id, phase.live)
		case phase.live == "is_upcoming":
			w.must(w.jobs.Defer(w.t.Context(), job, phase.start))
		case phase.live == "is_live" && id != surpriseID:
			w.recording[id] = job
		default:
			w.complete(job, domain.JobFailed)
		}
	}
}

func (w *observerWeek) take() (domain.Job, bool) {
	w.t.Helper()
	if jobs, ok := w.jobs.(*observerJobs); ok {
		return jobs.take()
	}
	job, ok, err := w.jobs.Lease(w.t.Context(), "worker", 30*24*time.Hour)
	w.must(err)
	return job, ok
}

func (w *observerWeek) complete(job domain.Job, state domain.JobState) {
	w.t.Helper()
	job.State = state
	w.must(w.jobs.Complete(w.t.Context(), job))
}

func (w *observerWeek) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *observerWeek) phase(id string) sitePhase {
	var phase sitePhase
	for _, next := range w.site.video(id).phases {
		if !next.from.After(w.now) {
			phase = next
		}
	}
	return phase
}

func (w *observerWeek) archived(id string) {
	w.uploads[id]++
	w.archive.existing["youtube-"+id] = domain.ExistingItem{Identifier: "youtube-" + id, HasMedia: true}
}

func (w *observerWeek) verify() {
	w.t.Helper()
	for _, video := range w.site.videos {
		if w.uploads[video.id] != 1 {
			w.t.Errorf("%s, published %s, was archived %d times",
				video.id, video.published.Format(time.DateTime), w.uploads[video.id])
		}
	}
	jobs, err := w.jobs.List(w.t.Context(), domain.JobFilter{}, domain.JobPage{Limit: 200})
	w.must(err)
	kinds, perDay := map[string]string{}, map[string]int{}
	for _, job := range jobs {
		id := job.URL[len(observedURL("")):]
		kinds[id] = string(job.Kind) + "/" + string(job.State) + " " + kinds[id]
		perDay[job.CreatedAt.Format(time.DateOnly)]++
	}
	if len(jobs) != len(w.site.videos)+1 {
		w.t.Errorf("%d jobs for %d videos and one failed recording", len(jobs), len(w.site.videos))
	}
	if got := kinds[observedStreamID]; got != "live/done " {
		w.t.Errorf("jobs of the scheduled stream = %q", got)
	}
	if got := kinds[surpriseID]; got != "live/failed video/done " {
		w.t.Errorf("jobs of the surprise stream = %q", got)
	}
	for day, count := range perDay {
		if count > weekLimit {
			w.t.Errorf("%d jobs on %s, more than the limit", count, day)
		}
	}
	// One look per video, a few more while a stream or a bot check is on, and the
	// rare second looks.
	if limit := 5*len(w.site.videos) + 60; w.probes > limit {
		w.t.Errorf("%d requests for %d videos in ten days, want at most %d", w.probes, len(w.site.videos), limit)
	}
	w.t.Logf("%d videos, %d jobs, %d video requests, %d feed requests",
		len(w.site.videos), len(jobs), w.probes, w.site.feedRequests)
}
