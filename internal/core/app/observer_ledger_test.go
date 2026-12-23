package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestObserverAsksOnceAboutAKnownVideo(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, nil)
	for i := range 15 {
		h.site.videos = append(h.site.videos, observedUpload(fmt.Sprintf("video%06d", i), h.now))
	}
	if report := h.scan(0); report.Queued != 15 {
		t.Fatalf("first scan = %+v", report)
	}
	probes := 0
	for range 20 {
		// A new upload changes the feed, so all entries are delivered again.
		h.site.videos = append(h.site.videos, observedUpload(fmt.Sprintf("later%06d", len(h.site.videos)), h.now))
		h.scan(15 * time.Minute)
		probes += len(h.site.probed)
	}
	if probes != 20 {
		t.Fatalf("%d requests for 20 new videos", probes)
	}
	// Much later the first ones are looked at again, rarely.
	total := 0
	for range 40 {
		h.scan(24 * time.Hour)
		total += len(h.site.probed)
	}
	if per := total / len(h.site.videos); per < 1 || per > 6 {
		t.Fatalf("%d requests to follow %d videos for 40 days", total, len(h.site.videos))
	}
	if len(h.jobs.jobs) != 35 {
		t.Fatalf("%d jobs for 35 videos", len(h.jobs.jobs))
	}
}

// Members-only and removed videos are facts, not errors: they are recorded, do
// not hold anything back, and are archived if they become public.
func TestObserverRecordsVideosItCannotArchive(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		err   error
		phase sitePhase
		want  string
	}{
		"members only":            {err: domain.ErrMembersOnly, want: "subscriber_only"},
		"removed":                 {err: domain.ErrUnavailable, want: ports.ObservationUnavailable},
		"age-restricted":          {err: domain.ErrAgeRestricted, want: "needs_auth"},
		"reported as subscribers": {phase: sitePhase{availability: "subscriber_only"}, want: "subscriber_only"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newObserverHarness(t, nil)
			early := observedUpload("early000001", h.now)
			early.phases = []sitePhase{{from: h.now, err: tt.err, availability: tt.phase.availability}}
			h.site.videos = []*siteVideo{early, observedUpload("video000001", h.now)}
			if report := h.scan(0); report.Queued != 1 || h.stored().FeedETag == "" {
				t.Fatalf("it held back the other video or the validators: %+v", report)
			}
			h.wantState("early000001", tt.want)
			probes := 0
			for range 24 {
				h.scan(time.Hour)
				probes += len(h.site.probed)
			}
			if probes > 5 {
				t.Fatalf("%d requests in a day for a video that cannot be archived", probes)
			}
			early.phases = append(early.phases, sitePhase{from: h.now})
			changes := 0
			for range 7 {
				changes += h.scan(24 * time.Hour).Changes
			}
			h.wantJobs("video/queued video/queued")
			h.wantState("early000001", "public")
			if changes != 1 {
				t.Errorf("the release was reported %d times", changes)
			}
		})
	}
}

func TestObserverRecordsThatAnArchivedVideoDisappeared(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, nil)
	video := observedUpload("video000001", h.now)
	h.site.videos = []*siteVideo{video}
	h.scan(0)
	h.jobs.jobs[0].State = domain.JobDone
	video.phases = append(video.phases, sitePhase{from: h.now.Add(time.Hour), err: domain.ErrUnavailable})
	if report := h.scan(25 * time.Hour); report.Changes != 1 || report.Queued != 0 {
		t.Fatalf("report = %+v", report)
	}
	h.wantState("video000001", ports.ObservationUnavailable)
}

func TestObserverRetriesUnexplainedFailuresLessAndLess(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, nil)
	h.site.videos = []*siteVideo{observedUpload("broken00001", h.now), observedUpload("video000001", h.now)}
	h.site.failing["broken00001"] = errors.New("unexpected page")
	probes := 0
	for range 2 * 24 * 2 {
		h.site.probed = nil
		if _, err := h.observer.Scan(t.Context()); err != nil && !strings.Contains(err.Error(), "unexpected page") {
			t.Fatal(err)
		}
		probes += len(h.site.probed)
		h.now = h.now.Add(30 * time.Minute)
	}
	h.wantJobs("video/queued")
	if probes < 6 || probes > 15 {
		t.Fatalf("%d requests in two days", probes)
	}
	delete(h.site.failing, "broken00001")
	h.scan(24 * time.Hour)
	h.wantJobs("video/queued video/queued")
}

func TestObserverNeverBringsBackADecidedVideo(t *testing.T) {
	t.Parallel()

	for _, state := range []domain.JobState{domain.JobDone, domain.JobFailed, domain.JobCancelled} {
		t.Run(string(state), func(t *testing.T) {
			h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Backfill = true })
			h.site.videos = []*siteVideo{observedUpload("video000001", h.now)}
			h.site.sections[h.channel.URL+"/videos"] = []string{"video000001"}
			h.scan(0)
			h.jobs.jobs[0].State = state
			// The feed changes, and the listings repeat without a publish date.
			for i := range 10 {
				h.site.videos = append(h.site.videos, observedUpload(fmt.Sprintf("later%06d", i), h.now))
				h.scan(24 * time.Hour)
			}
			if len(h.jobs.jobs) != 11 {
				t.Fatalf("%d jobs for 11 videos: %s", len(h.jobs.jobs), h.summary())
			}
			if count := h.stored().DailyVideoCount; count != 1 {
				t.Fatalf("daily count = %d", count)
			}
		})
	}
}

// The server stops after the job was stored but before the ledger knows.
func TestObserverDoesNotRepeatAJobAfterACrash(t *testing.T) {
	t.Parallel()

	for _, state := range []domain.JobState{domain.JobQueued, domain.JobDownloading, domain.JobDone, domain.JobFailed} {
		t.Run(string(state), func(t *testing.T) {
			h := newObserverHarness(t, nil)
			h.site.videos = []*siteVideo{observedUpload("video000001", h.now)}
			crash := &crashingLedger{ChannelStore: h.store}
			h.observer.Channels = crash
			if _, err := h.observer.Scan(t.Context()); err == nil {
				t.Fatal("the crash was not simulated")
			}
			h.wantJobs("video/queued")
			h.wantState("video000001", ports.ObservationPending)
			h.jobs.jobs[0].State = state
			h.observer.Channels = h.store
			h.scan(15 * time.Minute)
			h.wantJobs("video/" + string(state))
			h.wantState("video000001", "public")
		})
	}
}

type crashingLedger struct{ ports.ChannelStore }

func (crashingLedger) UpsertChannelObservation(
	context.Context, domain.Channel, domain.ChannelObservation,
) (bool, error) {
	return false, errors.New("the server stopped")
}

func TestObserverFinishesABackfill(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) {
		channel.Options.Backfill = true
		channel.Options.Interval = 24 * time.Hour
	})
	videos := h.channel.URL + "/videos"
	for i := range 60 {
		id := fmt.Sprintf("older%06d", i)
		h.site.videos = append(h.site.videos, observedUpload(id, h.now.AddDate(-1, 0, 0)))
		h.site.sections[videos] = append(h.site.sections[videos], id)
	}
	h.site.failing[h.channel.URL+"/shorts"] = domain.ErrSectionMissing
	// The site allows a few requests and then asks for a bot check.
	h.site.during = func(string) {
		if len(h.jobs.jobs) == 30 {
			h.site.failing["older000030"] = domain.ErrBotCheck
		}
	}
	if report := h.scan(0); report.Queued != 25 || len(h.site.probed) != 25 {
		t.Fatalf("first check = %+v with %d requests", report, len(h.site.probed))
	}
	h.now = h.now.Add(15 * time.Minute) // sooner than the daily interval
	if _, err := h.observer.Scan(t.Context()); !errors.Is(err, domain.ErrBotCheck) {
		t.Fatalf("bot check = %v", err)
	}
	h.site.during = nil
	delete(h.site.failing, "older000030")
	for i := 0; len(h.jobs.jobs) < 60; i++ {
		if i == 4 {
			t.Fatalf("the backfill stopped at %d of 60 videos", len(h.jobs.jobs))
		}
		h.scan(24 * time.Hour)
	}
	if len(h.site.listed) != 3 {
		t.Fatalf("listed %v, want each section once", h.site.listed)
	}
	for range 4 {
		if h.scan(24 * time.Hour); len(h.site.listed) > 6 {
			t.Fatalf("the finished backfill is listed again: %v", h.site.listed)
		}
	}
	if len(h.jobs.jobs) != 60 {
		t.Fatalf("%d jobs for 60 videos", len(h.jobs.jobs))
	}
}

func TestObserverRepeatsAFinishedListingRarely(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Backfill = true })
	videos := h.channel.URL + "/videos"
	h.scan(0)
	for range 6 * 4 {
		h.scan(6 * time.Hour)
	}
	if len(h.site.listed) != 3 {
		t.Fatalf("listed %v within six days", h.site.listed)
	}
	// Uploads that a long outage pushed out of the feed are found again.
	h.site.videos = append(h.site.videos, observedUpload("missed00001", h.now.AddDate(1, 0, 0)))
	h.site.video("missed00001").phases[0].from = h.now
	h.site.sections[videos] = []string{"missed00001"}
	h.scan(26 * time.Hour)
	h.wantJobs("video/queued")
}

// One broken tab must not stop the feed or the other tabs.
func TestObserverKeepsWorkingWhenASectionFails(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Backfill = true })
	h.site.videos = []*siteVideo{observedUpload("older000001", h.now.AddDate(-1, 0, 0)), observedUpload("video000001", h.now)}
	h.site.sections[h.channel.URL+"/streams"] = []string{"older000001"}
	h.site.failing[h.channel.URL+"/videos"] = domain.ErrSectionMissing
	broken := h.channel.URL + "/shorts"
	h.site.failing[broken] = errors.New("temporary failure")
	report, err := h.observer.Scan(t.Context())
	if err == nil || !strings.Contains(err.Error(), "list shorts") || errors.Is(err, domain.ErrSectionMissing) {
		t.Fatalf("scan error = %v", err)
	}
	if report.Queued != 2 {
		t.Fatalf("report = %+v", report)
	}
	tries := func() (n int) {
		for _, url := range h.site.listed {
			if url == broken {
				n++
			}
		}
		return n
	}
	for range 8 {
		h.scan(15 * time.Minute)
	}
	if tries() != 1 {
		t.Fatalf("the broken section was tried %d times in two hours", tries())
	}
	delete(h.site.failing, broken)
	h.scan(6 * time.Hour)
	if tries() != 2 {
		t.Fatalf("the broken section was tried %d times", tries())
	}
}

// Ten days with three uploads each, a limit of one a day and a feed that shows
// the newest 15: every upload must still get its turn.
func TestObserverKeepsVideosOverTheDailyLimit(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.DailyVideos = 1 })
	for day := range 10 {
		for i := range 3 {
			h.site.videos = append(h.site.videos,
				observedUpload(fmt.Sprintf("day%02dvid%03d", day, i), h.now.Add(time.Duration(day*24+i)*time.Hour)))
		}
	}
	perDay := map[string]int{}
	for range 31 * 2 {
		queued := h.scan(12 * time.Hour).Queued
		if perDay[h.now.Format(time.DateOnly)] += queued; perDay[h.now.Format(time.DateOnly)] > 1 {
			t.Fatalf("more than one job on %s", h.now.Format(time.DateOnly))
		}
	}
	urls := map[string]bool{}
	for _, job := range h.jobs.jobs {
		urls[job.URL] = true
	}
	if len(h.jobs.jobs) != 30 || len(urls) != 30 {
		t.Fatalf("%d jobs for %d of 30 uploads", len(h.jobs.jobs), len(urls))
	}
}

func TestObserverAppliesTheSelectedSections(t *testing.T) {
	t.Parallel()

	const video, short, ended = "video000001", "short000001", "ended000001"
	for name, tt := range map[string]struct {
		sections []string
		want     []string
	}{
		"videos":  {[]string{"videos"}, []string{video}},
		"shorts":  {[]string{"shorts"}, []string{short}},
		"streams": {[]string{"streams"}, []string{ended}},
		"two":     {[]string{"shorts", "streams"}, []string{ended, short}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Sections = tt.sections })
			shortVideo, endedStream := observedUpload(short, h.now), observedUpload(ended, h.now)
			shortVideo.short = true
			endedStream.phases[0].live = "was_live"
			h.site.videos = []*siteVideo{observedUpload(video, h.now), shortVideo, endedStream}
			for range 8 {
				h.scan(15 * time.Minute)
			}
			got := map[string]bool{}
			for _, job := range h.jobs.jobs {
				got[strings.TrimPrefix(job.URL, observedURL(""))] = true
			}
			if len(got) != len(tt.want) || len(h.jobs.jobs) != len(tt.want) {
				t.Fatalf("queued %v, want %v", got, tt.want)
			}
			for _, id := range tt.want {
				if !got[id] {
					t.Fatalf("queued %v, want %v", got, tt.want)
				}
			}
		})
	}
}

// Only the feed tells a Short from a video, so a second look must still know.
func TestObserverRemembersThatAVideoIsAShort(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Sections = []string{"shorts"} })
	short := observedUpload("short000001", h.now)
	short.short = true
	h.site.videos = []*siteVideo{short}
	h.archive.findErr = errors.New("archive.org does not answer")
	if _, err := h.observer.Scan(t.Context()); !errors.Is(err, h.archive.findErr) {
		t.Fatalf("scan = %v", err)
	}
	h.archive.findErr = nil
	h.scan(15 * time.Minute)
	h.wantJobs("video/queued")
	if job := h.jobs.jobs[0]; job.URL != observedURL("short000001") {
		t.Fatalf("job address = %s", job.URL)
	}
}

// A premiere looks like a stream until it is over.
func TestObserverDecidesAboutAPremiereAfterwards(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Sections = []string{"videos"} })
	premiere, live := observedStream(h.now, h.now.Add(time.Hour)), observedStream(h.now, h.now.Add(time.Hour))
	premiere.id, premiere.phases[3].live = "premiere001", "not_live"
	h.site.videos = []*siteVideo{premiere, live}
	for range 4 * 12 {
		h.scan(15 * time.Minute)
	}
	h.wantJobs("video/queued")
	h.wantState("premiere001", "public")
	h.wantState(observedStreamID, ports.ObservationUnselected)
}

// Playlists and podcasts never show in the feed. Their videos are found by
// listing them, and without a backfill only the new ones are archived.
func TestObserverListsSectionsTheFeedDoesNotShow(t *testing.T) {
	t.Parallel()

	h := newObserverHarness(t, func(channel *domain.Channel) { channel.Options.Sections = []string{"playlists"} })
	playlists := h.channel.URL + "/playlists"
	h.site.failing[playlists] = errors.New("temporary failure")
	if _, err := h.observer.Scan(t.Context()); err == nil {
		t.Fatal("the failure was not reported")
	}
	delete(h.site.failing, playlists)
	h.site.videos = []*siteVideo{observedUpload("older000001", h.now), observedUpload("ordinary001", h.now)}
	h.site.sections[playlists] = []string{"older000001"}
	h.scan(6 * time.Hour)
	h.wantJobs("")

	h.site.sections[playlists] = []string{"older000001", "ordinary001"}
	h.scan(24 * time.Hour)
	h.wantJobs("video/queued")
	if job := h.jobs.jobs[0]; job.URL != observedURL("ordinary001") {
		t.Fatalf("job = %s", job.URL)
	}

	channel := h.stored()
	channel.Options.Backfill = true
	if err := (&ChannelManager{Channels: h.store, Now: h.observer.Now}).Update(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	h.scan(24 * time.Hour)
	h.wantJobs("video/queued video/queued")
}
