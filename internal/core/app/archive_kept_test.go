package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// keptEnv archives a past broadcast for a queued job, attempt after attempt.
type keptEnv struct {
	*extrasEnv
	archiver *Archiver
	options  Options
	// uploads are the errors of the next uploads.
	uploads   []error
	downloads int
	// broken, when set, is called instead of a download.
	broken func(ctx context.Context, dir string) error
}

func newKeptEnv(t *testing.T) *keptEnv {
	t.Helper()
	e := &keptEnv{extrasEnv: newTwitchEnv(t)}
	e.changeInfo(func(info *domain.Info) {
		info.StreamID = twitchStreamID
		info.Raw = []byte(`{"id":"aaaaaaaaaaa","timestamp":1798021352,"url":"https://media.example/index.m3u8?token=secret","title":"t"}`)
	})
	e.archiver = e.extrasEnv.archiver()
	e.archiver.Downloader = keptDownloader{e}
	e.archiver.Store = &keptArchive{extrasArchive: &extrasArchive{fakeArchive: e.archive, env: e.extrasEnv}, env: e}
	e.options = extrasOptions()
	e.options.KeepAs = "job1"
	return e
}

type keptDownloader struct{ env *keptEnv }

func (d keptDownloader) Download(ctx context.Context, url, dir string, opts domain.FetchOptions) (ports.Download, error) {
	d.env.downloads++
	if d.env.broken != nil {
		return ports.Download{}, d.env.broken(ctx, dir)
	}
	return d.env.downloader.Download(ctx, url, dir, opts)
}

type keptArchive struct {
	*extrasArchive
	env *keptEnv
}

func (a *keptArchive) Upload(ctx context.Context, item domain.Item) error {
	if len(a.env.uploads) > 0 {
		err := a.env.uploads[0]
		a.env.uploads = a.env.uploads[1:]
		if err != nil {
			return err
		}
	}
	return a.extrasArchive.Upload(ctx, item)
}

func (e *keptEnv) attempt(ctx context.Context) Result {
	e.t.Helper()
	report, err := e.archiver.ArchiveMany(ctx, []string{videoURL}, e.options)
	if ctx.Err() == nil && err != nil || len(report.Results) != 1 {
		e.t.Fatalf("report %+v, %v", report, err)
	}
	return report.Results[0]
}

// gone makes the site forget the video.
func (e *keptEnv) gone() {
	delete(e.resolver.infos, videoURL)
	e.broken = func(context.Context, string) error { return domain.ErrUnavailable }
}

func (e *keptEnv) onDisk() []string {
	e.t.Helper()
	var names []string
	err := filepath.WalkDir(e.archiver.WorkDir, func(_ string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			names = append(names, entry.Name())
		}
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return names
}

func (e *keptEnv) wantArchived(res Result, downloads int) {
	e.t.Helper()
	if res.Status != StatusDone || res.Err != nil {
		e.t.Fatalf("result %s, %v", res.Status, res.Err)
	}
	if e.downloads != downloads {
		e.t.Errorf("%d downloads, want %d", e.downloads, downloads)
	}
	if e.files["aaaaaaaaaaa.webm"] != "media" || !strings.Contains(e.files["aaaaaaaaaaa.live_chat.json"], "Kappa") {
		e.t.Errorf("files %q", e.names())
	}
	if left, _ := os.ReadDir(e.archiver.WorkDir); len(left) > 0 {
		e.t.Errorf("on the disk: %v", left)
	}
	if c := &e.archiver.claims; c.total != 0 || c.data != 0 || c.disk[e.archiver.WorkDir] != 0 {
		e.t.Errorf("room was not given back: %d bytes, %d data", c.total, c.data)
	}
}

// A stop of the server must not cost a finished download: Twitch may have deleted
// the broadcast when the server is back.
func TestDownloadSurvivesAStop(t *testing.T) {
	for name, prepare := range map[string]func(e *keptEnv, stop context.CancelFunc){
		"while the chat is read": func(e *keptEnv, stop context.CancelFunc) {
			e.chat.during = func(ctx context.Context, _ string) error { stop(); return ctx.Err() }
		},
		"during the upload": func(e *keptEnv, stop context.CancelFunc) { e.uploads = []error{errStopped{stop}} },
	} {
		t.Run(name, func(t *testing.T) {
			e := newKeptEnv(t)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			prepare(e, stop)
			if res := e.attempt(ctx); res.Status == StatusDone {
				t.Fatalf("result %+v", res)
			}
			kept := e.onDisk()
			if !slices.Contains(kept, "aaaaaaaaaaa.webm") || !slices.Contains(kept, keptFile) {
				t.Fatalf("on the disk: %v", kept)
			}
			if note, _ := os.ReadFile(filepath.Join(e.archiver.WorkDir, keptPrefix+"job1", keptFile)); strings.Contains(string(note), "secret") {
				t.Error("the note holds the token of an address")
			}
			e.gone()
			e.chat.during = nil
			res := e.attempt(t.Context())
			e.wantArchived(res, 1)
			if res.Identifier == "" || res.Extras.Chat == nil {
				t.Errorf("result %+v", res)
			}
		})
	}
}

// never is the answer to whether a job gets another attempt: it does not.
func never() bool { return true }

// errStopped is an upload that ends because the server stops.
type errStopped struct{ stop func() }

func (e errStopped) Error() string { e.stop(); return "interrupted" }

func TestDownloadSurvivesAFailedUpload(t *testing.T) {
	refused := errors.New("connection reset")
	t.Run("next attempt", func(t *testing.T) {
		e := newKeptEnv(t)
		e.uploads = []error{refused, refused}
		for range 2 {
			if res := e.attempt(t.Context()); !errors.Is(res.Err, refused) {
				t.Fatal(res.Err)
			}
		}
		e.wantArchived(e.attempt(t.Context()), 1)
	})
	t.Run("rejected keys", func(t *testing.T) {
		e := newKeptEnv(t)
		e.uploads, e.options.LastAttempt = []error{domain.ErrArchiveKeys}, never
		e.attempt(t.Context())
		if len(e.onDisk()) == 0 {
			t.Error("the job goes on when the keys are repaired, but the video is gone")
		}
	})
	t.Run("the archive is still busy", func(t *testing.T) {
		e := newKeptEnv(t)
		e.uploads, e.options.LastAttempt = []error{&UploadPendingError{RetryAt: time.Now().Add(time.Hour), Reason: "x"}}, never
		e.attempt(t.Context())
		if len(e.onDisk()) == 0 {
			t.Error("the job looks again later, but the video is gone")
		}
	})
	for name, failure := range map[string]error{"last attempt": refused, "blocked": domain.ErrArchiveAccess} {
		t.Run(name, func(t *testing.T) {
			e := newKeptEnv(t)
			e.uploads, e.options.LastAttempt = []error{failure}, never
			e.attempt(t.Context())
			if e.gone(); keptBytes(e.archiver.WorkDir) != 0 {
				t.Error("other videos wait for room that no job gives back")
			}
			e.wantArchived(e.attempt(t.Context()), 1) // somebody has repeated the job
		})
	}
	for name, change := range map[string]func(*keptEnv){
		"no job":     func(e *keptEnv) { e.options.KeepAs = "" },
		"bad job ID": func(e *keptEnv) { e.options.KeepAs = "../job1" },
		"a video that stays": func(e *keptEnv) {
			e.changeInfo(func(info *domain.Info) { info.StreamID = "" })
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newKeptEnv(t)
			change(e)
			e.uploads = []error{refused}
			if res := e.attempt(t.Context()); !errors.Is(res.Err, refused) {
				t.Fatal(res.Err)
			}
			if left, _ := os.ReadDir(e.archiver.WorkDir); len(left) > 0 {
				t.Errorf("on the disk: %v", left)
			}
		})
	}
}

// Somebody else has archived the broadcast meanwhile.
func TestKeptDownloadGoesWhenTheVideoIsArchived(t *testing.T) {
	e := newKeptEnv(t)
	e.uploads = []error{errors.New("connection reset")}
	res := e.attempt(t.Context())
	e.archive.existing[res.Identifier] = domain.ExistingItem{Identifier: res.Identifier, HasMedia: true}
	if res = e.attempt(t.Context()); res.Status != StatusSkipped {
		t.Fatalf("result %s, %v", res.Status, res.Err)
	}
	if left := e.onDisk(); len(left) > 0 {
		t.Errorf("on the disk: %v", left)
	}
}

// Whatever is not exactly the finished download is downloaded again.
func TestDamagedDownloadIsNotUsed(t *testing.T) {
	for name, damage := range map[string]func(dir string) error{
		"video cut off":    func(dir string) error { return os.Truncate(filepath.Join(dir, "aaaaaaaaaaa.webm"), 2) },
		"video missing":    func(dir string) error { return os.Remove(filepath.Join(dir, "aaaaaaaaaaa.webm")) },
		"note without end": func(dir string) error { return os.Truncate(filepath.Join(dir, keptFile), 20) },
		"another video": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, keptFile), []byte(`{"info":{"id":"other"}}`), 0o600)
		},
		"file for the note": func(dir string) error {
			return errors.Join(os.Remove(filepath.Join(dir, keptFile)), os.Mkdir(filepath.Join(dir, keptFile), 0o700))
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newKeptEnv(t)
			e.uploads = []error{errors.New("connection reset")}
			e.attempt(t.Context())
			if err := damage(filepath.Join(e.archiver.WorkDir, keptPrefix+"job1")); err != nil {
				t.Fatal(err)
			}
			e.wantArchived(e.attempt(t.Context()), 2)
		})
	}
}

// One piece that Twitch does not hand out ends an attempt. The next one goes on
// with the pieces that are there.
func TestPartOfADownloadIsContinued(t *testing.T) {
	const part = "aaaaaaaaaaa.mp4.part"
	incomplete := fmt.Errorf("fragment 13 not found: %w", domain.ErrIncompleteDownload)
	write := func(dir string) error {
		return errors.Join(os.WriteFile(filepath.Join(dir, part), []byte("half"), 0o600),
			os.WriteFile(filepath.Join(dir, "aaaaaaaaaaa.mp4.ytdl"), []byte("{}"), 0o600),
			os.WriteFile(filepath.Join(dir, "aaaaaaaaaaa.info.json"), []byte("{}"), 0o600))
	}
	t.Run("after an error of yt-dlp", func(t *testing.T) {
		e := newKeptEnv(t)
		e.broken = func(_ context.Context, dir string) error { return errors.Join(write(dir), incomplete) }
		e.attempt(t.Context())
		e.broken = func(_ context.Context, dir string) error {
			entries, err := os.ReadDir(dir)
			entries = slices.DeleteFunc(entries, func(e os.DirEntry) bool { return e.Name() == keptList })
			if len(entries) != 2 || entries[0].Name() != part {
				t.Errorf("the next attempt finds %v, %v", entries, err)
			}
			return incomplete
		}
		e.attempt(t.Context())
		e.options.LastAttempt = never
		e.attempt(t.Context())
		if e.downloads != 3 || len(e.onDisk()) > 0 {
			t.Errorf("%d downloads, on the disk: %v", e.downloads, e.onDisk())
		}
	})
	t.Run("not after a stop in the middle of a piece", func(t *testing.T) {
		e := newKeptEnv(t)
		ctx, stop := context.WithCancel(t.Context())
		e.broken = func(_ context.Context, dir string) error { stop(); return errors.Join(write(dir), ctx.Err()) }
		e.attempt(ctx)
		if left := e.onDisk(); len(left) > 0 {
			t.Errorf("on the disk: %v", left)
		}
	})
	t.Run("not when it takes the room of the whole video", func(t *testing.T) {
		e := newKeptEnv(t)
		dir := filepath.Join(e.archiver.WorkDir, keptPrefix+"job1")
		if err := errors.Join(os.MkdirAll(dir, 0o700), write(dir), os.WriteFile(filepath.Join(dir, keptPart), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		e.changeInfo(func(info *domain.Info) { info.Filesize = 100 })
		e.archiver.Disk = &fullUntilRemoved{part: filepath.Join(dir, part)}
		e.wantArchived(e.attempt(t.Context()), 1)
	})
}

// fullUntilRemoved has no room while the file exists.
type fullUntilRemoved struct{ part string }

func (d *fullUntilRemoved) Free(string) (uint64, error) {
	if fileExists(d.part) {
		return 1, nil
	}
	return 1 << 30, nil
}

// A finished download needs no more room, so a full disk does not stop its upload.
func TestKeptDownloadNeedsNoRoom(t *testing.T) {
	e := newKeptEnv(t)
	e.uploads = []error{errors.New("connection reset")}
	e.attempt(t.Context())
	disk := &changingDisk{}
	e.archiver.Disk, e.archiver.ReserveBytes, e.archiver.MaxWorkBytes = disk, 100, 1
	res := e.attempt(t.Context())
	if res.Status != StatusDone || e.downloads != 1 {
		t.Errorf("result %s, %v after %d downloads", res.Status, res.Err, e.downloads)
	}
}

// Memory is empty after a restart of the computer.
func TestBroadcastsAreNotDownloadedIntoMemory(t *testing.T) {
	archiver := &Archiver{Disk: &changingDisk{}, WorkDir: "work", RAMDir: "ram"}
	archiver.Disk.(*changingDisk).free.Store(1 << 40)
	for lasting, want := range map[bool]string{true: "work", false: "ram"} {
		if dir, err := archiver.chooseDir(need{disk: 1, known: true, lasting: lasting}, map[string]uint64{}); err != nil || dir != want {
			t.Errorf("lasting %v: %q, %v", lasting, dir, err)
		}
	}
}

func TestDownloadsOfEndedJobsAreDeleted(t *testing.T) {
	store := openDispatchStore(t, time.Now)
	const list = "/data/jobs.sqlite"
	yes := func(string) error { return nil }
	complete := func(dir string) error { return os.WriteFile(filepath.Join(dir, keptFile), []byte("{}"), 0o600) }
	of := func(name string) func(string) error {
		return func(dir string) error {
			return errors.Join(complete(dir), os.WriteFile(filepath.Join(dir, keptList), []byte(name), 0o600))
		}
	}
	old := func(dir string) error {
		mark, then := filepath.Join(dir, keptEnded), time.Now().Add(-keptAfterEnd-time.Hour)
		return errors.Join(of(list)(dir), os.WriteFile(mark, nil, 0o600), os.Chtimes(mark, then, then))
	}
	dir := t.TempDir()
	var foreign, removed, wantForeign, wantRemoved []string
	stays := map[string]bool{"yt2aorg-123": true, "other": true}
	for i, tt := range []struct {
		name    string
		state   domain.JobState
		prepare func(dir string) error
		stays   bool
		foreign bool
	}{
		{"waits", domain.JobQueued, yes, true, false},
		{"cancelled", domain.JobCancelled, of(list), false, false},
		{"done", domain.JobDone, complete, false, false},
		{"failed, complete", domain.JobFailed, of(list), true, false},
		{"blocked, complete", domain.JobBlocked, of(list), true, false},
		{"failed, a part", domain.JobFailed, yes, false, false},
		{"failed long ago", domain.JobFailed, old, false, false},
		{"not in this list", "", complete, true, true},
		{"not in this list, not by an older version", "", of(list), true, true},
		{"deleted from this list", "", old, false, false},
		{"cancelled in this list, used by a copy of it", domain.JobCancelled, of("/copy/jobs.sqlite"), true, true},
	} {
		id := fmt.Sprintf("unknown%d", i)
		if tt.state != "" {
			job := mustDispatchEnqueue(t, store, domain.Job{URL: fmt.Sprintf("https://www.twitch.tv/videos/%d", i+1)})
			id = job.ID
			setState(t, store, job, tt.state)
		}
		stays[keptPrefix+id] = tt.stays
		path := filepath.Join(dir, keptPrefix+id)
		if err := errors.Join(os.MkdirAll(path, 0o700), tt.prepare(path)); err != nil {
			t.Fatal(tt.name, err)
		}
		if tt.foreign {
			wantForeign = append(wantForeign, id)
		} else if !tt.stays {
			wantRemoved = append(wantRemoved, id)
		}
	}
	for _, name := range []string{"yt2aorg-123", "other"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	kept := KeptDownloads{WorkDir: dir, Jobs: store, List: list,
		OnForeign: func(k KeptDownload) { foreign = append(foreign, k.Job) },
		OnRemoved: func(k KeptDownload) { removed = append(removed, k.Job) }}
	if err := kept.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	for name, stays := range stays {
		if fileExists(filepath.Join(dir, name)) != stays {
			t.Errorf("%s: want it to stay: %v", name, stays)
		}
	}
	for what, ids := range map[string][2][]string{"told about": {foreign, wantForeign}, "removed": {removed, wantRemoved}} {
		slices.Sort(ids[0])
		slices.Sort(ids[1])
		if !slices.Equal(ids[0], ids[1]) {
			t.Errorf("%s %q, want %q", what, ids[0], ids[1])
		}
	}
	if err := (KeptDownloads{WorkDir: filepath.Join(dir, "missing"), Jobs: store}).Sweep(t.Context()); err != nil {
		t.Errorf("without a work directory: %v", err)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if err := kept.Run(ctx); err != nil {
		t.Error(err)
	}
}

// setState brings a new job into the state in which another run has left it.
func setState(t *testing.T, store *sqlstore.Store, job domain.Job, state domain.JobState) {
	t.Helper()
	switch state {
	case domain.JobQueued:
	case domain.JobCancelled:
		if err := store.Cancel(t.Context(), job.ID); err != nil {
			t.Fatal(err)
		}
	default:
		leased, ok, err := store.Lease(t.Context(), "earlier", time.Minute, ports.LeaseFilter{Only: []string{job.ID}})
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		leased.State = state
		if err := store.Complete(t.Context(), leased); err != nil {
			t.Fatal(err)
		}
	}
}

// The archive has the video only when it lists it. Until then the download stays, and
// when the archive lost what it had accepted, it is sent again without the site.
func TestAcceptedDownloadStaysUntilItIsListed(t *testing.T) {
	e := newKeptEnv(t)
	now := time.Now()
	e.options.Proof = &UploadProof{Now: func() time.Time { return now }, Save: func(context.Context, domain.UploadJournal) error { return nil }}
	e.options.Proof.Journal = domain.UploadJournal{Identifier: "x", Names: []string{"a.webm"},
		Files: []domain.SentFile{{Name: "a.webm", At: now, Accepted: true}}}
	e.uploads = []error{&UploadPendingError{RetryAt: now.Add(time.Hour), Reason: "a.webm is not listed yet"}}
	if res := e.attempt(t.Context()); res.Status == StatusDone || len(e.onDisk()) == 0 {
		t.Fatalf("result %s, %v; on the disk: %q", res.Status, res.Err, e.onDisk())
	}
	e.gone()
	e.options.Proof = nil
	e.wantArchived(e.attempt(t.Context()), 1)
}

// A server that dies again and again during the upload of a complete download has more
// attempts, as only the upload is missing.
func TestCompleteDownloadGetsMoreAttempts(t *testing.T) {
	for name, downloaded := range map[string]bool{"downloaded": true, "not downloaded": false} {
		clock := newTestClock()
		store := openDispatchStore(t, clock.now)
		job := mustDispatchEnqueue(t, store, domain.Job{URL: broadcastURL(1)})
		runs := 0
		d := &Dispatcher{Store: store, Owner: "worker", MaxAttempts: 2, Now: clock.now,
			Downloaded: func() []string {
				if downloaded {
					return []string{job.ID}
				}
				return nil
			},
			RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
				return runnerOf(func(context.Context, Options) (Report, error) {
					runs++
					return Report{Results: []Result{{URL: job.URL, Status: StatusDone}}}, nil
				}), nil
			}}
		for range 2 { // two runs that ended without a word
			if _, ok, err := store.Lease(t.Context(), "killed", time.Minute, ports.LeaseFilter{}); err != nil || !ok {
				t.Fatal(ok, err)
			}
			clock.advance(time.Hour)
		}
		mustDispatch(t, d)
		want := domain.JobFailed
		if downloaded {
			want = domain.JobDone
		}
		if stored := mustGetJob(t, store, job.ID); stored.State != want || (runs == 1) != downloaded {
			t.Errorf("%s: job %s after %d runs, want %s", name, stored.State, runs, want)
		}
	}
}

// Whether there will be another attempt is known only at the end of one: an upload that
// got a video through begins a new series.
func TestLastAttemptIsDecidedAtItsEnd(t *testing.T) {
	store := openDispatchStore(t, time.Now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: broadcastURL(1)})
	var before, after bool
	d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 1,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return runnerOf(func(ctx context.Context, options Options) (Report, error) {
				before = options.LastAttempt()
				journal := domain.UploadJournal{Identifier: "item", Names: []string{"a.mp4", "b.mp4"},
					Files: []domain.SentFile{{Name: "a.mp4", At: time.Now(), Accepted: true}, {Name: "b.mp4", At: time.Now()}}}
				if err := options.Proof.Save(ctx, journal); err != nil {
					t.Error(err)
				}
				after = options.LastAttempt()
				if options.KeepAs != job.ID {
					t.Errorf("kept as %q", options.KeepAs)
				}
				return Report{}, errors.New("connection reset")
			}), nil
		}}
	mustDispatch(t, &d)
	if stored := mustGetJob(t, store, job.ID); !before || after || stored.State != domain.JobQueued {
		t.Errorf("last attempt: %v, then %v; job %s", before, after, stored.State)
	}
}

type runnerOf func(context.Context, Options) (Report, error)

func (r runnerOf) ArchiveMany(ctx context.Context, _ []string, options Options) (Report, error) {
	return r(ctx, options)
}
