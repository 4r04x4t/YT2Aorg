package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/budget"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestDispatcherGracefulStopNeverUsesAnAttempt(t *testing.T) {
	t.Parallel()

	interrupted := fmt.Errorf("record live stream: %w", context.Canceled)
	for _, tt := range []struct {
		name         string
		result       Result
		runErr       error
		earlier      int
		wantState    domain.JobState
		wantAttempts int
	}{
		{name: "failed report of a live job", result: Result{Status: StatusFailed, Err: interrupted}, wantState: domain.JobQueued},
		{name: "report and error", result: Result{Status: StatusFailed, Err: interrupted}, runErr: context.Canceled, wantState: domain.JobQueued},
		{name: "earlier failures stay counted", result: Result{Status: StatusFailed, Err: interrupted}, earlier: 1,
			wantState: domain.JobQueued, wantAttempts: 1},
		{name: "progress clears earlier failures", result: Result{Status: StatusFailed, Err: interrupted, MadeProgress: true},
			runErr: context.Canceled, earlier: 1, wantState: domain.JobQueued},
		{name: "finished anyway", result: Result{Status: StatusDone}, runErr: context.Canceled,
			wantState: domain.JobDone, wantAttempts: 1},
		{name: "blocked for a real reason", result: Result{Status: StatusBlocked, Err: domain.ErrAgeRestricted}, runErr: context.Canceled,
			wantState: domain.JobBlocked, wantAttempts: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/stop", Kind: domain.JobLive})
			failJob(t, store, tt.earlier, clock.now())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: tt.earlier + 1, Now: clock.now,
				RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
					cancel()
					tt.result.URL = url
					return Report{Results: []Result{tt.result}}, tt.runErr
				})}
			if handled, err := d.DispatchNext(ctx); !handled || err != nil {
				t.Fatalf("dispatch: handled=%t err=%v", handled, err)
			}
			stored := mustGetJob(t, store, job.ID)
			if stored.State != tt.wantState || stored.Attempts != tt.wantAttempts {
				t.Fatalf("job = %+v, want %s with %d attempts", stored, tt.wantState, tt.wantAttempts)
			}
			if stored.State == domain.JobQueued && stored.NotBefore.After(clock.now()) {
				t.Fatalf("released job waits until %s", stored.NotBefore)
			}
		})
	}
}

// failJob uses up attempts of the only queued job.
func failJob(t *testing.T, store ports.JobStore, times int, retryAt time.Time) {
	t.Helper()
	for range times {
		job, ok, err := store.Lease(t.Context(), "earlier", time.Minute)
		if err != nil || !ok {
			t.Fatalf("lease: ok=%t err=%v", ok, err)
		}
		if err := store.Fail(t.Context(), job, retryAt); err != nil {
			t.Fatal(err)
		}
	}
}

// stoppingArchive stops the server right after an upload was verified.
type stoppingArchive struct {
	*fakeArchive
	stop context.CancelFunc
}

func (a stoppingArchive) Verify(context.Context, domain.Item) error {
	a.stop()
	return nil
}

func TestDispatcherKeepsVerifiedUploadWhenStoppedAfterwards(t *testing.T) {
	t.Parallel()

	store := openDispatchStore(t, time.Now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
	e := newEnv()
	setInfo(e, func(info *domain.Info) { info.Availability = "public" })
	archiver := e.archiver(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	archiver.Store = stoppingArchive{fakeArchive: e.archive, stop: cancel}
	notifier := &recordingNotifier{}
	d := Dispatcher{Store: store, Owner: "worker", Notifier: notifier,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }}
	if handled, err := d.DispatchNext(ctx); !handled || err != nil {
		t.Fatalf("dispatch: handled=%t err=%v", handled, err)
	}
	if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobDone || stored.ItemURL == "" {
		t.Fatalf("verified upload was lost: %+v", stored)
	}
	if _, terminal := notifier.counts(); len(terminal) != 1 {
		t.Fatalf("terminal notifications = %v, want one", terminal)
	}
}

func TestDispatcherProgressStartsNewAttemptBudget(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		progress  bool
		err       error
		status    Status
		wantState domain.JobState
		wantWait  time.Duration
	}{
		{name: "without progress", status: StatusFailed, err: errors.New("network"), wantState: domain.JobFailed},
		{name: "with progress", progress: true, status: StatusFailed, err: errors.New("network"),
			wantState: domain.JobQueued, wantWait: defaultBackoffBase},
		{name: "bot check after progress", progress: true, status: StatusBlocked, err: domain.ErrBotCheck,
			wantState: domain.JobQueued, wantWait: defaultSiteCooldown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/live", Kind: domain.JobLive})
			failJob(t, store, 2, clock.now())
			d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 3, Now: clock.now,
				Jitter: func(time.Duration) time.Duration { return 0 },
				RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
					return Report{Results: []Result{{URL: url, Status: tt.status, Err: tt.err, MadeProgress: tt.progress}}}, nil
				})}
			mustDispatch(t, &d)
			stored := mustGetJob(t, store, job.ID)
			if stored.State != tt.wantState {
				t.Fatalf("job = %+v, want %s", stored, tt.wantState)
			}
			if tt.progress && (stored.Attempts != 0 || !stored.NotBefore.Equal(clock.now().Add(tt.wantWait))) {
				t.Fatalf("job after progress = %d attempts, next run %s", stored.Attempts, stored.NotBefore)
			}
		})
	}
}

func TestDispatcherWaitsForStreamToStart(t *testing.T) {
	t.Parallel()

	start := newTestClock().now()
	for _, tt := range []struct {
		name     string
		startsAt time.Time
		wantRuns []time.Duration // after the first run at 0
	}{
		{name: "scheduled", startsAt: start.Add(3 * time.Hour), wantRuns: []time.Duration{3 * time.Hour, 3*time.Hour + 5*time.Minute}},
		{name: "late", startsAt: start.Add(-time.Hour), wantRuns: []time.Duration{5 * time.Minute, 10 * time.Minute}},
		{name: "unknown time", wantRuns: []time.Duration{5 * time.Minute, 10 * time.Minute}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/upcoming", Kind: domain.JobLive})
			d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 1, Now: clock.now,
				RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
					err := fmt.Errorf("probe: %w", &domain.StreamNotStartedError{StartsAt: tt.startsAt})
					return Report{Results: []Result{{URL: url, Status: StatusFailed, Err: err}}}, nil
				})}
			for _, want := range tt.wantRuns {
				mustDispatch(t, &d)
				stored := mustGetJob(t, store, job.ID)
				if stored.State != domain.JobQueued || stored.Attempts != 0 ||
					stored.ErrorKind != "stream_not_started" || !stored.NotBefore.Equal(start.Add(want)) {
					t.Fatalf("waiting job = %+v, want the next run after %s", stored, want)
				}
				clock.advance(stored.NotBefore.Sub(clock.now()))
			}
			giveUpAt := start.Add(24 * time.Hour) // the first run counts when it came later
			if tt.startsAt.After(start) {
				giveUpAt = tt.startsAt.Add(24 * time.Hour)
			}
			clock.advance(giveUpAt.Add(-time.Minute).Sub(clock.now()))
			mustDispatch(t, &d)
			if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobQueued {
				t.Fatalf("job gave up early: %+v", stored)
			}
			clock.advance(5 * time.Minute)
			mustDispatch(t, &d)
			stored := mustGetJob(t, store, job.ID)
			if stored.State != domain.JobBlocked || stored.ErrorKind != "stream_not_started" ||
				!strings.Contains(stored.ErrorMessage, "did not start within 24 hours") {
				t.Fatalf("job 24 hours after the scheduled start = %+v", stored)
			}
		})
	}
}

func TestDispatcherArchivesStreamOnceTheSitePublishesIt(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
	e := newEnv()
	setInfo(e, func(info *domain.Info) { info.Availability, info.LiveStatus = "public", "post_live" })
	archiver := e.archiver(t)
	d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 1, Now: clock.now,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }}
	for range 10 {
		mustDispatch(t, &d)
		stored := mustGetJob(t, store, job.ID)
		if stored.State != domain.JobQueued || stored.Attempts != 0 || stored.ErrorKind != "live_not_finished" ||
			!stored.NotBefore.Equal(clock.now().Add(30*time.Minute)) {
			t.Fatalf("job while the site processes the stream = %+v", stored)
		}
		clock.advance(30 * time.Minute)
	}
	setInfo(e, func(info *domain.Info) { info.LiveStatus = "was_live" })
	mustDispatch(t, &d)
	if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobDone {
		t.Fatalf("published stream was not archived: %+v", stored)
	}
}

func TestDispatcherGivesUpOnStreamThatNeverBecomesAVideo(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/post-live"})
	result := Result{Status: StatusBlocked, Err: &dataCapRetryError{
		retryAt: clock.now().Add(20 * 24 * time.Hour), message: "data cap reached",
	}}
	d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 1, Now: clock.now,
		RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
			result.URL = url
			return Report{Results: []Result{result}}, nil
		})}
	// Time that the job spent waiting for something else does not count.
	mustDispatch(t, &d)
	clock.advance(20 * 24 * time.Hour)
	result = Result{Status: StatusSkipped, Err: fmt.Errorf("%w (post_live)", ErrLiveNotFinished)}
	mustDispatch(t, &d)
	clock.advance(71 * time.Hour)
	mustDispatch(t, &d)
	if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobQueued {
		t.Fatalf("job after 71 hours = %+v, want it to wait", stored)
	}
	clock.advance(time.Hour)
	mustDispatch(t, &d)
	stored := mustGetJob(t, store, job.ID)
	if stored.State != domain.JobBlocked || stored.ErrorKind != "live_not_finished" ||
		!strings.Contains(stored.ErrorMessage, "within 72 hours") {
		t.Fatalf("job after 72 hours = %+v, want blocked", stored)
	}
	// A retry by the user starts a new wait.
	if err := store.Retry(t.Context(), job.ID, clock.now()); err != nil {
		t.Fatal(err)
	}
	mustDispatch(t, &d)
	if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobQueued {
		t.Fatalf("job after a retry = %+v, want it to wait again", stored)
	}
}

func TestDispatcherRepeatsFailedCompletion(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	base := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, base, domain.Job{URL: "https://example.test/complete"})
	notifier := &recordingNotifier{}
	d := Dispatcher{
		Store: &flakyStore{JobStore: base, failures: map[string]int{"complete": storeRetries}},
		Owner: "worker", Notifier: notifier, Now: clock.now, Wait: clock.wait,
		RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) { return doneReport(url), nil }),
	}
	mustDispatch(t, &d)
	if stored := mustGetJob(t, base, job.ID); stored.State != domain.JobDone {
		t.Fatalf("job = %+v, want done", stored)
	}
	if _, terminal := notifier.counts(); len(terminal) != 1 {
		t.Fatalf("terminal notifications = %v, want one", terminal)
	}
}

func TestDispatcherBlocksVideoThatCannotFitTheDataCap(t *testing.T) {
	t.Parallel()

	// The fake download has 5 bytes of media and a scrubbed info.json.
	for _, tt := range []struct {
		name          string
		estimate      int64
		dataCap       int64
		wantState     domain.JobState
		wantDownloads int
	}{
		{name: "known size above the cap", estimate: 600, dataCap: 1000, wantState: domain.JobBlocked},
		{name: "real size above the estimate", estimate: 1, dataCap: 30, wantState: domain.JobBlocked, wantDownloads: 1},
		{name: "fits an unused period", estimate: 400, dataCap: 1000, wantState: domain.JobQueued},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
			e := newEnv()
			setInfo(e, func(info *domain.Info) { info.FilesizeApprox, info.Availability = tt.estimate, "public" })
			archiver := e.archiver(t)
			usage := budget.New(filepath.Join(t.TempDir(), "usage.json"), tt.dataCap, budget.Day, budget.WithClock(clock.now))
			archiver.Budget = usage
			d := Dispatcher{Store: store, Owner: "worker", DataCap: tt.dataCap, Now: clock.now,
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }}
			for range 5 {
				if tt.wantState == domain.JobQueued { // another job used most of the period
					if err := usage.Record(t.Context(), tt.dataCap*3/4); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := d.DispatchNext(t.Context()); err != nil {
					t.Fatal(err)
				}
				clock.advance(24 * time.Hour)
			}
			stored := mustGetJob(t, store, job.ID)
			if stored.State != tt.wantState || stored.ErrorKind != "data_cap" ||
				len(e.downloader.downloaded) != tt.wantDownloads || len(e.archive.uploaded) != 0 {
				t.Fatalf("job = %+v after %d downloads, want %s after %d",
					stored, len(e.downloader.downloaded), tt.wantState, tt.wantDownloads)
			}
			need, dataCap, tooSmall := DataCapNeed(stored.ErrorMessage)
			if blocked := tt.wantState == domain.JobBlocked; tooSmall != blocked ||
				blocked && (dataCap != tt.dataCap || need <= dataCap) {
				t.Fatalf("message = %q, read as %d of %d", stored.ErrorMessage, need, dataCap)
			}
		})
	}
}

func TestDispatcherReadsDataCapRefusals(t *testing.T) {
	t.Parallel()

	const dataCap = 1000
	for _, tt := range []struct {
		name    string
		message string
		want    domain.JobState
	}{
		{name: "estimate above the cap", message: "need 1001 bytes, 1000 left", want: domain.JobBlocked},
		{name: "estimate equal to the cap", message: "need 1000 bytes, 999 left", want: domain.JobQueued},
		{name: "upload larger than half the cap", message: "upload needs 501 bytes", want: domain.JobBlocked},
		{name: "upload of half the cap", message: "upload needs 500 bytes", want: domain.JobQueued},
		{name: "unknown size, whole period was not enough", want: domain.JobBlocked,
			message: "the video's size is unknown, 1000 bytes left (download: not enough free disk space)"},
		{name: "unknown size, rest of the period was not enough", want: domain.JobQueued,
			message: "the video's size is unknown, 999 bytes left (download: not enough free disk space)"},
		{name: "no numbers", message: "try again later", want: domain.JobQueued},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/cap"})
			nextPeriod := clock.now().Add(24 * time.Hour)
			refusal := &dataCapRetryError{retryAt: nextPeriod, message: domain.ErrDataCap.Error() + ": " + tt.message}
			d := Dispatcher{Store: store, Owner: "worker", DataCap: dataCap, Now: clock.now,
				RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
					return Report{Results: []Result{ResultFor(url, refusal)}}, nil
				})}
			mustDispatch(t, &d)
			stored := mustGetJob(t, store, job.ID)
			if stored.State != tt.want || stored.ErrorKind != "data_cap" ||
				stored.State == domain.JobQueued && !stored.NotBefore.Equal(nextPeriod) {
				t.Fatalf("job = %+v, want %s", stored, tt.want)
			}
		})
	}
}

// The archiver's own refusal of a video of unknown size must be readable for
// the dispatcher, or the video is downloaded again in every period.
func TestDispatcherReadsRefusalOfUnknownSize(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
	e := newEnv()
	setInfo(e, func(info *domain.Info) { info.FilesizeApprox, info.Availability = 0, "public" })
	e.downloader.err = map[string]error{videoURL: domain.ErrNeedsSpace}
	archiver := e.archiver(t)
	archiver.Budget = budget.New(filepath.Join(t.TempDir(), "usage.json"), 1000, budget.Day, budget.WithClock(clock.now))
	d := Dispatcher{Store: store, Owner: "worker", DataCap: 1000, Now: clock.now,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }}
	mustDispatch(t, &d)
	if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobBlocked || stored.ErrorKind != "data_cap" {
		t.Fatalf("job = %+v, want it blocked by the data cap", stored)
	}
}
