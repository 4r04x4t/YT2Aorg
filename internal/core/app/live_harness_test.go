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

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	liveURL = "https://www.youtube.com/watch?v=live1"
	liveID  = "youtube-live1"
)

// liveBench runs a LiveArchiver against a scripted site, recorder and archive
// and a real job store, over several runs of the same job. Its clock moves only
// while something is recorded or waited for.
type liveBench struct {
	t *testing.T
	// mu guards what the archiver reports, because it uploads the backlog of
	// an earlier run while the recorder works.
	mu       sync.Mutex
	clock    time.Time
	store    *sqlstore.Store
	job      domain.Job
	work     string
	site     *scriptedSite
	recorder *scriptedRecorder
	archive  *contentArchive
	disk     *LiveDisk
	chat     *livechat.Processor
	tries    int
	fetch    domain.FetchOptions
	waits    []time.Duration
	warnings []error
	events   []Event
	onWait   func()
	// adjust changes the archiver of every run.
	adjust func(*LiveArchiver)
}

func newLiveBench(t *testing.T) *liveBench {
	t.Helper()
	store := openDispatchStore(t, time.Now)
	job, err := store.Enqueue(t.Context(), domain.Job{ID: "live-job", Kind: domain.JobLive, URL: liveURL})
	if err != nil {
		t.Fatal(err)
	}
	b := &liveBench{
		t: t, store: store, job: job, work: t.TempDir(),
		clock:   time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
		site:    &scriptedSite{answers: []siteAnswer{running()}},
		archive: newContentArchive(t),
		chat:    &livechat.Processor{},
	}
	b.recorder = &scriptedRecorder{b: b}
	return b
}

func (b *liveBench) runner() *LiveArchiver {
	archiver := &LiveArchiver{
		Job: b.job, Recorder: b.recorder, Resolver: b.site, Archive: b.archive, Segments: b.store,
		Items: fakeItems{}, WorkDir: b.work, Chat: domain.ChatMessages, ChatProcessor: b.chat,
		Disk: b.disk, MaxTries: b.tries,
		OnWarning: func(err error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.warnings = append(b.warnings, err)
		},
		OnEvent: func(event Event) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.events = append(b.events, event)
		},
		Wait: func(ctx context.Context, delay time.Duration) error {
			b.mu.Lock()
			b.waits = append(b.waits, delay)
			b.mu.Unlock()
			b.pass(delay)
			if b.onWait != nil {
				b.onWait()
			}
			return ctx.Err()
		},
		Now: b.now,
	}
	if b.adjust != nil {
		b.adjust(archiver)
	}
	return archiver
}

func (b *liveBench) now() time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.clock
}

func (b *liveBench) pass(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.clock = b.clock.Add(d)
}

// stamp gives a file the time of the bench.
func (b *liveBench) stamp(path string) {
	b.t.Helper()
	now := b.now()
	if err := os.Chtimes(path, now, now); err != nil {
		b.t.Fatal(err)
	}
}

// run executes one attempt of the job that must not be cancelled. Like the
// dispatcher, it tells the runner afterwards that the outcome of a finished job is
// stored.
func (b *liveBench) run(options Options) Result {
	b.t.Helper()
	return b.runWith(b.runner(), options)
}

func (b *liveBench) runWith(runner *LiveArchiver, options Options) Result {
	b.t.Helper()
	result := b.attempt(runner, options)
	if result.Status == StatusDone || errors.Is(result.Err, domain.ErrKeptPrivate) {
		runner.OutcomeStored(b.t.Context())
	}
	return result
}

// runWithoutOutcome is run for a server that is killed before it stores the outcome.
func (b *liveBench) runWithoutOutcome(options Options) Result {
	b.t.Helper()
	return b.attempt(b.runner(), options)
}

func (b *liveBench) attempt(runner *LiveArchiver, options Options) Result {
	b.t.Helper()
	options.Fetch = b.fetch
	report, err := runner.ArchiveMany(b.t.Context(), []string{b.job.URL}, options)
	if err != nil {
		b.t.Fatal(err)
	}
	if len(report.Results) != 1 {
		b.t.Fatalf("report = %+v", report)
	}
	return report.Results[0]
}

func (b *liveBench) dir() string { return filepath.Join(b.work, b.job.ID) }

// localFiles returns the footage that is still on disk, by name.
func (b *liveBench) localFiles() map[string]string {
	b.t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(b.dir(), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".mkv") {
			return err
		}
		data, err := os.ReadFile(path) // #nosec G304 G122 -- test directory
		files[entry.Name()] = string(data)
		return err
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		b.t.Fatal(err)
	}
	return files
}

func (b *liveBench) want(result Result, status Status, wantErr error) {
	b.t.Helper()
	if result.Status != status || !errors.Is(result.Err, wantErr) {
		b.t.Fatalf("result = %s, %v; want %s, %v", result.Status, result.Err, status, wantErr)
	}
}

func (b *liveBench) wantArchived(want map[string]string) {
	b.t.Helper()
	got := b.archive.items[liveID]
	if len(got) != len(want) {
		b.t.Fatalf("item holds %v, want %v", got, want)
	}
	for name, content := range want {
		if got[name] != content {
			b.t.Fatalf("item holds %v, want %v", got, want)
		}
	}
}

func segmentName(sequence int) string { return fmt.Sprintf("live1-%06d.mkv", sequence) }

// siteAnswer is one answer to a probe.
type siteAnswer struct {
	info domain.Info
	err  error
}

func answer(availability, liveStatus string) siteAnswer {
	info := testInfo("live1", liveURL)
	info.Availability, info.LiveStatus = availability, liveStatus
	return siteAnswer{info: info}
}

func running() siteAnswer          { return answer("public", "is_live") }
func refused(err error) siteAnswer { return siteAnswer{err: fmt.Errorf("probe: %w", err)} }

// scriptedSite gives its answers in order and repeats the last one.
type scriptedSite struct {
	answers []siteAnswer
	calls   int
	urls    []string
}

func (s *scriptedSite) Entries(context.Context, string, domain.FetchOptions) ([]ports.Entry, error) {
	return nil, errors.New("live jobs do not list entries")
}

func (s *scriptedSite) Probe(ctx context.Context, url string, _ domain.FetchOptions) (domain.Info, error) {
	if err := ctx.Err(); err != nil {
		return domain.Info{}, err
	}
	next := s.answers[min(s.calls, len(s.answers)-1)]
	s.calls++
	s.urls = append(s.urls, url)
	return next.info, next.err
}

// then replaces the answers for the following probes.
func (s *scriptedSite) then(answers ...siteAnswer) { s.calls, s.answers = 0, answers }

// scriptedRecorder plays one script per recording.
type scriptedRecorder struct {
	b        *liveBench
	scripts  []func(*recording) (ports.LiveRecordResult, error)
	requests []ports.LiveRecordRequest
}

type recording struct {
	t         *testing.T
	b         *liveBench
	ctx       context.Context
	request   ports.LiveRecordRequest
	onSegment func(context.Context, domain.LiveSegment) error
}

func (r *scriptedRecorder) Record(
	ctx context.Context,
	request ports.LiveRecordRequest,
	onSegment func(context.Context, domain.LiveSegment) error,
) (ports.LiveRecordResult, error) {
	index := len(r.requests)
	r.requests = append(r.requests, request)
	if index >= len(r.scripts) {
		r.b.t.Errorf("unexpected recording %d", index+1)
		return ports.LiveRecordResult{}, errors.New("unexpected recording")
	}
	return r.scripts[index](&recording{t: r.b.t, b: r.b, ctx: ctx, request: request, onSegment: onSegment})
}

func (r *scriptedRecorder) plays(scripts ...func(*recording) (ports.LiveRecordResult, error)) {
	r.scripts = append(r.scripts, scripts...)
}

// segments delivers one segment per content, starting at ResumeSequence, and
// ends the stream.
func segments(contents ...string) func(*recording) (ports.LiveRecordResult, error) {
	return func(r *recording) (ports.LiveRecordResult, error) {
		for index, content := range contents {
			if err := r.deliver(r.request.ResumeSequence+index, content); err != nil {
				return ports.LiveRecordResult{}, err
			}
		}
		return ports.LiveRecordResult{Ended: true}, nil
	}
}

// interrupted delivers segments and then stops with err before the stream ends.
func interrupted(err error, contents ...string) func(*recording) (ports.LiveRecordResult, error) {
	return func(r *recording) (ports.LiveRecordResult, error) {
		if _, deliverErr := segments(contents...)(r); deliverErr != nil {
			return ports.LiveRecordResult{}, deliverErr
		}
		return ports.LiveRecordResult{}, err
	}
}

func (r *recording) write(name, content string) string {
	r.t.Helper()
	path := filepath.Join(r.request.Dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
	return path
}

const testSegment = 45 * time.Minute

// deliver records one segment and hands it over.
func (r *recording) deliver(sequence int, content string) error {
	r.t.Helper()
	return r.onSegment(r.ctx, r.closed(sequence, content))
}

// closed records one segment, which then waits to be handed over.
func (r *recording) closed(sequence int, content string) domain.LiveSegment {
	r.t.Helper()
	r.b.pass(testSegment)
	path := r.write(segmentName(sequence), content)
	r.b.stamp(path)
	return r.segment(sequence, path, r.b.now())
}

func (r *recording) deliverFile(sequence int, path string) error {
	return r.onSegment(r.ctx, r.segment(sequence, path, r.b.now()))
}

func (r *recording) segment(sequence int, path string, end time.Time) domain.LiveSegment {
	return domain.LiveSegment{
		JobID: r.request.JobID, Sequence: sequence, Name: filepath.Base(path), Path: path,
		StartedAt: end.Add(-testSegment), EndedAt: end,
	}
}

// leaveBehind stores segment 2, which the recorder closed when it was stopped,
// 20 minutes after segment 1. The next run begins an hour later.
func (b *liveBench) leaveBehind(content string) {
	b.t.Helper()
	b.pass(20 * time.Minute)
	path := filepath.Join(b.dir(), segmentName(2))
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		b.t.Fatal(err)
	}
	b.stamp(path)
	b.pass(time.Hour)
}

// handOver delivers a file an earlier run left. Repairing it writes it anew.
func (r *recording) handOver(sequence int, repaired bool) error {
	r.t.Helper()
	path := filepath.Join(r.request.Dir, segmentName(sequence))
	info, err := os.Stat(path)
	if err != nil {
		r.t.Error(err)
		return err
	}
	if repaired {
		r.b.stamp(path)
	}
	return r.onSegment(r.ctx, r.segment(sequence, path, info.ModTime()))
}

func (r *recording) chat(lines string) []domain.File {
	const name = "live1.live_chat.json"
	return []domain.File{{Name: name, Path: r.write(name, lines), Size: int64(len(lines))}}
}

var errNotListed = errors.New("not listed before the verify timeout")

// contentArchive stores file contents and compares them like archive.org.
type contentArchive struct {
	t  *testing.T
	mu sync.Mutex
	// onVerify runs before each verification.
	onVerify func()
	items    map[string]map[string]string
	// foreign is the item Find returns instead of a stored one.
	foreign *domain.ExistingItem
	// fails holds the errors of the next calls per method; nil succeeds.
	fails map[string][]error
	calls []string
	// sent names the files that were accepted, in order.
	sent []string
	// unlisted keeps accepted uploads out of the listing until it is 0; every
	// listing request counts it down.
	unlisted int
	// lost names a file that never appears in the listing.
	lost string
}

func newContentArchive(t *testing.T) *contentArchive {
	return &contentArchive{t: t, items: map[string]map[string]string{}, fails: map[string][]error{}}
}

// fail sets the errors of the next calls of a method while a run may use it.
func (a *contentArchive) fail(method string, errs ...error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.fails[method] = errs
}

func (a *contentArchive) count(method string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, call := range a.calls {
		if call == method {
			n++
		}
	}
	return n
}

func (a *contentArchive) next(ctx context.Context, method string) error {
	a.calls = append(a.calls, method)
	if err := ctx.Err(); err != nil {
		return err
	}
	if queue := a.fails[method]; len(queue) > 0 {
		a.fails[method] = queue[1:]
		return queue[0]
	}
	return nil
}

func (a *contentArchive) Find(ctx context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.next(ctx, "find"); err != nil {
		return domain.ExistingItem{}, false, err
	}
	if a.foreign != nil {
		return *a.foreign, true, nil
	}
	identifier := testIdentifier(info)
	files, found := a.items[identifier]
	return domain.ExistingItem{Identifier: identifier, HasMedia: len(files) > 0}, found, nil
}

func (a *contentArchive) Upload(ctx context.Context, item domain.Item) error {
	return a.put(ctx, "upload", item)
}

func (a *contentArchive) Append(ctx context.Context, item domain.Item) error {
	return a.put(ctx, "append", item)
}

func (a *contentArchive) put(ctx context.Context, method string, item domain.Item) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.next(ctx, method); err != nil {
		return err
	}
	if a.items[item.Identifier] == nil {
		if method == "append" {
			return errors.New("HTTP 404 NoSuchBucket")
		}
		a.items[item.Identifier] = map[string]string{}
	}
	for _, file := range item.Files {
		data, err := os.ReadFile(file.Path)
		if err != nil {
			return err
		}
		if old, exists := a.items[item.Identifier][file.Name]; exists && old != string(data) {
			a.t.Errorf("%s of %s overwrote other content", method, file.Name)
		}
		a.items[item.Identifier][file.Name] = string(data)
		a.sent = append(a.sent, file.Name)
	}
	return nil
}

func (a *contentArchive) Verify(ctx context.Context, item domain.Item) error {
	if a.onVerify != nil {
		a.onVerify()
	}
	present, err := a.listed(ctx, "verify", item)
	if err == nil && !present {
		// The real client waits half an hour here.
		a.t.Errorf("waited for files that were never sent: %+v", item.Files)
		return errors.New("not listed")
	}
	return err
}

// Item implements the part of the real client that lists an item.
func (a *contentArchive) Item(_ context.Context, identifier string) (domain.ExistingItem, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	files, found := a.items[identifier]
	item := domain.ExistingItem{Identifier: identifier}
	for name, content := range files {
		item.Originals = append(item.Originals, domain.ArchivedFile{Name: name, Size: int64(len(content)), MD5: "known"})
	}
	return item, found, nil
}

func (a *contentArchive) Present(ctx context.Context, item domain.Item) (bool, error) {
	return a.listed(ctx, "present", item)
}

func (a *contentArchive) listed(ctx context.Context, method string, item domain.Item) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.next(ctx, method); err != nil {
		return false, err
	}
	if a.unlisted > 0 && len(a.items[item.Identifier]) > 0 {
		a.unlisted--
		if method == "verify" {
			return false, errNotListed
		}
		return false, nil
	}
	present := true
	for _, file := range item.Files {
		if file.Name == a.lost {
			if method == "verify" {
				return false, errNotListed
			}
			return false, nil
		}
		data, err := os.ReadFile(file.Path)
		if err != nil {
			return false, err
		}
		remote, exists := a.items[item.Identifier][file.Name]
		if exists && remote != string(data) {
			return false, domain.ErrRemoteFileDiffers
		}
		present = present && exists
	}
	return present, nil
}

func (b *liveBench) wantCleaned() {
	b.t.Helper()
	if _, err := os.Stat(b.dir()); !errors.Is(err, os.ErrNotExist) {
		b.t.Fatalf("work directory remains after everything is archived: %v, %v", err, b.localFiles())
	}
}
