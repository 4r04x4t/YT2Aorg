package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type fakeLiveRecorder struct {
	mu              sync.Mutex
	batches         [][]int
	requests        []ports.LiveRecordRequest
	liveStart       bool
	chatFile        bool
	unknownCoverage bool
}

func livePublicInfo(url string) domain.Info {
	info := testInfo("live1", url)
	info.Availability = "public"
	return info
}

func (r *fakeLiveRecorder) Record(
	ctx context.Context,
	request ports.LiveRecordRequest,
	segment func(context.Context, domain.LiveSegment) error,
) (ports.LiveRecordResult, error) {
	r.mu.Lock()
	index := len(r.requests)
	r.requests = append(r.requests, request)
	batch := r.batches[index]
	r.mu.Unlock()

	var previous string
	for offset, sequence := range batch {
		if previous != "" {
			if _, err := os.Stat(previous); !errors.Is(err, os.ErrNotExist) {
				return ports.LiveRecordResult{}, errors.New("closed segment remained after callback")
			}
		}
		path := filepath.Join(request.Dir, request.ID+"-"+sequenceName(sequence)+".mp4")
		if err := os.WriteFile(path, []byte("segment"), 0o600); err != nil {
			return ports.LiveRecordResult{}, err
		}
		start := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).Add(time.Duration(sequence-1) * 30 * time.Minute)
		current := domain.LiveSegment{
			JobID: request.JobID, Sequence: sequence, Name: filepath.Base(path), Path: path,
			StartedAt: start, EndedAt: start.Add(30 * time.Minute), Size: 7,
			CoverageKnown: !r.unknownCoverage, LiveFromStart: r.liveStart, CapturedAt: start,
		}
		if r.unknownCoverage {
			current.CapturedAt = time.Time{}
		}
		previous = path
		if err := segment(ctx, current); err != nil {
			return ports.LiveRecordResult{}, err
		}
		if offset == len(batch)-1 && ctx.Err() != nil {
			return ports.LiveRecordResult{}, ctx.Err()
		}
	}
	result := ports.LiveRecordResult{
		CoverageKnown:   !r.unknownCoverage,
		LiveFromStart:   r.liveStart,
		FirstCapturedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
		Ended:           true,
	}
	if r.unknownCoverage {
		result.FirstCapturedAt = time.Time{}
	}
	if r.chatFile {
		name := request.ID + ".live_chat.json"
		path := filepath.Join(request.Dir, name)
		data := []byte(`{"replayChatItemAction":{"actions":[]}}`)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return ports.LiveRecordResult{}, err
		}
		result.Files = []domain.File{{Name: name, Path: path, Size: int64(len(data))}}
	}
	return result, nil
}

type liveArchive struct {
	mu          sync.Mutex
	identifier  string
	files       map[string]bool
	uploads     []domain.Item
	appends     []domain.Item
	appendData  []string
	appendFails int
	// waitedInVain counts the checks that waited for a file nobody had sent.
	waitedInVain int
}

func (a *liveArchive) Find(
	_ context.Context,
	info domain.Info,
) (domain.ExistingItem, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.files) == 0 {
		return domain.ExistingItem{}, false, nil
	}
	return domain.ExistingItem{
		Identifier: "youtube-" + info.ID,
		URL:        "https://archive.org/details/youtube-" + info.ID,
		HasMedia:   true,
	}, true, nil
}

func (a *liveArchive) Upload(_ context.Context, item domain.Item) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.uploads = append(a.uploads, item)
	a.identifier = item.Identifier
	if a.files == nil {
		a.files = make(map[string]bool)
	}
	for _, file := range item.Files {
		a.files[file.Name] = true
	}
	return nil
}

func (a *liveArchive) Append(_ context.Context, item domain.Item) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.appends = append(a.appends, item)
	if a.appendFails > 0 {
		a.appendFails--
		return errors.New("append failed")
	}
	for _, file := range item.Files {
		data, err := os.ReadFile(file.Path) // #nosec G304 -- test files are under t.TempDir
		if err != nil {
			return err
		}
		a.appendData = append(a.appendData, string(data))
		a.files[file.Name] = true
	}
	return nil
}

func (a *liveArchive) Verify(_ context.Context, item domain.Item) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, file := range item.Files {
		if !a.files[file.Name] {
			// The real check waits for hours until the file is listed.
			a.waitedInVain++
			return errors.New("file not present")
		}
	}
	return nil
}

func (a *liveArchive) Present(_ context.Context, item domain.Item) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, file := range item.Files {
		if !a.files[file.Name] {
			return false, nil
		}
	}
	return true, nil
}

type liveFetchResolver struct {
	*fakeResolver
	fetch domain.FetchOptions
}

func (r *liveFetchResolver) Probe(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
	r.fetch = fetch
	return r.fakeResolver.Probe(ctx, url, fetch)
}

// TestLiveArchiverDoesNotWaitForFilesItHasNotSent: the check after an upload
// waits for hours until the archive lists a file. Before an upload it would
// always wait that long, for every segment, while the recording goes on.
func TestLiveArchiverDoesNotWaitForFilesItHasNotSent(t *testing.T) {
	store := openDispatchStore(t, time.Now)
	job, err := store.Enqueue(t.Context(), domain.Job{
		ID: "live-prompt", Kind: domain.JobLive, URL: "https://youtube.com/watch?v=live1",
	})
	if err != nil {
		t.Fatal(err)
	}
	archive := &liveArchive{files: make(map[string]bool)}
	runner := LiveArchiver{
		Job: job, Recorder: &fakeLiveRecorder{batches: [][]int{{1, 2}}, chatFile: true}, Archive: archive,
		Resolver: &fakeResolver{infos: map[string]domain.Info{job.URL: livePublicInfo(job.URL)}},
		Segments: store, Items: fakeItems{}, WorkDir: t.TempDir(), Chat: domain.ChatMessages,
		ChatProcessor: &livechat.Processor{},
	}
	report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	requireLiveResult(t, report, StatusDone)
	if len(archive.appends) < 2 || archive.waitedInVain != 0 {
		t.Errorf("%d appends, waited %d times for a file that was not sent yet, want 0", len(archive.appends), archive.waitedInVain)
	}
}

type changingLiveResolver struct {
	*fakeResolver
	calls    int
	changeAt int
	failWith error
	newID    string
}

func (r *changingLiveResolver) Probe(ctx context.Context, url string, fetch domain.FetchOptions) (domain.Info, error) {
	info, err := r.fakeResolver.Probe(ctx, url, fetch)
	r.calls++
	if r.calls >= r.changeAt {
		if r.failWith != nil {
			return domain.Info{}, r.failWith
		}
		if r.newID != "" {
			info.ID = r.newID
			return info, err
		}
		info.Availability = "subscriber_only"
	}
	return info, err
}

func TestLiveArchiverBlocksPublicationWhenAccessChanges(t *testing.T) {
	for _, ancillary := range []bool{false, true} {
		t.Run(fmt.Sprintf("ancillary=%t", ancillary), func(t *testing.T) {
			store := openDispatchStore(t, time.Now)
			job, err := store.Enqueue(t.Context(), domain.Job{
				ID: "live-changing", Kind: domain.JobLive, URL: "https://youtube.com/watch?v=live1",
			})
			if err != nil {
				t.Fatal(err)
			}
			resolver := &changingLiveResolver{
				fakeResolver: &fakeResolver{infos: map[string]domain.Info{job.URL: livePublicInfo(job.URL)}},
				changeAt:     3,
			}
			batch := []int{1, 2}
			if ancillary {
				batch = []int{1}
			}
			recorder := &fakeLiveRecorder{batches: [][]int{batch}, chatFile: ancillary}
			archive := &liveArchive{files: make(map[string]bool)}
			runner := LiveArchiver{
				Job: job, Recorder: recorder, Resolver: resolver, Archive: archive,
				Segments: store, Items: fakeItems{}, WorkDir: t.TempDir(), Chat: domain.ChatMessages,
				ChatProcessor: &livechat.Processor{},
			}
			report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			requireLiveResult(t, report, StatusBlocked)
			if !errors.Is(report.Results[0].Err, domain.ErrMembersOnly) {
				t.Fatalf("result = %+v", report.Results[0])
			}
			if len(archive.uploads) != 1 || len(archive.appends) != 0 {
				t.Fatalf("restricted content published: uploads=%d appends=%d", len(archive.uploads), len(archive.appends))
			}
			if !ancillary {
				segments, err := store.ListLiveSegments(t.Context(), job.ID)
				if err != nil {
					t.Fatal(err)
				}
				if len(segments) != 2 || !segments[1].UploadedAt.IsZero() {
					t.Fatalf("restricted segment checkpoint = %+v", segments)
				}
				if _, err := os.Stat(segments[1].Path); err != nil {
					t.Fatalf("restricted segment not retained: %v", err)
				}
			}
		})
	}
}

func TestLiveArchiverRechecksAccessBeforeRecoveringSegment(t *testing.T) {
	probeErr := errors.New("probe unavailable")
	for _, tc := range []struct {
		name       string
		failure    error
		newID      string
		wantStatus Status
		wantErr    error
	}{
		{name: "restricted", wantStatus: StatusBlocked, wantErr: domain.ErrMembersOnly},
		{name: "probe error", failure: probeErr, wantStatus: StatusFailed, wantErr: probeErr},
		{name: "identity changed", newID: "different", wantStatus: StatusBlocked, wantErr: domain.ErrAccessUnverified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := openDispatchStore(t, time.Now)
			job, err := store.Enqueue(t.Context(), domain.Job{
				ID: "live-recovery-policy", Kind: domain.JobLive, URL: "https://youtube.com/watch?v=live1",
			})
			if err != nil {
				t.Fatal(err)
			}
			work := t.TempDir()
			dir := filepath.Join(work, job.ID)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "live1-000001.mkv")
			if err := os.WriteFile(path, []byte("pending"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveLiveSegment(t.Context(), domain.LiveSegment{
				JobID: job.ID, Sequence: 1, Name: filepath.Base(path), Path: path,
				StartedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
				EndedAt:   time.Date(2026, 12, 10, 12, 30, 0, 0, time.UTC),
			}); err != nil {
				t.Fatal(err)
			}
			resolver := &changingLiveResolver{
				fakeResolver: &fakeResolver{infos: map[string]domain.Info{job.URL: livePublicInfo(job.URL)}},
				changeAt:     2, failWith: tc.failure, newID: tc.newID,
			}
			recorder := &fakeLiveRecorder{batches: [][]int{{}}}
			archive := &liveArchive{files: make(map[string]bool)}
			runner := LiveArchiver{
				Job: job, Recorder: recorder, Resolver: resolver, Archive: archive,
				Segments: store, Items: fakeItems{}, WorkDir: work,
			}
			report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			requireLiveResult(t, report, tc.wantStatus)
			if !errors.Is(report.Results[0].Err, tc.wantErr) ||
				len(recorder.requests) != 0 || len(archive.uploads) != 0 || len(archive.appends) != 0 {
				t.Fatalf("unsafe recovery: %+v", report.Results[0])
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("pending segment not retained: %v", err)
			}
		})
	}
}

func TestLiveArchiverChecksAccessAndUsesRuntimeFetch(t *testing.T) {
	for _, tc := range []struct {
		name         string
		availability string
		age          int
		cookies      string
		include      bool
		dryRun       bool
		status       Status
		wantErr      error
	}{
		{name: "subscriber", availability: "subscriber_only", include: true, status: StatusBlocked, wantErr: domain.ErrMembersOnly},
		{name: "subscriber dry run", availability: "subscriber_only", include: true, dryRun: true, status: StatusBlocked, wantErr: domain.ErrMembersOnly},
		{name: "premium", availability: "premium_only", status: StatusBlocked, wantErr: domain.ErrMembersOnly},
		{name: "needs auth", availability: "needs_auth", cookies: "/cookies", status: StatusBlocked, wantErr: domain.ErrAccessUnverified},
		{name: "private", availability: "private", cookies: "/cookies", status: StatusBlocked, wantErr: domain.ErrAccessUnverified},
		{name: "unlisted", availability: "unlisted", status: StatusBlocked, wantErr: domain.ErrAccessUnverified},
		{name: "unknown", availability: "", status: StatusBlocked, wantErr: domain.ErrAccessUnverified},
		{name: "unexpected", availability: "unexpected", status: StatusBlocked, wantErr: domain.ErrAccessUnverified},
		{name: "age without cookies", availability: "public", age: 18, status: StatusBlocked, wantErr: domain.ErrAgeRestricted},
		{name: "age with cookies", availability: "public", age: 18, cookies: "/cookies", status: StatusDone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := openDispatchStore(t, time.Now)
			job, err := store.Enqueue(t.Context(), domain.Job{
				ID: "live-policy", Kind: domain.JobLive, URL: "https://youtube.com/watch?v=live1",
			})
			if err != nil {
				t.Fatal(err)
			}
			info := livePublicInfo(job.URL)
			info.Availability, info.AgeLimit = tc.availability, tc.age
			resolver := &liveFetchResolver{fakeResolver: &fakeResolver{
				infos: map[string]domain.Info{job.URL: info},
			}}
			recorder := &fakeLiveRecorder{batches: [][]int{{1}}}
			archive := &liveArchive{files: make(map[string]bool)}
			runner := LiveArchiver{
				Job: job, Recorder: recorder, Resolver: resolver,
				Archive: archive, Segments: store, Items: fakeItems{}, WorkDir: t.TempDir(),
			}
			fetch := domain.FetchOptions{CookiesFile: tc.cookies, Proxy: "http://example.test:8080"}
			report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, Options{
				Fetch: fetch, IncludeMembersOnly: tc.include, DryRun: tc.dryRun,
			})
			if err != nil {
				t.Fatal(err)
			}
			requireLiveResult(t, report, tc.status)
			if !errors.Is(report.Results[0].Err, tc.wantErr) ||
				resolver.fetch.CookiesFile != fetch.CookiesFile || resolver.fetch.Proxy != fetch.Proxy {
				t.Fatalf("result=%+v probe fetch=%+v", report.Results[0], resolver.fetch)
			}
			if tc.wantErr != nil {
				if len(recorder.requests) != 0 || len(archive.uploads) != 0 || len(archive.appends) != 0 {
					t.Fatal("restricted live stream reached recorder or archive")
				}
			} else if len(recorder.requests) != 1 ||
				recorder.requests[0].Fetch.CookiesFile != fetch.CookiesFile ||
				recorder.requests[0].Fetch.Proxy != fetch.Proxy {
				t.Fatalf("recorder fetch = %+v", recorder.requests)
			}
		})
	}
}

func TestLiveArchiverDryRunDoesNotRecordOrRecoverSegments(t *testing.T) {
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprintf("pending=%t", pending), func(t *testing.T) {
			now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
			store := openDispatchStore(t, func() time.Time { return now })
			job, err := store.Enqueue(t.Context(), domain.Job{
				ID: "live-dry", Kind: domain.JobLive, URL: "https://youtube.com/watch?v=live1",
			})
			if err != nil {
				t.Fatal(err)
			}
			work := t.TempDir()
			dir := filepath.Join(work, job.ID)
			path := filepath.Join(dir, "live1-000001.mkv")
			if pending {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("pending"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := store.SaveLiveSegment(t.Context(), domain.LiveSegment{
					JobID: job.ID, Sequence: 1, Name: filepath.Base(path), Path: path,
					StartedAt: now, EndedAt: now.Add(time.Minute),
				}); err != nil {
					t.Fatal(err)
				}
			}
			archive := &liveArchive{files: make(map[string]bool)}
			recorder := &fakeLiveRecorder{batches: [][]int{{1}}}
			runner := LiveArchiver{
				Job: job, Recorder: recorder,
				Resolver: &fakeResolver{infos: map[string]domain.Info{job.URL: livePublicInfo(job.URL)}},
				Archive:  archive, Segments: store, Items: fakeItems{}, WorkDir: work,
			}
			report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, Options{DryRun: true})
			if err != nil {
				t.Fatal(err)
			}
			requireLiveResult(t, report, StatusPlanned)
			if len(recorder.requests) != 0 || len(archive.uploads) != 0 || len(archive.appends) != 0 {
				t.Fatal("dry run recorded or uploaded media")
			}
			if pending {
				data, err := os.ReadFile(path) // #nosec G304 -- path is under t.TempDir
				if err != nil || string(data) != "pending" {
					t.Fatalf("pending segment changed: %q, %v", data, err)
				}
			} else if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("dry run created a work directory: %v", err)
			}
		})
	}
}

type incompleteLiveArchive struct {
	*liveArchive
}

func (a *incompleteLiveArchive) Find(_ context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	return domain.ExistingItem{Identifier: "youtube-" + info.ID}, true, nil
}

func TestLiveArchiverRespectsIncompleteItemPolicy(t *testing.T) {
	for _, fill := range []bool{false, true} {
		t.Run(fmt.Sprintf("fill=%t", fill), func(t *testing.T) {
			store := openDispatchStore(t, time.Now)
			job, err := store.Enqueue(t.Context(), domain.Job{
				ID: "live-incomplete", Kind: domain.JobLive, URL: "https://youtube.com/watch?v=live1",
			})
			if err != nil {
				t.Fatal(err)
			}
			archive := &incompleteLiveArchive{liveArchive: &liveArchive{files: make(map[string]bool)}}
			recorder := &fakeLiveRecorder{batches: [][]int{{1}}}
			runner := LiveArchiver{
				Job: job, Recorder: recorder,
				Resolver: &fakeResolver{infos: map[string]domain.Info{job.URL: livePublicInfo(job.URL)}},
				Archive:  archive, Segments: store, Items: fakeItems{}, WorkDir: t.TempDir(),
			}
			report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, Options{FillIncomplete: fill})
			if err != nil {
				t.Fatal(err)
			}
			if fill {
				requireLiveResult(t, report, StatusDone)
				if len(archive.appends) != 1 {
					t.Fatalf("appends = %d, want 1", len(archive.appends))
				}
			} else {
				requireLiveResult(t, report, StatusBlocked)
				if !errors.Is(report.Results[0].Err, domain.ErrIncompleteItem) ||
					len(recorder.requests) != 0 || len(archive.appends) != 0 {
					t.Fatalf("incomplete item not blocked: %+v", report.Results[0])
				}
			}
		})
	}
}

func TestLiveArchiverRecoversOwnIncompleteItem(t *testing.T) {
	store := openDispatchStore(t, time.Now)
	job, err := store.Enqueue(t.Context(), domain.Job{
		ID: "live-retry", Kind: domain.JobLive, URL: "https://youtube.com/watch?v=live1",
	})
	if err != nil {
		t.Fatal(err)
	}
	archive := &incompleteLiveArchive{liveArchive: &liveArchive{
		files: make(map[string]bool), appendFails: 1,
	}}
	runner := LiveArchiver{
		Job: job, Recorder: &fakeLiveRecorder{batches: [][]int{{1}, {}}},
		Resolver: &fakeResolver{infos: map[string]domain.Info{job.URL: livePublicInfo(job.URL)}},
		Archive:  archive, Segments: store, Items: fakeItems{}, WorkDir: t.TempDir(),
	}
	report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, Options{FillIncomplete: true})
	if err != nil {
		t.Fatal(err)
	}
	requireLiveResult(t, report, StatusFailed)
	report, err = runner.ArchiveMany(t.Context(), []string{job.URL}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	requireLiveResult(t, report, StatusDone)
	segments, err := store.ListLiveSegments(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	requireLiveCheckpoints(t, segments, true)
}

func TestLiveArchiverRetriesOnlyFailedSegment(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	job, err := store.Enqueue(t.Context(), domain.Job{
		ID: "live-job", Kind: domain.JobLive,
		URL:     "https://www.youtube.com/watch?v=live1",
		Options: domain.JobOptions{Collection: "preservation"},
	})
	if err != nil {
		t.Fatal(err)
	}
	info := livePublicInfo(job.URL)
	info.LiveStatus = "is_live"
	resolver := &fakeResolver{infos: map[string]domain.Info{job.URL: info}}
	recorder := &fakeLiveRecorder{
		batches:   [][]int{{1, 2}, {3}},
		liveStart: true,
	}
	archive := &liveArchive{
		files:       make(map[string]bool),
		appendFails: 1,
	}
	var done Event
	runner := LiveArchiver{
		Job: job, Recorder: recorder, Resolver: resolver, Archive: archive,
		Segments: store, Items: fakeItems{}, WorkDir: t.TempDir(),
		SegmentDuration: 30 * time.Minute,
		OnEvent: func(event Event) {
			if event.Kind == EventDone {
				done = event
			}
		},
	}

	report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, jobOptions(job.Options))
	if err != nil {
		t.Fatal(err)
	}
	requireLiveResult(t, report, StatusFailed)
	segments, err := store.ListLiveSegments(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	requireLiveCheckpoints(t, segments, true, false)
	if err := os.WriteFile(segments[1].Path, []byte("original segment"), 0o600); err != nil {
		t.Fatal(err)
	}

	archive.mu.Lock()
	archive.appendFails = 1
	archive.mu.Unlock()
	report, err = runner.ArchiveMany(t.Context(), []string{job.URL}, jobOptions(job.Options))
	if err != nil {
		t.Fatal(err)
	}
	requireLiveResult(t, report, StatusFailed)
	recorder.mu.Lock()
	requests := len(recorder.requests)
	recorder.mu.Unlock()
	if requests != 1 {
		t.Fatalf("recordings started despite failed recovery: %d", requests)
	}

	report, err = runner.ArchiveMany(t.Context(), []string{job.URL}, jobOptions(job.Options))
	if err != nil {
		t.Fatal(err)
	}
	requireLiveResult(t, report, StatusDone)
	requireLiveFromStart(t, report.Results[0].Metadata, archive.uploads[0].Metadata, done)
	segments, err = store.ListLiveSegments(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	requireLiveCheckpoints(t, segments, true, true, true)
	archive.mu.Lock()
	uploads, appends := len(archive.uploads), len(archive.appends)
	data := append([]string(nil), archive.appendData...)
	archive.mu.Unlock()
	if uploads != 1 || appends != 4 || len(data) != 2 || data[0] != "original segment" {
		t.Fatalf("uploads=%d appends(attempts)=%d data=%q", uploads, appends, data)
	}
	recorder.mu.Lock()
	resume := recorder.requests[1].ResumeSequence
	recorder.mu.Unlock()
	if resume != 3 {
		t.Fatalf("resume sequence = %d, want 3", resume)
	}
}

func requireLiveFromStart(t *testing.T, result, upload domain.Metadata, done Event) {
	t.Helper()
	if result.Get("live_from_start") != "true" || upload.Get("live_from_start") != "true" ||
		!done.LiveCoverageSet || !done.LiveFromStart {
		t.Fatalf("known coverage not reported: result=%v upload=%v event=%+v", result, upload, done)
	}
}

func TestLiveArchiverOmitsUnknownCoverage(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	job, err := store.Enqueue(t.Context(), domain.Job{
		ID: "live-unknown", Kind: domain.JobLive, URL: "https://youtube.com/watch?v=live1",
	})
	if err != nil {
		t.Fatal(err)
	}
	archive := &liveArchive{files: make(map[string]bool)}
	var done Event
	runner := LiveArchiver{
		Job: job, Recorder: &fakeLiveRecorder{batches: [][]int{{1}}, unknownCoverage: true},
		Resolver: &fakeResolver{infos: map[string]domain.Info{job.URL: livePublicInfo(job.URL)}},
		Archive:  archive, Segments: store, Items: fakeItems{}, WorkDir: t.TempDir(),
		OnEvent: func(event Event) {
			if event.Kind == EventDone {
				done = event
			}
		},
	}
	report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	requireLiveResult(t, report, StatusDone)
	if report.Results[0].Metadata.Get("live_from_start") != "" ||
		report.Results[0].Metadata.Get("first_captured_at") != "" ||
		archive.uploads[0].Metadata.Get("live_from_start") != "" ||
		archive.uploads[0].Metadata.Get("first_captured_at") != "" ||
		done.LiveCoverageSet || !done.FirstCapturedAt.IsZero() {
		t.Fatalf("unknown coverage was reported: result=%v upload=%v event=%+v",
			report.Results[0].Metadata, archive.uploads[0].Metadata, done)
	}
}

func TestLiveArchiverReportsKnownPartialCoverage(t *testing.T) {
	store := openDispatchStore(t, time.Now)
	job, err := store.Enqueue(t.Context(), domain.Job{
		ID: "live-partial", Kind: domain.JobLive, URL: "https://youtube.com/watch?v=live1",
	})
	if err != nil {
		t.Fatal(err)
	}
	archive := &liveArchive{files: make(map[string]bool)}
	runner := LiveArchiver{
		Job: job, Recorder: &fakeLiveRecorder{batches: [][]int{{1}}},
		Resolver: &fakeResolver{infos: map[string]domain.Info{job.URL: livePublicInfo(job.URL)}},
		Archive:  archive, Segments: store, Items: fakeItems{}, WorkDir: t.TempDir(),
	}
	report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	requireLiveResult(t, report, StatusDone)
	for _, metadata := range []domain.Metadata{report.Results[0].Metadata, archive.uploads[0].Metadata} {
		if metadata.Get("live_from_start") != "false" ||
			metadata.Get("first_captured_at") != "2026-12-10T12:00:00Z" {
			t.Fatalf("known partial coverage = %v", metadata)
		}
	}
}

type outsideLiveRecorder struct{}

func (outsideLiveRecorder) Record(
	ctx context.Context,
	request ports.LiveRecordRequest,
	segment func(context.Context, domain.LiveSegment) error,
) (ports.LiveRecordResult, error) {
	path := filepath.Join(request.Dir, "..", "outside.mp4")
	if err := os.WriteFile(path, []byte("outside"), 0o600); err != nil {
		return ports.LiveRecordResult{}, err
	}
	start := time.Now()
	err := segment(ctx, domain.LiveSegment{
		JobID: request.JobID, Sequence: 1, Name: "outside.mp4", Path: path,
		StartedAt: start, EndedAt: start.Add(time.Minute),
	})
	return ports.LiveRecordResult{}, err
}

func TestLiveArchiverValidatesInputsAndPrivatePaths(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	job, err := store.Enqueue(t.Context(), domain.Job{
		Kind: domain.JobLive, URL: "https://example.test/live",
		Options: domain.JobOptions{Collection: "preservation"},
	})
	if err != nil {
		t.Fatal(err)
	}
	info := domain.Info{
		ID: "live", Extractor: "generic", WebpageURL: job.URL,
		LiveStatus: "is_live", Availability: "public",
	}
	base := LiveArchiver{
		Job: job, Recorder: &fakeLiveRecorder{batches: [][]int{{1}}},
		Resolver: &fakeResolver{infos: map[string]domain.Info{job.URL: info}},
		Archive:  &liveArchive{files: make(map[string]bool)},
		Segments: store, Items: fakeItems{}, WorkDir: t.TempDir(),
	}
	tests := []struct {
		name   string
		mutate func(*LiveArchiver)
	}{
		{name: "recorder", mutate: func(value *LiveArchiver) { value.Recorder = nil }},
		{name: "resolver", mutate: func(value *LiveArchiver) { value.Resolver = nil }},
		{name: "archive", mutate: func(value *LiveArchiver) { value.Archive = nil }},
		{name: "segments", mutate: func(value *LiveArchiver) { value.Segments = nil }},
		{name: "items", mutate: func(value *LiveArchiver) { value.Items = nil }},
		{name: "directory", mutate: func(value *LiveArchiver) { value.WorkDir = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value := base
			tt.mutate(&value)
			if _, err := value.ArchiveMany(t.Context(), []string{job.URL}, Options{}); err == nil {
				t.Fatal("invalid archiver accepted")
			}
		})
	}
	if _, err := base.ArchiveMany(t.Context(), []string{job.URL, job.URL}, Options{}); err == nil {
		t.Fatal("multiple URLs accepted")
	}

	outside := base
	outside.Recorder = outsideLiveRecorder{}
	report, err := outside.ArchiveMany(t.Context(), []string{job.URL}, Options{Collection: "preservation"})
	if err != nil {
		t.Fatal(err)
	}
	if report.Count(StatusFailed) != 1 {
		t.Fatalf("outside report = %+v", report)
	}
}

func TestLiveArchiverDoesNotModifyExistingUnknownItem(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	job, err := store.Enqueue(t.Context(), domain.Job{
		ID: "live-job", Kind: domain.JobLive, URL: "https://www.youtube.com/watch?v=live1",
		Options: domain.JobOptions{Collection: "preservation"},
	})
	if err != nil {
		t.Fatal(err)
	}
	info := livePublicInfo(job.URL)
	info.LiveStatus = "is_live"
	archive := &liveArchive{
		files: map[string]bool{"existing.mp4": true},
	}
	recorder := &fakeLiveRecorder{batches: [][]int{{1}}}
	runner := LiveArchiver{
		Job: job, Recorder: recorder,
		Resolver: &fakeResolver{infos: map[string]domain.Info{job.URL: info}},
		Archive:  archive, Segments: store, Items: fakeItems{}, WorkDir: t.TempDir(),
	}
	report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, jobOptions(job.Options))
	if err != nil {
		t.Fatal(err)
	}
	if report.Count(StatusSkipped) != 1 || len(recorder.requests) != 0 {
		t.Fatalf("report=%+v requests=%d", report, len(recorder.requests))
	}
}

func TestLiveArchiverAppendsRenderedChatToSameItem(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	job, err := store.Enqueue(t.Context(), domain.Job{
		ID: "live-job", Kind: domain.JobLive,
		URL:     "https://example.test/live",
		Options: domain.JobOptions{Collection: "preservation", Chat: domain.ChatMessages},
	})
	if err != nil {
		t.Fatal(err)
	}
	info := domain.Info{ID: "live", Extractor: "generic", WebpageURL: job.URL, LiveStatus: "is_live", Availability: "public"}
	archive := &liveArchive{files: make(map[string]bool)}
	recorder := &fakeLiveRecorder{batches: [][]int{{1}}, chatFile: true}
	runner := LiveArchiver{
		Job: job, Recorder: recorder,
		Resolver: &fakeResolver{infos: map[string]domain.Info{job.URL: info}},
		Archive:  archive, Segments: store, Items: fakeItems{},
		WorkDir: t.TempDir(), Chat: domain.ChatMessages,
		ChatProcessor: &livechat.Processor{},
	}
	report, err := runner.ArchiveMany(t.Context(), []string{job.URL}, jobOptions(job.Options))
	if err != nil {
		t.Fatal(err)
	}
	requireLiveResult(t, report, StatusDone)
	archive.mu.Lock()
	appends := archive.appends
	archive.mu.Unlock()
	foundHTML := false
	for _, append := range appends {
		for _, file := range append.Files {
			if strings.HasSuffix(file.Name, ".live_chat.html") {
				foundHTML = true
			}
		}
	}
	if !foundHTML {
		t.Fatalf("chat side files not appended: %+v", appends)
	}
}

func sequenceName(sequence int) string {
	return fmt.Sprintf("%06d", sequence)
}

func requireLiveResult(t *testing.T, report Report, status Status) {
	t.Helper()
	if report.Count(status) != 1 {
		t.Fatalf("report = %+v, want %s", report, status)
	}
}

func requireLiveCheckpoints(t *testing.T, segments []domain.LiveSegment, uploaded ...bool) {
	t.Helper()
	if len(segments) != len(uploaded) {
		t.Fatalf("checkpoints = %+v, want %d", segments, len(uploaded))
	}
	for index, want := range uploaded {
		if got := !segments[index].UploadedAt.IsZero(); got != want {
			t.Fatalf("segment %d uploaded=%t want %t", index+1, got, want)
		}
	}
}
