package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func submitter(t *testing.T, e *env, archive *indexArchive) (JobSubmitter, ports.JobStore) {
	t.Helper()
	store := openDispatchStore(t, time.Now)
	return JobSubmitter{Store: store, Resolver: e.resolver, Archived: ArchivedVideos{Archive: archive, Items: e.items}}, store
}

func storedJobs(t *testing.T, store ports.JobStore) []domain.Job {
	t.Helper()
	jobs, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

func TestSubmitCreatesNoJobForArchivedVideos(t *testing.T) {
	t.Parallel()
	e, archive := indexEnv(6)
	archive.hold(videoID(1), videoID(4), "aaaaaaaaaaa")
	submit, store := submitter(t, e, archive)

	jobs, err := submit.Submit(t.Context(), []string{"https://youtu.be/aaaaaaaaaaa", channelURL}, Options{Collection: "c"}, 7, 9)
	if err != nil || len(jobs) != 7 {
		t.Fatalf("%d entries, %v", len(jobs), err)
	}
	var archived []int
	for i, job := range jobs {
		switch {
		case job.ID != "" && job.State == domain.JobQueued:
		case job.ID == "" && job.State == domain.JobSkipped && job.ErrorKind == "already_archived" && job.Identifier != "":
			archived = append(archived, i)
		default:
			t.Errorf("entry %d = %+v", i, job)
		}
	}
	if !slices.Equal(archived, []int{0, 2, 5}) {
		t.Errorf("archived entries = %v", archived)
	}
	if stored := storedJobs(t, store); len(stored) != 4 {
		t.Errorf("%d jobs were stored, want 4", len(stored))
	}
	if len(e.resolver.probed) != 0 {
		t.Errorf("the site was asked about %v", e.resolver.probed)
	}
}

// The job may just be sending the files that archive.org lists, so the user gets
// to see it. The site is not needed for that.
func TestSubmitShowsTheUnfinishedJobOfAnArchivedVideo(t *testing.T) {
	t.Parallel()
	e, archive := indexEnv(0)
	archive.hold("aaaaaaaaaaa")
	submit, store := submitter(t, e, archive)
	submit.Resolver = noSite{t}
	first := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL, Kind: domain.JobLive})
	jobs, err := submit.Submit(t.Context(), []string{videoURL}, Options{}, 0, 0)
	if err != nil || len(jobs) != 1 || !jobs[0].Existing || jobs[0].ID != first.ID || jobs[0].Kind != domain.JobLive {
		t.Fatalf("jobs = %+v, %v", jobs, err)
	}
}

// A job is created when archive.org does not answer; it asks again later.
func TestSubmitWithoutAnAnswerOfTheArchive(t *testing.T) {
	t.Parallel()
	e, archive := indexEnv(0)
	down := errors.New("archive.org is down")
	archive.findErrs["youtube-aaaaaaaaaaa"] = down
	submit, store := submitter(t, e, archive)
	var warned error
	submit.OnWarning = func(err error) { warned = err }
	jobs, err := submit.Submit(t.Context(), []string{videoURL}, Options{}, 0, 0)
	if err != nil || len(jobs) != 1 || jobs[0].ID == "" || !errors.Is(warned, down) {
		t.Fatalf("jobs = %+v, %v, warning %v", jobs, err, warned)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := submit.Submit(ctx, []string{videoURL}, Options{}, 0, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if stored := storedJobs(t, store); len(stored) != 1 {
		t.Errorf("%d jobs", len(stored))
	}
}

// The listing of a link to one video has read its page, so it is not read again.
func TestSubmitUsesTheMetadataOfTheListing(t *testing.T) {
	t.Parallel()
	const other = "https://www.twitch.tv/somebody/live"
	start := time.Date(2026, time.December, 24, 18, 0, 0, 0, time.UTC)
	for status, want := range map[string]domain.JobKind{"is_live": domain.JobLive, "is_upcoming": domain.JobLive, "was_live": domain.JobVideo, "": domain.JobVideo} {
		e, archive := indexEnv(0)
		info := domain.Info{ID: "1", Extractor: "twitch:stream", WebpageURL: other, LiveStatus: status}
		if status == "is_upcoming" {
			info.ReleaseTimestamp = start.Unix()
		}
		e.resolver.entries[other] = []ports.Entry{{ID: "1", Extractor: "twitch:stream", URL: other, Info: &info}}
		submit, _ := submitter(t, e, archive)
		jobs, err := submit.Submit(t.Context(), []string{other}, Options{}, 0, 0)
		if err != nil || len(jobs) != 1 || jobs[0].Kind != want || len(e.resolver.probed) != 0 {
			t.Errorf("%q: %+v, %v, read again %v", status, jobs, err, e.resolver.probed)
		}
		if status == "is_upcoming" && !jobs[0].NotBefore.Equal(start) {
			t.Errorf("planned for %s, want %s", jobs[0].NotBefore, start)
		}
	}
}

// A site that asked for a bot check gets no request for a new link either. The job
// waits for it like the others.
func TestSubmitLeavesAPausedSiteAlone(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	e, archive := indexEnv(0)
	store := openDispatchStore(t, func() time.Time { return now })
	submit := JobSubmitter{Store: store, Resolver: noSite{t}, Now: func() time.Time { return now },
		Archived: ArchivedVideos{Archive: archive, Items: e.items}}
	(&Dispatcher{Store: store}).pauseSite(t.Context(), videoURL, now.Add(time.Hour))
	jobs, err := submit.Submit(t.Context(), []string{"https://youtu.be/aaaaaaaaaaa"}, Options{}, 0, 0)
	if err != nil || len(jobs) != 1 || jobs[0].State != domain.JobQueued || jobs[0].URL != videoURL {
		t.Fatalf("jobs = %+v, %v", jobs, err)
	}
	now = now.Add(2 * time.Hour)
	submit.Resolver = e.resolver
	if _, err := submit.Submit(t.Context(), []string{video2URL}, Options{}, 0, 0); err != nil || len(e.resolver.probed) != 1 {
		t.Errorf("after the pause: %v, asked about %v", err, e.resolver.probed)
	}
}
