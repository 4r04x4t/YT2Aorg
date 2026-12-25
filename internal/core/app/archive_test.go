package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/budget"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	videoURL   = "https://www.youtube.com/watch?v=aaaaaaaaaaa"
	video2URL  = "https://www.youtube.com/watch?v=bbbbbbbbbbb"
	channelURL = "https://www.youtube.com/@example/videos"
)

func testInfo(id, url string) domain.Info {
	return domain.Info{ID: id, Extractor: "youtube", WebpageURL: url, Title: "Title " + id,
		FilesizeApprox: 100, Raw: []byte(`{"id":"` + id + `","ip":"203.0.113.7","format_id":"18","url":"https://media.example/` + id + `.mp4"}`)}
}

type env struct {
	resolver   *fakeResolver
	downloader *fakeDownloader
	archive    *fakeArchive
	disk       fakeDisk
	items      fakeItems
	events     []Event
}

func newEnv() *env {
	a, b := testInfo("aaaaaaaaaaa", videoURL), testInfo("bbbbbbbbbbb", video2URL)
	return &env{
		resolver: &fakeResolver{
			entries: map[string][]ports.Entry{
				videoURL:   {{ID: a.ID, Extractor: "youtube", URL: videoURL}},
				video2URL:  {{ID: b.ID, Extractor: "youtube", URL: video2URL}},
				channelURL: {{ID: a.ID, Extractor: "youtube", URL: videoURL}, {ID: b.ID, Extractor: "youtube", URL: video2URL}},
			},
			infos: map[string]domain.Info{videoURL: a, video2URL: b},
		},
		downloader: &fakeDownloader{infos: map[string]domain.Info{videoURL: a, video2URL: b}},
		archive:    &fakeArchive{existing: map[string]domain.ExistingItem{}},
		disk:       fakeDisk{free: 1 << 30},
	}
}

func (e *env) archiver(t *testing.T) *Archiver {
	t.Helper()
	return &Archiver{
		Resolver: e.resolver, Downloader: e.downloader, Store: e.archive, Disk: e.disk, Items: e.items,
		WorkDir: t.TempDir(), OnEvent: func(ev Event) { e.events = append(e.events, ev) },
	}
}

func statuses(rep Report) []Status {
	out := make([]Status, 0, len(rep.Results))
	for _, r := range rep.Results {
		out = append(out, r.Status)
	}
	return out
}

func TestArchiveUploadsNewVideo(t *testing.T) {
	e := newEnv()
	a := e.archiver(t)
	rep, err := a.Archive(context.Background(), videoURL, Options{Collection: "opensource_movies"})
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(rep); len(got) != 1 || got[0] != StatusDone {
		t.Fatalf("statuses = %v", got)
	}
	if len(e.archive.uploaded) != 1 {
		t.Fatalf("uploads = %d", len(e.archive.uploaded))
	}
	item := e.archive.uploaded[0]
	if item.Identifier != "youtube-aaaaaaaaaaa" || item.Metadata.Get("collection") != "opensource_movies" {
		t.Errorf("item = %+v", item)
	}
	if got := e.archive.infoAtUpload[item.Identifier]; got != `{"scrubbed":true}` {
		t.Errorf("info.json at upload = %q, want scrubbed", got)
	}
	for _, f := range item.Files {
		if _, err := os.Stat(f.Path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s not deleted after upload", f.Name)
		}
	}
	if rep.Results[0].ItemURL != "https://archive.org/details/youtube-aaaaaaaaaaa" {
		t.Errorf("ItemURL = %q", rep.Results[0].ItemURL)
	}
}

type workDirBarrierDownloader struct {
	dirs    chan string
	release chan struct{}
}

func (d workDirBarrierDownloader) Download(ctx context.Context, _ string, dir string, _ domain.FetchOptions) (ports.Download, error) {
	d.dirs <- dir
	select {
	case <-d.release:
		return ports.Download{}, errors.New("stop test download")
	case <-ctx.Done():
		return ports.Download{}, ctx.Err()
	}
}

func TestTransferUsesIsolatedWorkDirectories(t *testing.T) {
	base := t.TempDir()
	legacy := filepath.Join(base, "youtube-aaaaaaaaaaa")
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(legacy, "keep")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	downloader := workDirBarrierDownloader{dirs: make(chan string, 2), release: make(chan struct{})}
	a := &Archiver{Downloader: downloader}
	results := make(chan Result, 2)
	for range 2 {
		go func() {
			res := Result{URL: videoURL, Identifier: "youtube-aaaaaaaaaaa"}
			results <- a.transfer(t.Context(), &res, Options{}, base, existingState{})
		}()
	}
	first, second := <-downloader.dirs, <-downloader.dirs
	close(downloader.release)
	<-results
	<-results
	if first == second {
		t.Errorf("concurrent transfers shared work directory %s", first)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Errorf("pre-existing directory was modified: %v", err)
	}
	for _, dir := range []string{first, second} {
		if dir != legacy {
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("transfer directory %s was not removed: %v", dir, err)
			}
		}
	}
}

func TestArchiveOptionsKeepConcurrentEventsIsolated(t *testing.T) {
	t.Parallel()

	e := newEnv()
	archiver := e.archiver(t)
	var (
		mu     sync.Mutex
		events = map[string][]Event{}
		wg     sync.WaitGroup
	)
	wg.Add(2)
	for _, url := range []string{videoURL, video2URL} {
		go func() {
			defer wg.Done()
			opts := Options{DryRun: true, OnEvent: func(event Event) {
				mu.Lock()
				events[url] = append(events[url], event)
				mu.Unlock()
			}}
			if _, err := archiver.Archive(t.Context(), url, opts); err != nil {
				t.Errorf("archive %s: %v", url, err)
			}
		}()
	}
	wg.Wait()
	for _, eventsForRun := range events {
		if len(eventsForRun) == 0 {
			t.Fatal("run received no events")
		}
		url := eventsForRun[0].URL
		for _, event := range eventsForRun {
			if event.URL != url {
				t.Fatalf("event crossed runs: %q and %q", url, event.URL)
			}
		}
	}
}

func TestArchiveSkipsExistingWithoutProbeOrDownload(t *testing.T) {
	e := newEnv()
	e.archive.existing["youtube-aaaaaaaaaaa"] = domain.ExistingItem{Identifier: "youtube-aaaaaaaaaaa", URL: "https://archive.org/details/youtube-aaaaaaaaaaa", HasMedia: true}
	rep, err := e.archiver(t).Archive(context.Background(), videoURL, Options{})
	if err != nil {
		t.Fatal(err)
	}
	r := rep.Results[0]
	if r.Status != StatusSkipped || !errors.Is(r.Err, domain.ErrAlreadyArchived) || r.ItemURL == "" {
		t.Fatalf("result = %+v", r)
	}
	if len(e.resolver.probed) != 0 || len(e.downloader.downloaded) != 0 || len(e.archive.uploaded) != 0 {
		t.Errorf("probed=%v downloaded=%v uploaded=%d", e.resolver.probed, e.downloader.downloaded, len(e.archive.uploaded))
	}
}

func TestArchiveBlocksUnverifiedRetryAgainstExistingItem(t *testing.T) {
	for _, lateMatch := range []bool{false, true} {
		for _, hasMedia := range []bool{false, true} {
			t.Run(fmt.Sprintf("late=%t/media=%t", lateMatch, hasMedia), func(t *testing.T) {
				e := newEnv()
				const identifier = "youtube-aaaaaaaaaaa"
				e.archive.existing[identifier] = domain.ExistingItem{
					Identifier: identifier, HasMedia: hasMedia,
				}
				if lateMatch {
					e.resolver.entries[videoURL][0].Extractor = "other"
				}
				report, err := e.archiver(t).Archive(t.Context(), videoURL, Options{
					FillIncomplete: true, ResumeIdentifier: identifier, UnverifiedItemIdentifier: identifier,
				})
				if err != nil {
					t.Fatal(err)
				}
				result := report.Results[0]
				if result.Status != StatusBlocked || !errors.Is(result.Err, domain.ErrItemOwnershipUnverified) {
					t.Fatalf("result = %+v", result)
				}
				if len(e.downloader.downloaded) != 0 || len(e.archive.uploaded) != 0 {
					t.Fatal("unverified existing item reached download or upload")
				}
			})
		}
	}
}

func TestArchiveRetriesWhenUnverifiedItemDoesNotExist(t *testing.T) {
	e := newEnv()
	report, err := e.archiver(t).Archive(t.Context(), videoURL, Options{
		UnverifiedItemIdentifier: "youtube-aaaaaaaaaaa",
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Results[0].Status != StatusDone || len(e.archive.uploaded) != 1 {
		t.Fatalf("result = %+v, uploads = %d", report.Results[0], len(e.archive.uploaded))
	}
}

func TestArchiveDoesNotResumeAnEmptyIdentifier(t *testing.T) {
	e := newEnv()
	e.archive.existing["youtube-aaaaaaaaaaa"] = domain.ExistingItem{HasMedia: true}
	report, err := e.archiver(t).Archive(t.Context(), videoURL, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Results[0].Status != StatusSkipped || len(e.archive.uploaded) != 0 {
		t.Fatalf("result = %+v, uploads = %d", report.Results[0], len(e.archive.uploaded))
	}
}

func TestArchiveResumesAnInterruptedUploadOneFileAtATime(t *testing.T) {
	t.Parallel()

	for _, crashAfter := range []int{0, 1} {
		t.Run(fmt.Sprintf("after file %d", crashAfter+1), func(t *testing.T) {
			e := newEnv()
			store := &partialUploadArchive{
				existing:   map[string]domain.ExistingItem{},
				crashAfter: crashAfter,
			}
			archiver := &Archiver{
				Resolver: e.resolver, Downloader: e.downloader, Store: store,
				Disk: e.disk, Items: e.items, WorkDir: t.TempDir(),
			}
			first, err := archiver.Archive(t.Context(), videoURL, Options{Collection: "preservation"})
			if err != nil {
				t.Fatal(err)
			}
			if len(first.Results) != 1 || first.Results[0].Status != StatusFailed {
				t.Fatalf("first report = %+v", first)
			}
			identifier := first.Results[0].Identifier
			second, err := archiver.Archive(t.Context(), videoURL, Options{
				Collection: "preservation", ResumeIdentifier: identifier,
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(second.Results) != 1 || second.Results[0].Status != StatusDone {
				t.Fatalf("resumed report = %+v", second)
			}
			if store.verifyFiles != 2 {
				t.Fatalf("verified files = %d, want 2", store.verifyFiles)
			}
			wantUploads := 2
			if crashAfter == 1 {
				wantUploads = 1
			}
			if store.uploadCalls != wantUploads {
				t.Fatalf("upload calls = %d, want %d", store.uploadCalls, wantUploads)
			}
		})
	}
}

func TestArchiveChannelProcessesEachVideoInTurn(t *testing.T) {
	e := newEnv()
	e.archive.existing["youtube-bbbbbbbbbbb"] = domain.ExistingItem{Identifier: "youtube-bbbbbbbbbbb", HasMedia: true}
	rep, err := e.archiver(t).Archive(context.Background(), channelURL, Options{Collection: "my_collection"})
	if err != nil {
		t.Fatal(err)
	}
	got := statuses(rep)
	if len(got) != 2 || got[0] != StatusDone || got[1] != StatusSkipped {
		t.Fatalf("statuses = %v", got)
	}
}

func TestArchiveChannelRequiresCollection(t *testing.T) {
	e := newEnv()
	_, err := e.archiver(t).Archive(context.Background(), channelURL, Options{})
	if !errors.Is(err, ErrCollectionRequired) {
		t.Fatalf("err = %v, want ErrCollectionRequired", err)
	}
	if _, err := newEnv().archiver(t).ArchiveMany(context.Background(), []string{videoURL, video2URL}, Options{}); !errors.Is(err, ErrCollectionRequired) {
		t.Fatalf("two links: err = %v, want ErrCollectionRequired", err)
	}
	// A plan sends nothing, so the user may look at it before choosing one.
	for name, plan := range map[string]func(*Archiver) (Report, error){
		"channel": func(a *Archiver) (Report, error) { return a.Archive(t.Context(), channelURL, Options{DryRun: true}) },
		"two links": func(a *Archiver) (Report, error) {
			return a.ArchiveMany(t.Context(), []string{videoURL, video2URL}, Options{DryRun: true})
		},
	} {
		e := newEnv()
		if report, err := plan(e.archiver(t)); err != nil || report.Count(StatusPlanned) != 2 || len(e.archive.uploaded) != 0 {
			t.Errorf("%s: report = %+v, err = %v", name, report, err)
		}
	}
}

func TestArchiveDryRunPlansWithoutSideEffects(t *testing.T) {
	e := newEnv()
	rep, err := e.archiver(t).Archive(context.Background(), videoURL, Options{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	r := rep.Results[0]
	if r.Status != StatusPlanned || r.Identifier != "youtube-aaaaaaaaaaa" || r.Metadata.Get("title") != "Title aaaaaaaaaaa" {
		t.Fatalf("result = %+v", r)
	}
	if len(e.downloader.downloaded) != 0 || len(e.archive.uploaded) != 0 {
		t.Error("dry run must not download or upload")
	}
}

func TestArchiveClassifiesFailures(t *testing.T) {
	tests := []struct {
		name       string
		mutate     func(*env)
		opts       Options
		wantStatus Status
		wantErr    error
	}{
		{name: "not enough disk", mutate: func(e *env) { e.disk.free = 50 }, wantStatus: StatusFailed, wantErr: domain.ErrNeedsSpace},
		{name: "disk check error", mutate: func(e *env) { e.disk.err = errors.New("statfs") }, wantStatus: StatusFailed},
		{name: "members-only skipped by default", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.Availability = "subscriber_only" }) }, wantStatus: StatusSkipped, wantErr: domain.ErrMembersOnly},
		{name: "age-restricted without cookies", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.AgeLimit = 18 }) }, wantStatus: StatusBlocked, wantErr: domain.ErrAgeRestricted},
		{name: "age-restricted with cookies downloads", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.AgeLimit = 18 }) }, opts: Options{Fetch: domain.FetchOptions{CookiesFile: "c.txt"}}, wantStatus: StatusDone},
		{name: "live not finished", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.LiveStatus = "is_live" }) }, wantStatus: StatusSkipped, wantErr: ErrLiveNotFinished},
		{name: "upcoming live", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.LiveStatus = "is_upcoming" }) }, wantStatus: StatusSkipped, wantErr: ErrLiveNotFinished},
		{name: "probe bot check", mutate: func(e *env) { e.resolver.probeErr = map[string]error{videoURL: domain.ErrBotCheck} }, wantStatus: StatusBlocked, wantErr: domain.ErrBotCheck},
		{name: "download unavailable", mutate: func(e *env) { e.downloader.err = map[string]error{videoURL: domain.ErrUnavailable} }, wantStatus: StatusFailed, wantErr: domain.ErrUnavailable},
		{name: "upload fails", mutate: func(e *env) { e.archive.uploadErr = errors.New("s3 down") }, wantStatus: StatusFailed},
		{name: "verify fails", mutate: func(e *env) { e.archive.verifyErr = errors.New("missing file") }, wantStatus: StatusFailed},
		{name: "scrub fails", mutate: func(e *env) { e.items.scrubErr = errors.New("bad json") }, wantStatus: StatusFailed},
		{name: "find fails", mutate: func(e *env) { e.archive.findErr = errors.New("ia down") }, wantStatus: StatusFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv()
			tt.mutate(e)
			rep, err := e.archiver(t).Archive(context.Background(), videoURL, tt.opts)
			if err != nil {
				t.Fatal(err)
			}
			r := rep.Results[0]
			if r.Status != tt.wantStatus {
				t.Fatalf("status = %s, want %s (err %v)", r.Status, tt.wantStatus, r.Err)
			}
			if tt.wantErr != nil && !errors.Is(r.Err, tt.wantErr) {
				t.Errorf("err = %v, want %v", r.Err, tt.wantErr)
			}
		})
	}
}

func TestArchiveNeverPublishesWhatIsNotForEverybody(t *testing.T) {
	for _, availability := range []string{"private", "subscriber_only", "premium_only", "a_new_kind"} {
		t.Run(availability, func(t *testing.T) {
			e := newEnv()
			setInfo(e, func(info *domain.Info) { info.Availability = availability })
			report, err := e.archiver(t).Archive(t.Context(), videoURL, Options{
				Fetch: domain.FetchOptions{CookiesFile: "session.txt"},
			})
			if err != nil {
				t.Fatal(err)
			}
			result := report.Results[0]
			if result.Status != StatusSkipped || !errors.Is(result.Err, domain.ErrMembersOnly) {
				t.Fatalf("result = %+v", result)
			}
			if len(e.downloader.downloaded) != 0 || len(e.archive.uploaded) != 0 {
				t.Fatal("closed content reached download or public upload")
			}
		})
	}
}

func TestDirectArchiveStillAllowsUnlistedVideo(t *testing.T) {
	e := newEnv()
	setInfo(e, func(info *domain.Info) { info.Availability = "unlisted" })
	report, err := e.archiver(t).Archive(t.Context(), videoURL, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Results[0].Status != StatusDone || len(e.archive.uploaded) != 1 {
		t.Fatalf("result = %+v, uploads = %d", report.Results[0], len(e.archive.uploaded))
	}
}

func TestQueuedArchiveBlocksNewlyLiveDownloadedVideo(t *testing.T) {
	e := newEnv()
	setInfo(e, func(info *domain.Info) { info.Availability = "public" })
	info := e.downloader.infos[videoURL]
	info.LiveStatus = "is_live"
	e.downloader.infos[videoURL] = info
	report, err := e.archiver(t).Archive(t.Context(), videoURL, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Results[0].Status != StatusSkipped || !errors.Is(report.Results[0].Err, ErrLiveNotFinished) ||
		len(e.archive.uploaded) != 0 {
		t.Fatalf("result = %+v, uploads = %d", report.Results[0], len(e.archive.uploaded))
	}
}

func setInfo(e *env, f func(*domain.Info)) {
	info := e.resolver.infos[videoURL]
	f(&info)
	e.resolver.infos[videoURL] = info
	e.downloader.infos[videoURL] = info
}

func TestArchiveStopsChannelOnBotCheck(t *testing.T) {
	e := newEnv()
	e.resolver.probeErr = map[string]error{videoURL: domain.ErrBotCheck}
	rep, err := e.archiver(t).Archive(context.Background(), channelURL, Options{Collection: "c"})
	if err != nil {
		t.Fatal(err)
	}
	got := statuses(rep)
	if len(got) != 2 || got[0] != StatusBlocked || got[1] != StatusBlocked {
		t.Fatalf("statuses = %v, want both blocked (second not attempted)", got)
	}
	if len(e.resolver.probed) != 1 {
		t.Errorf("probed %v, want only the first video", e.resolver.probed)
	}
}

func TestArchiveResolveError(t *testing.T) {
	e := newEnv()
	e.resolver.entriesErr = domain.ErrUnsupportedURL
	_, err := e.archiver(t).Archive(context.Background(), "nope", Options{})
	if !errors.Is(err, domain.ErrUnsupportedURL) {
		t.Fatalf("err = %v", err)
	}
}

func TestArchiveNoEntries(t *testing.T) {
	e := newEnv()
	rep, err := e.archiver(t).Archive(context.Background(), "https://www.youtube.com/@empty/videos", Options{Collection: "c"})
	if err != nil || len(rep.Results) != 0 {
		t.Fatalf("rep = %+v err = %v", rep, err)
	}
}

func TestArchiveCancelledContext(t *testing.T) {
	e := newEnv()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := e.archiver(t).Archive(ctx, channelURL, Options{Collection: "c"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestArchiveEmitsEvents(t *testing.T) {
	e := newEnv()
	if _, err := e.archiver(t).Archive(context.Background(), videoURL, Options{}); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, ev := range e.events {
		kinds = append(kinds, string(ev.Kind))
	}
	want := "checking,downloading,uploading,verifying,done"
	if got := strings.Join(kinds, ","); got != want {
		t.Errorf("events = %s, want %s", got, want)
	}
}

func TestStatusAndReportHelpers(t *testing.T) {
	rep := Report{Results: []Result{{Status: StatusDone}, {Status: StatusFailed}, {Status: StatusSkipped}}}
	if rep.Count(StatusDone) != 1 || !rep.HasFailures() {
		t.Errorf("Count/HasFailures wrong: %+v", rep)
	}
	if (Report{Results: []Result{{Status: StatusSkipped}}}).HasFailures() {
		t.Error("skipped is not a failure")
	}
}

type fakeBudget struct {
	remaining int64
	limited   bool
	err       error
	recorded  int64
	resetAt   time.Time
}

func (f *fakeBudget) Remaining(context.Context) (int64, bool, error) {
	return f.remaining, f.limited, f.err
}

func (f *fakeBudget) Record(_ context.Context, n int64) error {
	f.recorded += n
	return nil
}

func (f *fakeBudget) RecordIfAvailable(ctx context.Context, n int64) (bool, error) {
	if f.limited && n > f.remaining {
		return false, nil
	}
	return true, f.Record(ctx, n)
}

func (f *fakeBudget) ResetAt() time.Time { return f.resetAt }

func TestArchiveDataAndStorageCaps(t *testing.T) {
	tests := []struct {
		name       string
		budget     *fakeBudget
		maxWork    uint64
		wantStatus Status
		wantErr    error
		wantRecord int64
	}{
		// Download: media + original info.json; upload: media + scrubbed info.json.
		{name: "no cap", budget: &fakeBudget{}, wantStatus: StatusDone,
			wantRecord: int64(5+len(testInfo("aaaaaaaaaaa", videoURL).Raw)) + int64(5+len(`{"scrubbed":true}`))},
		{name: "cap with room", budget: &fakeBudget{remaining: 1000, limited: true}, wantStatus: StatusDone},
		{name: "cap exhausted", budget: &fakeBudget{remaining: 150, limited: true,
			resetAt: time.Now().Add(time.Hour)}, wantStatus: StatusBlocked, wantErr: domain.ErrDataCap},
		{name: "budget error", budget: &fakeBudget{err: errors.New("db")}, wantStatus: StatusFailed},
		{name: "storage cap too small", budget: &fakeBudget{}, maxWork: 50, wantStatus: StatusFailed, wantErr: domain.ErrNeedsSpace},
		{name: "storage cap fits", budget: &fakeBudget{}, maxWork: 1000, wantStatus: StatusDone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv()
			a := e.archiver(t)
			a.Budget = tt.budget
			a.MaxWorkBytes = tt.maxWork
			rep, err := a.Archive(context.Background(), videoURL, Options{})
			if err != nil {
				t.Fatal(err)
			}
			r := rep.Results[0]
			if r.Status != tt.wantStatus || (tt.wantErr != nil && !errors.Is(r.Err, tt.wantErr)) {
				t.Fatalf("result = %s %v", r.Status, r.Err)
			}
			var capRetry *dataCapRetryError
			if tt.wantErr == domain.ErrDataCap && !errors.As(r.Err, &capRetry) {
				t.Fatalf("data cap error lacks reset time: %v", r.Err)
			}
			if tt.wantRecord != 0 && tt.budget.recorded != tt.wantRecord {
				t.Errorf("recorded = %d, want %d", tt.budget.recorded, tt.wantRecord)
			}
		})
	}
}

func TestArchiveDoesNotUploadAfterDownloadExhaustsBudget(t *testing.T) {
	e := newEnv()
	info := e.resolver.infos[videoURL]
	info.FilesizeApprox = 1
	downloaded := int64(5 + len(info.Raw))
	e.resolver.infos[videoURL] = info
	a := e.archiver(t)
	cap := budget.New(filepath.Join(t.TempDir(), "usage.json"), downloaded+1, budget.Day,
		budget.WithClock(func() time.Time { return time.Date(2026, time.December, 10, 10, 0, 0, 0, time.UTC) }))
	a.Budget = cap
	report, err := a.Archive(t.Context(), videoURL, Options{})
	if err != nil || len(report.Results) != 1 || report.Results[0].Status != StatusBlocked ||
		!errors.Is(report.Results[0].Err, domain.ErrDataCap) {
		t.Fatalf("archive result = %+v, error %v", report, err)
	}
	var retry *dataCapRetryError
	wantRetry := time.Date(2026, time.December, 11, 0, 0, 0, 0, time.UTC)
	if !errors.As(report.Results[0].Err, &retry) || !retry.retryAt.Equal(wantRetry) {
		t.Fatalf("upload deferral = %v, want retry at %s", report.Results[0].Err, wantRetry)
	}
	if len(e.archive.uploaded) != 0 {
		t.Fatal("upload exceeded remaining data budget")
	}
	remaining, limited, err := cap.Remaining(t.Context())
	want := int64(1)
	if err != nil || !limited || remaining != want {
		t.Fatalf("remaining=%d limited=%t err=%v, want %d", remaining, limited, err, want)
	}
}

type retryChargeArchive struct {
	*fakeArchive
	attempts int
}

func (a *retryChargeArchive) Upload(ctx context.Context, item domain.Item) error {
	a.attempts += 2
	return a.fakeArchive.Upload(ctx, item)
}

func (a *retryChargeArchive) UploadWithRetryCharge(
	ctx context.Context, item domain.Item, charge func(context.Context, int64) error,
) error {
	a.attempts++
	if err := charge(ctx, 200); err != nil {
		return err
	}
	a.attempts++
	return a.fakeArchive.Upload(ctx, item)
}

func TestArchiveChargesUploadRetries(t *testing.T) {
	firstCharge := int64(5+len(testInfo("aaaaaaaaaaa", videoURL).Raw)) + int64(5+len(`{"scrubbed":true}`))
	for _, tt := range []struct {
		name        string
		limit       int64
		wantStatus  Status
		wantAttempt int
		wantUsed    int64
	}{
		{"retry fits", firstCharge + 200, StatusDone, 2, firstCharge + 200},
		{"retry exceeds cap", firstCharge + 199, StatusBlocked, 1, firstCharge},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv()
			a := e.archiver(t)
			store := &retryChargeArchive{fakeArchive: e.archive}
			a.Store = store
			cap := budget.New(filepath.Join(t.TempDir(), "usage.json"), tt.limit, budget.Day)
			a.Budget = cap
			report, err := a.Archive(t.Context(), videoURL, Options{})
			if err != nil || len(report.Results) != 1 || report.Results[0].Status != tt.wantStatus {
				t.Fatalf("report=%+v err=%v, want %s", report, err, tt.wantStatus)
			}
			if tt.wantStatus == StatusBlocked && !errors.Is(report.Results[0].Err, domain.ErrDataCap) {
				t.Fatalf("blocked reason = %v", report.Results[0].Err)
			}
			remaining, _, err := cap.Remaining(t.Context())
			if err != nil || tt.limit-remaining != tt.wantUsed || store.attempts != tt.wantAttempt {
				t.Fatalf("used=%d attempts=%d err=%v, want %d/%d",
					tt.limit-remaining, store.attempts, err, tt.wantUsed, tt.wantAttempt)
			}
		})
	}
}

type testRetryIA struct {
	*fakeArchive
	client *iarchive.Client
}

func (a *testRetryIA) Upload(ctx context.Context, item domain.Item) error {
	return a.client.Upload(ctx, item)
}

func (a *testRetryIA) UploadWithRetryCharge(
	ctx context.Context, item domain.Item, charge func(context.Context, int64) error,
) error {
	return a.client.UploadWithRetryCharge(ctx, item, charge)
}

func TestArchiveAccountsActualHTTPUploadRetry(t *testing.T) {
	retried := int64(len(`{"scrubbed":true}`)) // the info.json goes first
	firstCharge := int64(5+len(testInfo("aaaaaaaaaaa", videoURL).Raw)) + int64(5+len(`{"scrubbed":true}`))
	for _, tt := range []struct {
		name       string
		retryRoom  int64
		wantStatus Status
		wantHits   int32
	}{
		{"retry fits", retried, StatusDone, 3},
		{"retry exceeds cap", retried - 1, StatusBlocked, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var hits atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if hits.Add(1) == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			}))
			defer server.Close()
			client, err := iarchive.New(iarchive.Credentials{AccessKey: "test-access", SecretKey: "test-secret"},
				iarchive.WithArchiveURL(server.URL), iarchive.WithS3URL(server.URL),
				iarchive.WithHTTPClient(server.Client()),
				iarchive.WithRetry(iarchive.RetryPolicy{MaxAttempts: 2}),
				iarchive.WithSleep(func(context.Context, time.Duration) error { return nil }))
			if err != nil {
				t.Fatal(err)
			}
			e := newEnv()
			info := e.resolver.infos[videoURL]
			info.FilesizeApprox = 1
			e.resolver.infos[videoURL] = info
			a := e.archiver(t)
			a.Store = &testRetryIA{fakeArchive: e.archive, client: client}
			limit := firstCharge + tt.retryRoom
			cap := budget.New(filepath.Join(t.TempDir(), "usage.json"), limit, budget.Day)
			a.Budget = cap
			report, err := a.Archive(t.Context(), videoURL, Options{})
			if err != nil || len(report.Results) != 1 || report.Results[0].Status != tt.wantStatus {
				t.Fatalf("report=%+v err=%v, want %s", report, err, tt.wantStatus)
			}
			remaining, _, err := cap.Remaining(t.Context())
			wantUsed := firstCharge
			if tt.wantStatus == StatusDone {
				wantUsed += retried
			}
			if err != nil || limit-remaining != wantUsed || hits.Load() != tt.wantHits {
				t.Fatalf("used=%d requests=%d err=%v, want %d/%d",
					limit-remaining, hits.Load(), err, wantUsed, tt.wantHits)
			}
		})
	}
}

func TestArchiveWithCapRejectsStoreWithoutRetryAccounting(t *testing.T) {
	e := newEnv()
	a := e.archiver(t)
	a.Store = struct{ ports.Archive }{e.archive}
	a.Budget = budget.New(filepath.Join(t.TempDir(), "usage.json"), 1000, budget.Day)
	report, err := a.Archive(t.Context(), videoURL, Options{})
	if err != nil || len(report.Results) != 1 || report.Results[0].Status != StatusFailed ||
		report.Results[0].Err == nil || !strings.Contains(report.Results[0].Err.Error(), "retry accounting") {
		t.Fatalf("report=%+v err=%v, want retry-accounting failure", report, err)
	}
	if len(e.archive.uploaded) != 0 {
		t.Fatal("store without retry accounting uploaded data")
	}
}

func TestDataCapRolloverDoesNotSkipNewPeriod(t *testing.T) {
	for _, tt := range []struct {
		period budget.Period
		before time.Time
	}{
		{budget.Day, time.Date(2026, time.December, 10, 23, 59, 59, 0, time.UTC)},
		{budget.Month, time.Date(2026, time.December, 31, 23, 59, 59, 0, time.UTC)},
	} {
		t.Run(string(tt.period), func(t *testing.T) {
			boundary := tt.before.Add(time.Second)
			path := filepath.Join(t.TempDir(), "usage.json")
			seed := budget.New(path, 100, tt.period, budget.WithClock(func() time.Time { return tt.before }))
			if err := seed.Record(t.Context(), 100); err != nil {
				t.Fatal(err)
			}
			calls := 0
			cap := budget.New(path, 100, tt.period, budget.WithClock(func() time.Time {
				calls++
				if calls == 1 {
					return tt.before
				}
				return boundary
			}))
			a := &Archiver{Budget: cap}
			err := a.checkBudget(t.Context(), 1, 0)
			if err != nil {
				var retry *dataCapRetryError
				if !errors.As(err, &retry) || retry.retryAt.After(boundary) {
					t.Fatalf("rollover must not delay retry past %s: %v", boundary, err)
				}
			}
		})
	}
}

func TestArchiveRejectsInvalidPersistedBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	if err := os.WriteFile(path, []byte(`{"period":"2026-12-10"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEnv()
	a := e.archiver(t)
	a.Budget = budget.New(path, 1000, budget.Day, budget.WithClock(func() time.Time {
		return time.Date(2026, time.December, 10, 10, 0, 0, 0, time.UTC)
	}))
	report, err := a.Archive(t.Context(), videoURL, Options{})
	if err != nil || len(report.Results) != 1 || report.Results[0].Status != StatusFailed ||
		report.Results[0].Err == nil {
		t.Fatalf("archive with invalid budget: report=%+v err=%v", report, err)
	}
	if len(e.downloader.downloaded) != 0 || len(e.archive.uploaded) != 0 {
		t.Fatal("invalid budget must prevent transfer")
	}
}

type failingRecordBudget struct {
	calls    int
	failAt   int
	recorded int64
	err      error
}

func (b *failingRecordBudget) Remaining(context.Context) (int64, bool, error) {
	return 1000, true, nil
}

func (b *failingRecordBudget) Record(ctx context.Context, n int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.calls++
	if b.calls == b.failAt {
		return b.err
	}
	b.recorded += n
	return nil
}

func (b *failingRecordBudget) RecordIfAvailable(ctx context.Context, n int64) (bool, error) {
	if n > 1000 {
		return false, nil
	}
	return true, b.Record(ctx, n)
}

func TestArchiveStopsWhenDataCapAccountingFails(t *testing.T) {
	for _, failAt := range []int{1, 2} {
		t.Run(fmt.Sprintf("record=%d", failAt), func(t *testing.T) {
			e := newEnv()
			a := e.archiver(t)
			recordErr := errors.New("usage write failed")
			budget := &failingRecordBudget{failAt: failAt, err: recordErr}
			a.Budget = budget

			report, err := a.Archive(t.Context(), videoURL, Options{})
			if err != nil || len(report.Results) != 1 || !errors.Is(report.Results[0].Err, recordErr) {
				t.Fatalf("archive after accounting error: report=%+v err=%v", report, err)
			}
			if len(e.archive.uploaded) != 0 {
				t.Fatal("accounting failure must prevent upload")
			}
			budget.failAt = 0
			report, err = a.Archive(t.Context(), video2URL, Options{})
			if err != nil || len(report.Results) != 1 || !errors.Is(report.Results[0].Err, recordErr) {
				t.Fatalf("archive after budget recovered: report=%+v err=%v", report, err)
			}
			if len(e.downloader.downloaded) != 1 {
				t.Fatalf("downloads after accounting failure = %v", e.downloader.downloaded)
			}
		})
	}
}

func TestDataCapRecordsOtherDownloadsAfterAccountingFailure(t *testing.T) {
	recordErr := errors.New("usage write failed")
	budget := &failingRecordBudget{failAt: 1, err: recordErr}
	a := &Archiver{Budget: budget}
	if err := a.charge(t.Context(), 5, true, nil); !errors.Is(err, recordErr) {
		t.Fatalf("first charge: %v", err)
	}
	budget.failAt = 0
	if err := a.charge(t.Context(), 7, true, nil); !errors.Is(err, recordErr) {
		t.Fatalf("in-flight download charge: %v", err)
	}
	if err := a.charge(t.Context(), 9, false, nil); !errors.Is(err, recordErr) {
		t.Fatalf("new upload charge: %v", err)
	}
	if budget.recorded != 7 {
		t.Fatalf("recorded %d bytes, want only the other downloaded bytes", budget.recorded)
	}
}

type accountingBarrierDownloader struct {
	ports.Downloader
	started chan string
	release map[string]chan struct{}
}

func (d accountingBarrierDownloader) Download(ctx context.Context, url, dir string, opts domain.FetchOptions) (ports.Download, error) {
	download, err := d.Downloader.Download(ctx, url, dir, opts)
	d.started <- url
	select {
	case <-d.release[url]:
		return download, err
	case <-ctx.Done():
		return download, errors.Join(err, ctx.Err())
	}
}

func TestConcurrentDownloadsStopAfterAccountingFailure(t *testing.T) {
	e := newEnv()
	a := e.archiver(t)
	a.OnEvent = nil
	recordErr := errors.New("usage write failed")
	budget := &failingRecordBudget{failAt: 1, err: recordErr}
	a.Budget = budget
	started := make(chan string, 2)
	first, second := make(chan struct{}, 1), make(chan struct{}, 1)
	a.Downloader = accountingBarrierDownloader{
		Downloader: e.downloader, started: started,
		release: map[string]chan struct{}{videoURL: first, video2URL: second},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	type outcome struct {
		report Report
		err    error
	}
	done := make(chan outcome, 2)
	for _, url := range []string{videoURL, video2URL} {
		go func() {
			report, err := a.Archive(ctx, url, Options{})
			done <- outcome{report: report, err: err}
		}()
	}
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("downloads did not both start")
		}
	}
	for _, release := range []chan struct{}{first, second} {
		release <- struct{}{}
		select {
		case result := <-done:
			if result.err != nil || len(result.report.Results) != 1 ||
				!errors.Is(result.report.Results[0].Err, recordErr) {
				t.Fatalf("archive result = %+v, error %v", result.report, result.err)
			}
		case <-ctx.Done():
			t.Fatal("download did not finish")
		}
	}
	want := int64(5 + len(testInfo("bbbbbbbbbbb", video2URL).Raw))
	if budget.recorded != want || len(e.archive.uploaded) != 0 {
		t.Fatalf("recorded=%d want=%d uploads=%d", budget.recorded, want, len(e.archive.uploaded))
	}
}

type cancellingDownloader struct {
	ports.Downloader
	cancel context.CancelFunc
}

func (d cancellingDownloader) Download(ctx context.Context, url, dir string, opts domain.FetchOptions) (ports.Download, error) {
	download, err := d.Downloader.Download(ctx, url, dir, opts)
	d.cancel()
	return download, errors.Join(err, context.Canceled)
}

func TestArchiveRecordsDownloadedBytesAfterCancellation(t *testing.T) {
	e := newEnv()
	a := e.archiver(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.Downloader = cancellingDownloader{Downloader: e.downloader, cancel: cancel}
	budget := &failingRecordBudget{}
	a.Budget = budget
	result := Result{URL: videoURL, Identifier: "youtube-aaaaaaaaaaa"}
	got := a.transfer(ctx, &result, Options{}, a.WorkDir, existingState{})
	if !errors.Is(got.Err, context.Canceled) {
		t.Fatalf("result after cancellation = %+v", got)
	}
	want := int64(5 + len(testInfo("aaaaaaaaaaa", videoURL).Raw))
	if budget.recorded != want {
		t.Fatalf("recorded %d downloaded bytes, want %d", budget.recorded, want)
	}
}

type disappearingDownloadDir struct{ calls int }

func (d *disappearingDownloadDir) Download(_ context.Context, _ string, dir string, _ domain.FetchOptions) (ports.Download, error) {
	d.calls++
	if err := os.Remove(dir); err != nil {
		return ports.Download{}, err
	}
	return ports.Download{}, nil
}

func TestArchiveStopsWhenDownloadedUsageCannotBeMeasured(t *testing.T) {
	e := newEnv()
	a := e.archiver(t)
	a.Budget = &failingRecordBudget{}
	downloader := &disappearingDownloadDir{}
	a.Downloader = downloader
	for _, url := range []string{videoURL, video2URL} {
		report, err := a.Archive(t.Context(), url, Options{})
		if err != nil || len(report.Results) != 1 || report.Results[0].Err == nil ||
			!strings.Contains(report.Results[0].Err.Error(), "measure downloaded data") {
			t.Fatalf("archive after measurement failure: report=%+v err=%v", report, err)
		}
	}
	if downloader.calls != 1 || len(e.archive.uploaded) != 0 {
		t.Fatalf("downloads=%d uploads=%d", downloader.calls, len(e.archive.uploaded))
	}
}

type invalidUploadSizes struct {
	ports.Downloader
	sizes []int64
}

func (d invalidUploadSizes) Download(ctx context.Context, url, dir string, opts domain.FetchOptions) (ports.Download, error) {
	download, err := d.Downloader.Download(ctx, url, dir, opts)
	for i, size := range d.sizes {
		download.Files[i].Size = size
	}
	return download, err
}

func TestArchiveRejectsInvalidUploadAccountingSizes(t *testing.T) {
	for _, sizes := range [][]int64{{-1, 0}, {1<<63 - 1, 1}} {
		t.Run(fmt.Sprint(sizes), func(t *testing.T) {
			e := newEnv()
			a := e.archiver(t)
			a.Budget = &failingRecordBudget{}
			a.Downloader = invalidUploadSizes{Downloader: e.downloader, sizes: sizes}
			report, err := a.Archive(t.Context(), videoURL, Options{})
			if err != nil || len(report.Results) != 1 || report.Results[0].Err == nil ||
				!strings.Contains(report.Results[0].Err.Error(), "measure upload data") {
				t.Fatalf("archive with invalid upload sizes: report=%+v err=%v", report, err)
			}
			if len(e.archive.uploaded) != 0 {
				t.Fatal("invalid upload sizes must prevent upload")
			}
		})
	}
}

// escapingDownloader reports an info.json outside the work directory.
type escapingDownloader struct{ outside string }

func (d escapingDownloader) Download(context.Context, string, string, domain.FetchOptions) (ports.Download, error) {
	return ports.Download{Info: testInfo("aaaaaaaaaaa", videoURL), Files: []domain.File{{Name: "x.info.json", Path: d.outside}}}, nil
}

func TestArchiveRejectsFilesOutsideWorkDir(t *testing.T) {
	e := newEnv()
	outside := t.TempDir() + "/evil.info.json"
	if err := os.WriteFile(outside, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := e.archiver(t)
	a.Downloader = escapingDownloader{outside: outside}
	rep, err := a.Archive(context.Background(), videoURL, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Results[0].Status != StatusFailed {
		t.Fatalf("status = %s, want failed", rep.Results[0].Status)
	}
	if data, _ := os.ReadFile(outside); string(data) != `{}` { //nolint:gosec // reads the test's own temp file
		t.Errorf("file outside the work dir was modified: %s", data)
	}
}

// orderLog records the order of pipeline steps across fakes.
type orderLog struct{ steps []string }

type loggingDownloader struct {
	*fakeDownloader
	log *orderLog
}

func (d loggingDownloader) Download(ctx context.Context, url, dir string, o domain.FetchOptions) (ports.Download, error) {
	d.log.steps = append(d.log.steps, "download "+url[len(url)-1:])
	return d.fakeDownloader.Download(ctx, url, dir, o)
}

type loggingArchive struct {
	*fakeArchive
	log *orderLog
}

type partialUploadArchive struct {
	mu          sync.Mutex
	existing    map[string]domain.ExistingItem
	crashAfter  int
	uploadCalls int
	verifyFiles int
}

func (a *partialUploadArchive) Find(_ context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	item, ok := a.existing[testIdentifier(info)]
	return item, ok, nil
}

func (a *partialUploadArchive) Upload(_ context.Context, item domain.Item) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.uploadCalls++
	existing := a.existing[item.Identifier]
	seen := append([]string(nil), existing.Files...)
	if a.crashAfter >= 0 {
		limit := min(a.crashAfter+1, len(item.Files))
		for _, file := range item.Files[:limit] {
			seen = append(seen, file.Name)
		}
		a.existing[item.Identifier] = domain.ExistingItem{
			Identifier: item.Identifier,
			Files:      seen,
			HasMedia:   hasTestMedia(seen),
		}
		a.crashAfter = -1
		return errors.New("interrupted upload")
	}
	for _, file := range item.Files {
		seen = append(seen, file.Name)
	}
	a.existing[item.Identifier] = domain.ExistingItem{
		Identifier: item.Identifier,
		Files:      seen,
		HasMedia:   hasTestMedia(seen),
	}
	return nil
}

func (a *partialUploadArchive) Append(ctx context.Context, item domain.Item) error {
	return a.Upload(ctx, item)
}

func (a *partialUploadArchive) Verify(_ context.Context, item domain.Item) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.verifyFiles = len(item.Files)
	return nil
}

func (a *partialUploadArchive) Present(context.Context, domain.Item) (bool, error) { return false, nil }

func hasTestMedia(files []string) bool {
	for _, file := range files {
		switch filepath.Ext(file) {
		case ".webm", ".mp4":
			return true
		}
	}
	return false
}

func (a loggingArchive) Upload(ctx context.Context, item domain.Item) error {
	for _, f := range item.Files {
		if _, err := os.Stat(f.Path); err != nil {
			return err
		}
	}
	a.log.steps = append(a.log.steps, "upload "+item.Identifier[len(item.Identifier)-1:])
	return a.fakeArchive.Upload(ctx, item)
}

func (a loggingArchive) Append(context.Context, domain.Item) error { return nil }

func (a loggingArchive) Verify(ctx context.Context, item domain.Item) error {
	a.log.steps = append(a.log.steps, "verify "+item.Identifier[len(item.Identifier)-1:])
	return a.fakeArchive.Verify(ctx, item)
}

// TestArchivePlaylistIsStrictlySequential proves the storage rule: a video is
// uploaded and deleted before the next one starts downloading.
func TestArchivePlaylistIsStrictlySequential(t *testing.T) {
	e := newEnv()
	log := &orderLog{}
	a := e.archiver(t)
	a.Downloader = loggingDownloader{e.downloader, log}
	a.Store = loggingArchive{e.archive, log}
	a.OnEvent = func(ev Event) {
		if ev.Kind == EventDownloading {
			entries, err := os.ReadDir(a.WorkDir)
			if err != nil {
				t.Errorf("read work directory: %v", err)
			}
			log.steps = append(log.steps, fmt.Sprintf("work dirs %d", len(entries)))
		}
	}
	if _, err := a.Archive(context.Background(), channelURL, Options{Collection: "c"}); err != nil {
		t.Fatal(err)
	}
	want := "work dirs 1|download a|upload a|verify a|work dirs 1|download b|upload b|verify b"
	if got := strings.Join(log.steps, "|"); got != want {
		t.Errorf("order:\n got  %s\n want %s", got, want)
	}
	if left, _ := os.ReadDir(a.WorkDir); len(left) != 0 {
		t.Errorf("work dir not empty after run: %v", left)
	}
}

func TestArchivePausesBetweenVideos(t *testing.T) {
	e := newEnv()
	a := e.archiver(t)
	var pauses int
	a.Pause = func(ctx context.Context) error {
		pauses++
		return ctx.Err()
	}
	if _, err := a.Archive(context.Background(), channelURL, Options{Collection: "c"}); err != nil {
		t.Fatal(err)
	}
	if pauses != 1 {
		t.Errorf("pauses = %d, want 1 (between two videos, not before the first)", pauses)
	}
}

func TestArchivePauseCancelled(t *testing.T) {
	e := newEnv()
	a := e.archiver(t)
	a.Pause = func(context.Context) error { return context.Canceled }
	rep, err := a.Archive(context.Background(), channelURL, Options{Collection: "c"})
	if !errors.Is(err, context.Canceled) || len(rep.Results) != 1 {
		t.Fatalf("err = %v, results = %d", err, len(rep.Results))
	}
}

func TestRandomPause(t *testing.T) {
	if err := RandomPause(0, 0)(context.Background()); err != nil {
		t.Fatalf("zero pause: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := RandomPause(time.Hour, 2*time.Hour)(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled pause: %v", err)
	}
	start := time.Now()
	if err := RandomPause(5*time.Millisecond, 10*time.Millisecond)(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 5*time.Millisecond {
		t.Errorf("paused %v, want at least 5ms", d)
	}
	if err := RandomPause(3*time.Millisecond, time.Millisecond)(context.Background()); err != nil {
		t.Fatalf("max below min: %v", err)
	}
}

func TestArchiveCustomMetadata(t *testing.T) {
	e := newEnv()
	if _, err := e.archiver(t).Archive(context.Background(), videoURL, Options{Meta: map[string][]string{"subject": {"zoo"}}}); err != nil {
		t.Fatal(err)
	}
	if got := e.archive.uploaded[0].Metadata.Get("subject"); got != "zoo" {
		t.Errorf("subject = %q", got)
	}
}

func TestResultFor(t *testing.T) {
	if r := ResultFor("u", domain.ErrBotCheck); r.Status != StatusBlocked || r.URL != "u" {
		t.Errorf("r = %+v", r)
	}
	if r := ResultFor("u", domain.ErrUnavailable); r.Status != StatusFailed {
		t.Errorf("r = %+v", r)
	}
}

func TestArchiveIncompleteItem(t *testing.T) {
	for _, fill := range []bool{false, true} {
		e := newEnv()
		e.archive.existing["youtube-aaaaaaaaaaa"] = domain.ExistingItem{Identifier: "youtube-aaaaaaaaaaa", HasMedia: false}
		rep, err := e.archiver(t).Archive(context.Background(), videoURL, Options{FillIncomplete: fill})
		if err != nil {
			t.Fatal(err)
		}
		r := rep.Results[0]
		if !fill && (r.Status != StatusBlocked || !errors.Is(r.Err, domain.ErrIncompleteItem)) {
			t.Errorf("without fill: %+v", r)
		}
		if fill && (r.Status != StatusDone || len(e.archive.uploaded) != 1) {
			t.Errorf("with fill: %+v uploads=%d", r, len(e.archive.uploaded))
		}
	}
}

func TestArchiveChargesFailedTransfers(t *testing.T) {
	e := newEnv()
	e.archive.uploadErr = errors.New("connection reset")
	b := &fakeBudget{remaining: 1 << 30, limited: true}
	a := e.archiver(t)
	a.Budget = b
	rep, _ := a.Archive(context.Background(), videoURL, Options{})
	if rep.Results[0].Status != StatusFailed || b.recorded == 0 {
		t.Fatalf("status %s recorded %d", rep.Results[0].Status, b.recorded)
	}
	e2 := newEnv()
	e2.downloader.err = map[string]error{videoURL: domain.ErrUnavailable}
	b2 := &fakeBudget{remaining: 1 << 30, limited: true}
	a2 := e2.archiver(t)
	a2.Budget = b2
	_, _ = a2.Archive(context.Background(), videoURL, Options{})
	if b2.recorded != 0 {
		t.Errorf("nothing was written, recorded = %d", b2.recorded)
	}
}

func TestNeedFor(t *testing.T) {
	a := &Archiver{}
	getNeed := func(a *Archiver, info domain.Info, mode domain.StreamMode) need {
		t.Helper()
		n, err := a.needFor(info, mode)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	two := domain.Info{RequestedFormats: []domain.Format{{Filesize: 100}, {Filesize: 50}}}
	if n := getNeed(a, two, domain.StreamsMux); n.disk != 300 || n.data != 300 || !n.known {
		t.Errorf("mux of two streams: %+v", n)
	}
	if n := getNeed(a, two, domain.StreamsSeparate); n.disk != 150 {
		t.Errorf("separate: %+v", n)
	}
	if n := getNeed(a, domain.Info{}, domain.StreamsMux); n.known || n.disk != uint64(DefaultUnknownSize) || n.maxFilesize != DefaultUnknownSize {
		t.Errorf("unknown: %+v", n)
	}
	capped := &Archiver{MaxWorkBytes: 1000}
	if n := getNeed(capped, domain.Info{RequestedFormats: []domain.Format{{}, {}}}, domain.StreamsMux); n.disk != 1000 || n.maxFilesize != 500 {
		t.Errorf("unknown under cap: %+v", n)
	}
	custom := &Archiver{UnknownSize: 10}
	if n := getNeed(custom, domain.Info{}, domain.StreamsSeparate); n.disk != 10 || n.data != 20 {
		t.Errorf("custom unknown: %+v", n)
	}
	if n := getNeed(a, domain.Info{Filesize: (1<<63 - 1) / 2}, domain.StreamsSeparate); n.data != 1<<63-2 {
		t.Errorf("largest representable transfer: %+v", n)
	}
}
