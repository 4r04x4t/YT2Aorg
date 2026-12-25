package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestJobSubmitterNormalizesAndEnqueuesOneVideoPerJob(t *testing.T) {
	t.Parallel()

	store, err := sqlstore.Open(t.Context(), t.TempDir()+"/jobs.sqlite", sqlstore.WithoutFlush())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	resolver := &fakeResolver{
		entries: map[string][]ports.Entry{
			"https://example.test/list": {
				{ID: "one", Extractor: "generic", URL: "https://example.test/one"},
				{ID: "two", Extractor: "generic", URL: "https://example.test/two"},
				{ID: "one", Extractor: "generic", URL: "https://example.test/one"},
			},
		},
	}
	submitter := JobSubmitter{Store: store, Resolver: resolver}
	jobs, err := submitter.Submit(t.Context(), []string{"https://example.test/list"}, Options{
		Collection: "preservation",
		Fetch:      domain.FetchOptions{Proxy: "socks5://203.0.113.2:1080"},
	}, 7, 9)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || jobs[0].UserID != 7 || jobs[1].ChatID != 9 {
		t.Fatalf("jobs = %+v", jobs)
	}
	if jobs[0].Options.Collection != "preservation" || jobs[0].Options.Fetch.Proxy != "" {
		t.Fatalf("options = %+v", jobs[0].Options)
	}
	persisted, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{})
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted) != 2 {
		t.Fatalf("persisted = %+v", persisted)
	}
}

func TestJobSubmitterRequiresCollectionAndClassifiesResolution(t *testing.T) {
	t.Parallel()

	store, err := sqlstore.Open(t.Context(), t.TempDir()+"/jobs.sqlite", sqlstore.WithoutFlush())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	resolver := &fakeResolver{entries: map[string][]ports.Entry{
		"list": {
			{ID: "one", Extractor: "generic", URL: "https://example.test/one"},
			{ID: "two", Extractor: "generic", URL: "https://example.test/two"},
		},
	}}
	submitter := JobSubmitter{Store: store, Resolver: resolver}
	if _, err := submitter.Submit(t.Context(), []string{"list"}, Options{}, 0, 0); !errors.Is(err, ErrCollectionRequired) {
		t.Fatalf("collection error = %v", err)
	}
	resolver.entriesErr = domain.ErrBotCheck
	if _, err := submitter.Submit(t.Context(), []string{"blocked"}, Options{Collection: "x"}, 0, 0); !errors.Is(err, domain.ErrBotCheck) {
		t.Fatalf("resolver error = %v", err)
	}
}

// tabResolver answers Entries with one error per link and counts the calls.
type tabResolver struct {
	fakeResolver
	errs  map[string]error
	calls int
}

func (r *tabResolver) Entries(ctx context.Context, url string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	r.calls++
	if err := r.errs[url]; err != nil {
		return nil, err
	}
	return r.fakeResolver.Entries(ctx, url, fetch)
}

func TestJobSubmitterQueuesStreamsAsLiveJobs(t *testing.T) {
	t.Parallel()

	const (
		watch = "https://www.youtube.com/watch?v=aaaaaaaaaaa"
		other = "https://example.test/stream"
	)
	starts := time.Date(2026, time.December, 24, 18, 0, 0, 0, time.UTC)
	notStarted := fmt.Errorf("yt-dlp: %w", &domain.StreamNotStartedError{StartsAt: starts})
	for _, tt := range []struct {
		name     string
		link     string
		info     domain.Info
		probeErr error
		listErr  error
		wantKind domain.JobKind
		wantDue  time.Time
	}{
		{name: "running", link: watch, info: domain.Info{LiveStatus: "is_live"}, wantKind: domain.JobLive},
		{name: "scheduled", link: watch, info: domain.Info{LiveStatus: "is_upcoming", ReleaseTimestamp: starts.Unix()},
			wantKind: domain.JobLive, wantDue: starts},
		{name: "scheduled without a time", link: watch, info: domain.Info{LiveStatus: "is_upcoming"}, wantKind: domain.JobLive},
		{name: "not started", link: watch, probeErr: notStarted, wantKind: domain.JobLive, wantDue: starts},
		{name: "ended", link: watch, info: domain.Info{LiveStatus: "post_live"}, wantKind: domain.JobVideo},
		{name: "ordinary", link: watch, info: domain.Info{LiveStatus: "not_live"}, wantKind: domain.JobVideo},
		{name: "running on another site", link: other, info: domain.Info{LiveStatus: "is_live"}, wantKind: domain.JobLive},
		{name: "not started on another site", link: other, listErr: notStarted, wantKind: domain.JobLive, wantDue: starts},
		{name: "unknown state on another site", link: other, probeErr: errors.New("probe failed"), wantKind: domain.JobVideo},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store := openDispatchStore(t, time.Now)
			resolver := &tabResolver{errs: map[string]error{other: tt.listErr}, fakeResolver: fakeResolver{
				entries:  map[string][]ports.Entry{other: {{ID: "stream", Extractor: "generic", URL: other}}},
				infos:    map[string]domain.Info{tt.link: tt.info},
				probeErr: map[string]error{tt.link: tt.probeErr},
			}}
			jobs, err := (JobSubmitter{Store: store, Resolver: resolver}).Submit(
				t.Context(), []string{tt.link}, Options{}, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(jobs) != 1 || jobs[0].URL != tt.link || jobs[0].Kind != tt.wantKind ||
				!jobs[0].NotBefore.Equal(tt.wantDue) {
				t.Fatalf("jobs = %+v, want one %s job due at %s", jobs, tt.wantKind, tt.wantDue)
			}
			if tt.link == watch && (resolver.calls != 0 || len(resolver.probed) != 1) {
				t.Errorf("video link cost %d listings and %d probes, want one probe", resolver.calls, len(resolver.probed))
			}
		})
	}
}

func TestJobSubmitterKeepsWaitingStreamWhenStateIsUnknown(t *testing.T) {
	t.Parallel()

	const other, watch = "https://example.test/stream", "https://www.youtube.com/watch?v=aaaaaaaaaaa"
	for _, tt := range []struct {
		name string
		url  string
		err  error
	}{
		{name: "probe fails", url: other, err: errors.New("probe failed")},
		{name: "site does not tell", url: other},
		{name: "video link without a state", url: watch},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store := openDispatchStore(t, time.Now)
			live := mustDispatchEnqueue(t, store, domain.Job{URL: tt.url, Kind: domain.JobLive})
			resolver := &fakeResolver{
				entries:  map[string][]ports.Entry{tt.url: {{ID: "s", Extractor: "generic", URL: tt.url}}},
				infos:    map[string]domain.Info{tt.url: {}},
				probeErr: map[string]error{tt.url: tt.err},
			}
			jobs, err := (JobSubmitter{Store: store, Resolver: resolver}).Submit(t.Context(), []string{tt.url}, Options{}, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(jobs) != 1 || jobs[0].ID != live.ID || !jobs[0].Existing || jobs[0].Kind != domain.JobLive {
				t.Fatalf("jobs = %+v, want the waiting live job", jobs)
			}
		})
	}
}

func TestJobSubmitterRecordsStreamInAnyLinkOrder(t *testing.T) {
	t.Parallel()

	const (
		watch  = "https://www.youtube.com/watch?v=aaaaaaaaaaa"
		second = "https://www.youtube.com/watch?v=bbbbbbbbbbb"
		tab    = "https://www.youtube.com/@invented/streams"
	)
	starts := time.Date(2026, time.December, 24, 18, 0, 0, 0, time.UTC)
	for _, urls := range [][]string{{tab, watch}, {watch, tab}} {
		resolver := &fakeResolver{
			entries: map[string][]ports.Entry{tab: {
				{ID: "aaaaaaaaaaa", Extractor: "youtube", URL: watch},
				{ID: "bbbbbbbbbbb", Extractor: "youtube", URL: second},
			}},
			infos: map[string]domain.Info{watch: {LiveStatus: "is_upcoming", ReleaseTimestamp: starts.Unix()}},
		}
		store := openDispatchStore(t, time.Now)
		jobs, err := (JobSubmitter{Store: store, Resolver: resolver}).Submit(t.Context(), urls, Options{Collection: "x"}, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(jobs) != 2 || jobs[0].URL != watch || jobs[0].Kind != domain.JobLive || !jobs[0].NotBefore.Equal(starts) ||
			jobs[1].URL != second || jobs[1].Kind != domain.JobVideo {
			t.Errorf("%v: jobs = %+v, want the scheduled stream and one video", urls, jobs)
		}
	}
}

func TestJobSubmitterStartsRecordingWhenStreamBeginsEarly(t *testing.T) {
	t.Parallel()

	const watch = "https://www.youtube.com/watch?v=aaaaaaaaaaa"
	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	starts := clock.now().Add(48 * time.Hour)
	resolver := &fakeResolver{infos: map[string]domain.Info{watch: {LiveStatus: "is_upcoming", ReleaseTimestamp: starts.Unix()}}}
	submit := func() domain.Job {
		t.Helper()
		jobs, err := (JobSubmitter{Store: store, Resolver: resolver}).Submit(t.Context(), []string{watch}, Options{}, 0, 0)
		if err != nil || len(jobs) != 1 {
			t.Fatalf("jobs = %+v, err = %v", jobs, err)
		}
		return jobs[0]
	}
	planned := submit()
	if !planned.NotBefore.Equal(starts) {
		t.Fatalf("planned job is due at %s, want %s", planned.NotBefore, starts)
	}
	clock.advance(24 * time.Hour)
	resolver.infos[watch] = domain.Info{LiveStatus: "is_live"}
	if again := submit(); again.ID != planned.ID || !again.Existing || again.NotBefore.After(clock.now()) {
		t.Fatalf("job of the running stream = %+v, want job %s due now", again, planned.ID)
	}
	job, ok, err := store.Lease(t.Context(), "live", time.Minute, ports.LeaseFilter{Kinds: []domain.JobKind{domain.JobLive}})
	if err != nil || !ok || job.ID != planned.ID {
		t.Fatalf("live worker got %+v %t %v, want the running stream", job, ok, err)
	}
}

func TestJobSubmitterTreatsMissingSectionsAsEmpty(t *testing.T) {
	t.Parallel()

	const videos, shorts = "https://www.youtube.com/@invented/videos", "https://www.youtube.com/@invented/shorts"
	noShorts := fmt.Errorf("yt-dlp: %w", domain.ErrSectionMissing)
	store := openDispatchStore(t, time.Now)
	resolver := &tabResolver{errs: map[string]error{shorts: noShorts}, fakeResolver: fakeResolver{
		entries: map[string][]ports.Entry{videos: {
			{ID: "aaaaaaaaaaa", Extractor: "youtube", URL: "https://www.youtube.com/watch?v=aaaaaaaaaaa"},
			{ID: "bbbbbbbbbbb", Extractor: "youtube", URL: "https://www.youtube.com/shorts/bbbbbbbbbbb"},
		}},
	}}
	submitter := JobSubmitter{Store: store, Resolver: resolver}
	jobs, err := submitter.Submit(t.Context(), []string{shorts, videos}, Options{Collection: "x"}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || jobs[1].URL != "https://www.youtube.com/watch?v=bbbbbbbbbbb" {
		t.Fatalf("jobs = %+v, want two watch links", jobs)
	}
	if _, err := submitter.Submit(t.Context(), []string{shorts}, Options{Collection: "x"}, 0, 0); !errors.Is(err, domain.ErrSectionMissing) {
		t.Fatalf("only a missing section = %v, want ErrSectionMissing", err)
	}
}
