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
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	videoURL   = "https://www.youtube.com/watch?v=aaaaaaaaaaa"
	video2URL  = "https://www.youtube.com/watch?v=bbbbbbbbbbb"
	channelURL = "https://www.youtube.com/@example/videos"
)

func testInfo(id, url string) domain.Info {
	return domain.Info{ID: id, Extractor: "youtube", WebpageURL: url, Title: "Title " + id,
		FilesizeApprox: 100, Raw: []byte(`{"id":"` + id + `","ip":"203.0.113.7"}`)}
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

func TestArchiveRechecksCapturedAvailabilityBeforeUpload(t *testing.T) {
	for _, tt := range []struct {
		name         string
		availability string
		age          int
		options      Options
		wantStatus   Status
		wantErr      error
	}{
		{name: "subscriber-only", availability: "subscriber_only", wantStatus: StatusSkipped, wantErr: domain.ErrMembersOnly},
		{name: "premium-only", availability: "premium_only", wantStatus: StatusSkipped, wantErr: domain.ErrMembersOnly},
		{name: "authentication required", availability: "needs_auth", wantStatus: StatusSkipped, wantErr: domain.ErrMembersOnly},
		{name: "private capture", availability: "private", wantStatus: StatusSkipped, wantErr: domain.ErrNotPublic},
		{name: "unavailable capture", availability: "unavailable", wantStatus: StatusSkipped, wantErr: domain.ErrNotPublic},
		{name: "member flag cannot publish private capture", availability: "private", options: Options{
			IncludeMembersOnly: true, Fetch: domain.FetchOptions{CookieData: []byte("cookies"), Member: true},
		}, wantStatus: StatusSkipped, wantErr: domain.ErrNotPublic},
		{name: "new age restriction", age: 18, wantStatus: StatusBlocked, wantErr: domain.ErrAgeRestricted},
		{name: "public capture", availability: "public", wantStatus: StatusDone},
		{name: "unlisted capture", availability: "unlisted", wantStatus: StatusDone},
		{name: "authorized standalone member", availability: "subscriber_only", options: Options{
			IncludeMembersOnly: true, Fetch: domain.FetchOptions{CookieData: []byte("cookies"), Member: true},
		}, wantStatus: StatusDone},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv()
			info := e.downloader.infos[videoURL]
			info.Availability, info.AgeLimit = tt.availability, tt.age
			e.downloader.infos[videoURL] = info
			report, err := e.archiver(t).Archive(t.Context(), videoURL, tt.options)
			if err != nil || len(report.Results) != 1 || report.Results[0].Status != tt.wantStatus ||
				!errors.Is(report.Results[0].Err, tt.wantErr) {
				t.Fatalf("capture policy result = %+v, error %v", report, err)
			}
			if tt.wantErr != nil && len(e.archive.uploaded) != 0 {
				t.Fatal("restricted capture was uploaded")
			}
			if len(e.downloader.dirs) != 1 {
				t.Fatal("download did not run")
			}
			if _, err := os.Stat(e.downloader.dirs[0]); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("captured work directory was not removed: %v", err)
			}
		})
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
		{name: "auth-required skipped by default", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.Availability = "needs_auth" }) }, wantStatus: StatusSkipped, wantErr: domain.ErrMembersOnly},
		{name: "private skipped despite member access", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.Availability = "private" }) }, opts: Options{IncludeMembersOnly: true, Fetch: domain.FetchOptions{CookieData: []byte("cookies"), Member: true}}, wantStatus: StatusSkipped, wantErr: domain.ErrNotPublic},
		{name: "unavailable skipped", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.Availability = "unavailable" }) }, wantStatus: StatusSkipped, wantErr: domain.ErrNotPublic},
		{name: "members-only requires session when enabled", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.Availability = "subscriber_only" }) }, opts: Options{IncludeMembersOnly: true}, wantStatus: StatusSkipped, wantErr: domain.ErrMembersOnly},
		{name: "members-only requires member session", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.Availability = "subscriber_only" }) }, opts: Options{IncludeMembersOnly: true, Fetch: domain.FetchOptions{CookieData: []byte("cookies")}}, wantStatus: StatusSkipped, wantErr: domain.ErrMembersOnly},
		{name: "members-only with member session downloads", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.Availability = "subscriber_only" }) }, opts: Options{IncludeMembersOnly: true, Fetch: domain.FetchOptions{CookieData: []byte("cookies"), Member: true}}, wantStatus: StatusDone},
		{name: "age-restricted without cookies", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.AgeLimit = 18 }) }, wantStatus: StatusBlocked, wantErr: domain.ErrAgeRestricted},
		{name: "age-restricted with cookies downloads", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.AgeLimit = 18 }) }, opts: Options{Fetch: domain.FetchOptions{CookiesFile: "c.txt"}}, wantStatus: StatusDone},
		{name: "age-restricted with verified session downloads", mutate: func(e *env) { setInfo(e, func(i *domain.Info) { i.AgeLimit = 18 }) }, opts: Options{Fetch: domain.FetchOptions{CookieData: []byte("cookies"), AgeVerified: true}}, wantStatus: StatusDone},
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
	var dirs []string
	a.OnEvent = func(ev Event) {
		if ev.Kind == EventDownloading {
			entries, _ := os.ReadDir(a.WorkDir)
			for _, d := range entries {
				dirs = append(dirs, d.Name())
			}
			log.steps = append(log.steps, "work dirs "+strings.Join(dirs, ","))
			dirs = nil
		}
	}
	if _, err := a.Archive(context.Background(), channelURL, Options{Collection: "c"}); err != nil {
		t.Fatal(err)
	}
	want := "work dirs youtube-aaaaaaaaaaa|download a|upload a|verify a|work dirs youtube-bbbbbbbbbbb|download b|upload b|verify b"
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
	two := domain.Info{RequestedFormats: []domain.Format{{Filesize: 100}, {Filesize: 50}}}
	if n := a.needFor(two, domain.StreamsMux); n.disk != 300 || n.data != 300 || !n.known {
		t.Errorf("mux of two streams: %+v", n)
	}
	if n := a.needFor(two, domain.StreamsSeparate); n.disk != 150 {
		t.Errorf("separate: %+v", n)
	}
	if n := a.needFor(domain.Info{}, domain.StreamsMux); n.known || n.disk != uint64(DefaultUnknownSize) || n.maxFilesize != DefaultUnknownSize {
		t.Errorf("unknown: %+v", n)
	}
	capped := &Archiver{MaxWorkBytes: 1000}
	if n := capped.needFor(domain.Info{RequestedFormats: []domain.Format{{}, {}}}, domain.StreamsMux); n.disk != 1000 || n.maxFilesize != 500 {
		t.Errorf("unknown under cap: %+v", n)
	}
	custom := &Archiver{UnknownSize: 10}
	if n := custom.needFor(domain.Info{}, domain.StreamsSeparate); n.disk != 10 || n.data != 20 {
		t.Errorf("custom unknown: %+v", n)
	}
}
