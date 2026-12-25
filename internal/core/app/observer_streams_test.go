package app

import (
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const observedStreamID = "stream00001"

// observedStream is live for an hour, processed for an hour and then a normal video.
func observedStream(announced, start time.Time) *siteVideo {
	return &siteVideo{id: observedStreamID, published: announced, phases: []sitePhase{
		{from: announced, live: "is_upcoming", start: start},
		{from: start, live: "is_live", start: start},
		{from: start.Add(time.Hour), live: "post_live", start: start},
		{from: start.Add(2 * time.Hour), live: "was_live", start: start},
	}}
}

// A stream found while it runs gets a live job at once. What the job leaves
// behind decides whether the video of the stream is archived later.
func TestObserverArchivesARunningStreamOnce(t *testing.T) {
	t.Parallel()

	finish := func(state domain.JobState, recorded bool) func(*observerHarness) {
		return func(h *observerHarness) {
			job := h.jobs.jobs[0]
			job.State = state
			h.jobs.recorded[job.ID] = recorded
		}
	}
	tests := map[string]struct {
		during func(*observerHarness)
		// jobs lists the jobs half a day later, state the ledger entry.
		jobs  string
		state string
	}{
		"recorded":                       {finish(domain.JobDone, true), "live/done", "public"},
		"finished without any recording": {finish(domain.JobDone, false), "live/done video/queued", "public"},
		"failed":                         {finish(domain.JobFailed, false), "live/failed video/queued", "public"},
		"refused":                        {finish(domain.JobSkipped, false), "live/skipped video/queued", "public"},
		"blocked":                        {finish(domain.JobBlocked, false), "video/queued", "public"},
		// A refused upload is not sent again without the user.
		"refused as spam": {func(h *observerHarness) {
			h.jobs.jobs[0].State, h.jobs.jobs[0].ErrorKind = domain.JobBlocked, ArchiveSpamKind
		}, "video/blocked", "public"},
		"never started":         {finish(domain.JobQueued, false), "video/queued", "public"},
		"still being recorded":  {finish(domain.JobDownloading, true), "live/downloading", ports.ObservationLive},
		"cancelled by the user": {finish(domain.JobCancelled, false), "live/cancelled", "public"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Delay = 6 * time.Hour })
			h.site.videos = []*siteVideo{observedStream(h.now, h.now)}
			if report := h.scan(5 * time.Minute); report.Queued != 1 {
				t.Fatalf("running stream = %+v", report)
			}
			h.wantJobs("live/queued")
			if job := h.jobs.jobs[0]; !job.NotBefore.Equal(h.now) {
				t.Fatalf("recording waits until %s; the publication delay is for videos only", job.NotBefore)
			}
			h.wantState(observedStreamID, ports.ObservationLive)
			tt.during(h)
			for range 4 * 4 {
				h.scan(15 * time.Minute)
			}
			h.wantJobs(tt.jobs)
			h.wantState(observedStreamID, tt.state)
			for range 8 {
				if h.scan(time.Hour); len(h.site.probed) != 0 {
					t.Fatal("the stream is still probed")
				}
			}
			h.wantJobs(tt.jobs)
			if last := h.jobs.jobs[len(h.jobs.jobs)-1]; last.Kind == domain.JobVideo && last.State == domain.JobQueued &&
				!last.NotBefore.Equal(h.site.videos[0].published.Add(6*time.Hour)) {
				t.Errorf("video job starts at %s, want the publication delay", last.NotBefore)
			}
		})
	}
}

// A stream that is over before anyone looked is refused by the downloader until
// its video is ready, so no job may be created and forgotten before that.
func TestObserverWaitsForTheVideoOfAnEndedStream(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, nil)
	video := observedStream(h.now.Add(-90*time.Minute), h.now.Add(-90*time.Minute))
	other := observedUpload("video000001", h.now)
	h.site.videos = []*siteVideo{video, other}
	if report := h.scan(0); report.Queued != 1 {
		t.Fatalf("the ended stream held back another video: %+v", report)
	}
	h.wantJobs("video/queued")
	h.wantState(observedStreamID, ports.ObservationPostLive)
	if h.stored().FeedETag == "" {
		t.Fatal("the ended stream held back the feed validators")
	}
	for range 8 {
		h.scan(15 * time.Minute)
	}
	h.wantJobs("video/queued video/queued")
	h.wantState(observedStreamID, "public")
}

// Some streams never become a video. They cost less after a week.
func TestObserverAsksRarelyAboutAStreamThatNeverEnds(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, nil)
	h.site.videos = []*siteVideo{{id: observedStreamID, published: h.now, phases: []sitePhase{
		{from: h.now, live: "post_live"},
	}}}
	h.scan(0)
	probes := 0
	for check := range 6 * 10 {
		if check == 6*8 {
			if probes < 6*6 {
				t.Fatalf("%d requests in the first week", probes)
			}
			probes = 0
		}
		h.scan(4 * time.Hour)
		probes += len(h.site.probed)
	}
	h.wantJobs("")
	if probes > 3 {
		t.Fatalf("%d requests in two days for a stream that ended more than a week ago", probes)
	}
}

func TestObserverFollowsAScheduledStream(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.DailyVideos = 2 })
	start := h.now.Add(48 * time.Hour)
	video := observedStream(h.now, start)
	h.site.videos = []*siteVideo{video}
	h.scan(0)
	h.wantJobs("live/queued")
	h.wantState(observedStreamID, ports.ObservationUpcoming)
	wantStart := func(start time.Time) {
		t.Helper()
		if job := h.jobs.jobs[0]; !job.NotBefore.Equal(start.Add(-2 * time.Minute)) {
			t.Fatalf("job starts at %s, want two minutes before %s", job.NotBefore, start)
		}
	}
	wantStart(start)

	probes := 0
	watch := func(d time.Duration) {
		t.Helper()
		for until := h.now.Add(d); h.now.Before(until); {
			h.scan(15 * time.Minute)
			probes += len(h.site.probed)
		}
	}
	// Moved to an earlier day, then to a later one.
	video.phases = observedStream(h.now, start.Add(-20*time.Hour)).phases
	watch(12 * time.Hour)
	wantStart(start.Add(-20 * time.Hour))
	video.phases = observedStream(h.now, start).phases
	watch(12 * time.Hour)
	wantStart(start)
	if probes > 10 {
		t.Errorf("a scheduled stream took %d requests in a day", probes)
	}
	// It begins an hour before the announced time.
	video.phases = observedStream(h.now, start.Add(-time.Hour)).phases
	watch(start.Add(-30 * time.Minute).Sub(h.now))
	if job := h.jobs.jobs[0]; job.NotBefore.After(h.now) {
		t.Fatalf("the stream is running but its job waits until %s", job.NotBefore)
	}
	h.wantState(observedStreamID, ports.ObservationLive)
	h.wantJobs("live/queued")
	if count := h.stored().DailyVideoCount; count > 1 {
		t.Errorf("one stream counted %d times towards the daily limit", count)
	}
}

// A live job stops waiting a day after the announced start. When the stream is
// postponed by more than that, or starts late, it must still be recorded.
func TestObserverRevivesAJobThatGaveUpWaiting(t *testing.T) {
	t.Parallel()

	block := func(h *observerHarness) {
		h.jobs.jobs[0].State, h.jobs.jobs[0].UpdatedAt = domain.JobBlocked, h.now
	}
	t.Run("postponed", func(t *testing.T) {
		t.Parallel()
		h := newObserverHarness(t, nil)
		video := observedStream(h.now, h.now.Add(time.Hour))
		h.site.videos = []*siteVideo{video}
		h.scan(0)
		block(h)
		start := h.now.Add(72 * time.Hour)
		video.phases = observedStream(h.now, start).phases
		h.scan(time.Hour)
		h.wantJobs("live/queued")
		if job := h.jobs.jobs[0]; !job.NotBefore.Equal(start.Add(-2 * time.Minute)) {
			t.Fatalf("job starts at %s", job.NotBefore)
		}
	})
	t.Run("late start", func(t *testing.T) {
		t.Parallel()
		h := newObserverHarness(t, nil)
		start := h.now.Add(26 * time.Hour)
		h.site.videos = []*siteVideo{{id: observedStreamID, published: h.now, phases: []sitePhase{
			{from: h.now, live: "is_upcoming", start: h.now}, {from: start, live: "is_live", start: start},
		}}}
		h.scan(0)
		h.now = h.now.Add(25 * time.Hour)
		block(h)
		h.scan(90 * time.Minute)
		h.wantJobs("live/queued")
		if job := h.jobs.jobs[0]; job.NotBefore.After(h.now) {
			t.Fatalf("the stream is running but its job waits until %s", job.NotBefore)
		}
		// Blocked while the stream runs: a person has to look at that.
		block(h)
		h.scan(time.Hour)
		h.wantJobs("live/blocked")
	})
}

func TestObserverHandlesAScheduledStreamWithoutUsableStart(t *testing.T) {
	t.Parallel()

	for name, start := range map[string]time.Duration{"overdue": -time.Hour, "unknown": 0} {
		t.Run(name, func(t *testing.T) {
			h := newObserverHarness(t, nil)
			phase := sitePhase{from: h.now, live: "is_upcoming"}
			if start != 0 {
				phase.start = h.now.Add(start)
			}
			h.site.videos = []*siteVideo{{id: observedStreamID, published: h.now, phases: []sitePhase{phase}}}
			h.scan(0)
			h.wantJobs("live/queued")
			if job := h.jobs.jobs[0]; !job.NotBefore.Equal(h.now) {
				t.Fatalf("job starts at %s", job.NotBefore)
			}
		})
	}
}

func TestObserverKeepsAScheduledStreamThroughAnOutage(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, nil)
	h.site.videos = []*siteVideo{observedStream(h.now, h.now.Add(24*time.Hour))}
	h.scan(0)
	h.site.failing[observedStreamID] = domain.ErrUnavailable
	h.scan(12 * time.Hour)
	if len(h.site.probed) != 1 {
		t.Fatalf("probes = %v", h.site.probed)
	}
	h.wantState(observedStreamID, ports.ObservationUpcoming)

	// Once its job has failed too, the stream is really gone.
	h.jobs.jobs[0].State = domain.JobFailed
	h.scan(time.Hour)
	h.wantState(observedStreamID, ports.ObservationUnavailable)
	h.wantJobs("live/failed")
}

// yt-dlp adds the minute to the title of a running stream. That must neither
// count as a new video nor bring back a job that failed.
func TestObserverCountsARunningStreamOnce(t *testing.T) {
	t.Parallel()

	for name, state := range map[string]domain.JobState{
		"recording": domain.JobDownloading, "waiting": domain.JobQueued, "failed": domain.JobFailed,
	} {
		t.Run(name, func(t *testing.T) {
			h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.DailyVideos = 2 })
			video := observedStream(h.now, h.now)
			video.phases = video.phases[:2]
			h.site.videos = []*siteVideo{video}
			h.scan(time.Minute)
			h.jobs.jobs[0].State = state
			for range 8 {
				h.scan(40 * time.Minute)
			}
			h.wantJobs("live/" + string(state))
			if count := h.stored().DailyVideoCount; count != 1 {
				t.Fatalf("one stream counted %d times", count)
			}
			h.site.videos = append(h.site.videos, observedUpload("video000001", h.now))
			if report := h.scan(15 * time.Minute); report.Queued != 1 {
				t.Fatalf("the stream used up the daily limit: %+v", report)
			}
		})
	}
}

// The size of a stream is unknown until it has ended, so under a byte limit its
// video is archived instead of a recording.
func TestObserverLeavesStreamsToTheVideoUnderAByteLimit(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.DailyBytes = 10_000 })
	h.site.videos = []*siteVideo{observedStream(h.now, h.now)}
	h.scan(time.Minute)
	h.wantJobs("")
	for range 4 * 12 {
		h.scan(15 * time.Minute)
	}
	h.wantJobs("video/queued")
}

// A job that somebody else created for the same stream is used, not doubled.
func TestObserverSharesAnExistingJob(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, nil)
	h.site.videos = []*siteVideo{observedStream(h.now, h.now)}
	if _, err := h.jobs.Enqueue(t.Context(), domain.Job{
		URL: observedURL(observedStreamID), Kind: domain.JobVideo, NotBefore: h.now.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if report := h.scan(time.Minute); report.Queued != 0 {
		t.Fatalf("report = %+v", report)
	}
	h.wantJobs("live/queued")
	if job := h.jobs.jobs[0]; !job.NotBefore.Equal(h.now) || h.stored().DailyVideoCount != 0 {
		t.Fatalf("shared job = %+v, daily count %d", job, h.stored().DailyVideoCount)
	}
}
