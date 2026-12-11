package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type liveAccessResolver struct {
	ports.Resolver
	fetch domain.FetchOptions
}

type changingLiveResolver struct {
	ports.Resolver
	initial domain.Info
	next    domain.Info
	nextErr error
	calls   int
}

func (r *changingLiveResolver) Probe(_ context.Context, _ string, _ domain.FetchOptions) (domain.Info, error) {
	r.calls++
	if r.calls == 1 {
		return r.initial, nil
	}
	return r.next, r.nextErr
}

func TestLiveArchiverEnforcesRestrictedContentPolicy(t *testing.T) {
	for _, tt := range []struct {
		name         string
		availability string
		age          int
		options      Options
		wantStatus   Status
		wantErr      error
	}{
		{name: "subscriber-only", availability: "subscriber_only", options: Options{IncludeMembersOnly: true, Fetch: domain.FetchOptions{Member: true}}, wantStatus: StatusSkipped, wantErr: domain.ErrMembersOnly},
		{name: "premium-only", availability: "premium_only", wantStatus: StatusSkipped, wantErr: domain.ErrMembersOnly},
		{name: "needs-auth", availability: "needs_auth", wantStatus: StatusSkipped, wantErr: domain.ErrMembersOnly},
		{name: "private", availability: "private", options: Options{IncludeMembersOnly: true, Fetch: domain.FetchOptions{Member: true}}, wantStatus: StatusSkipped, wantErr: domain.ErrNotPublic},
		{name: "unavailable", availability: "unavailable", wantStatus: StatusSkipped, wantErr: domain.ErrNotPublic},
		{name: "age unverified", age: 18, options: Options{Fetch: domain.FetchOptions{CookieData: []byte("cookies")}}, wantStatus: StatusBlocked, wantErr: domain.ErrAgeRestricted},
		{name: "age verified", age: 18, options: Options{Fetch: domain.FetchOptions{CookieData: []byte("cookies"), AgeVerified: true}}, wantStatus: StatusDone},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := openDispatchStore(t, time.Now)
			job := domain.Job{ID: "live", URL: "https://www.youtube.com/watch?v=live"}
			info := testInfo("live", job.URL)
			info.Availability, info.AgeLimit, info.LiveStatus = tt.availability, tt.age, "is_live"
			recorder := &fakeLiveRecorder{batches: [][]int{{}}}
			runner := LiveArchiver{
				Job: job, Recorder: recorder, Resolver: &fakeResolver{infos: map[string]domain.Info{job.URL: info}},
				Archive: &liveArchive{files: make(map[string]bool)}, Segments: store,
				Items: fakeItems{}, WorkDir: t.TempDir(),
			}
			report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, tt.options)
			if err != nil || len(report.Results) != 1 || report.Results[0].Status != tt.wantStatus ||
				!errors.Is(report.Results[0].Err, tt.wantErr) {
				t.Fatalf("status=%v err=%v", report, err)
			}
			if tt.wantErr != nil && len(recorder.requests) != 0 {
				t.Fatal("restricted live stream was recorded")
			}
		})
	}
}

func (r *liveAccessResolver) Probe(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
	r.fetch = fetch
	return r.Resolver.Probe(ctx, url, fetch)
}

func TestLiveArchiverDoesNotPublishAfterAccessChanges(t *testing.T) {
	for _, tt := range []struct {
		name     string
		mutate   func(*domain.Info)
		probeErr error
		wantErr  error
	}{
		{name: "private", mutate: func(i *domain.Info) { i.Availability = "private" }, wantErr: domain.ErrNotPublic},
		{name: "members only", mutate: func(i *domain.Info) { i.Availability = "subscriber_only" }, wantErr: domain.ErrMembersOnly},
		{name: "probe failure", probeErr: errors.New("source check failed")},
		{name: "identity changed", mutate: func(i *domain.Info) { i.ID = "other" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := openDispatchStore(t, time.Now)
			job, err := store.Enqueue(t.Context(), domain.Job{
				ID: "live", URL: "https://www.youtube.com/watch?v=live", Kind: domain.JobLive,
			})
			if err != nil {
				t.Fatal(err)
			}
			initial := testInfo("live", job.URL)
			next := initial
			if tt.mutate != nil {
				tt.mutate(&next)
			}
			resolver := &changingLiveResolver{initial: initial, next: next, nextErr: tt.probeErr}
			archive := &liveArchive{files: make(map[string]bool)}
			runner := LiveArchiver{
				Job: job, Recorder: &fakeLiveRecorder{batches: [][]int{{1}}}, Resolver: resolver,
				Archive: archive, Segments: store, Items: fakeItems{}, WorkDir: t.TempDir(),
			}
			report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, Options{})
			if err != nil || len(report.Results) != 1 || report.Results[0].Err == nil {
				t.Fatalf("publication result = %+v, %v", report, err)
			}
			if tt.wantErr != nil && !errors.Is(report.Results[0].Err, tt.wantErr) {
				t.Fatalf("unexpected policy error: %v", report.Results[0].Err)
			}
			if tt.probeErr != nil && !errors.Is(report.Results[0].Err, tt.probeErr) {
				t.Fatalf("unexpected probe error: %v", report.Results[0].Err)
			}
			assertLiveSegmentRetained(t, store, job.ID, archive)
		})
	}
}

func assertLiveSegmentRetained(t *testing.T, store ports.LiveSegmentStore, jobID string, archive *liveArchive) {
	t.Helper()
	checkpoints, err := store.ListLiveSegments(t.Context(), jobID)
	if err != nil || len(checkpoints) != 1 || !checkpoints[0].UploadedAt.IsZero() ||
		len(archive.uploads) != 0 || len(archive.appends) != 0 {
		t.Fatalf("segment was published or lost: %+v, %v", checkpoints, err)
	}
}

func TestLiveArchiverDoesNotPublishChatAfterAccessChanges(t *testing.T) {
	store := openDispatchStore(t, time.Now)
	job := domain.Job{ID: "live", URL: "https://www.youtube.com/watch?v=live"}
	initial := testInfo("live", job.URL)
	restricted := initial
	restricted.Availability = "private"
	archive := &liveArchive{files: make(map[string]bool)}
	runner := LiveArchiver{
		Job: job, Recorder: &fakeLiveRecorder{batches: [][]int{{}}, chatFile: true},
		Resolver: &changingLiveResolver{initial: initial, next: restricted},
		Archive:  archive, Segments: store, Items: fakeItems{}, WorkDir: t.TempDir(),
		Chat: domain.ChatMessages, ChatProcessor: &livechat.Processor{},
	}
	report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, Options{})
	if err != nil || len(report.Results) != 1 || !errors.Is(report.Results[0].Err, domain.ErrNotPublic) ||
		len(archive.appends) != 0 || len(archive.uploads) != 0 {
		t.Fatalf("chat publication result = %+v, %v", report, err)
	}
}

func TestLiveArchiverUsesPerRunFetchOptions(t *testing.T) {
	store := openDispatchStore(t, time.Now)
	job := domain.Job{ID: "live", URL: "https://www.youtube.com/watch?v=live"}
	info := testInfo("live", job.URL)
	resolver := &liveAccessResolver{Resolver: &fakeResolver{infos: map[string]domain.Info{job.URL: info}}}
	recorder := &fakeLiveRecorder{batches: [][]int{{}}}
	runner := LiveArchiver{
		Job: job, Recorder: recorder, Resolver: resolver,
		Archive: &liveArchive{files: make(map[string]bool)}, Segments: store,
		Items: fakeItems{}, WorkDir: t.TempDir(),
	}
	fetch := domain.FetchOptions{CookieData: []byte("cookies"), Proxy: "http://proxy.test:8080"}
	report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, Options{Fetch: fetch})
	if err != nil {
		t.Fatal(err)
	}
	requireLiveResult(t, report, StatusDone)
	if string(resolver.fetch.CookieData) != "cookies" || resolver.fetch.Proxy != fetch.Proxy {
		t.Fatalf("probe received incorrect per-run fetch options")
	}
	if len(recorder.requests) != 1 || string(recorder.requests[0].Fetch.CookieData) != "cookies" ||
		recorder.requests[0].Fetch.Proxy != fetch.Proxy {
		t.Fatal("recorder received incorrect per-run fetch options")
	}
}
