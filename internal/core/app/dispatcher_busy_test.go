package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// The upload client returns these once it gave up waiting for a busy archive.
// The second is for a first file that was refused, so no item exists.
var (
	errBusyUpload  = fmt.Errorf("upload: put video.webm: %w", domain.ErrArchiveBusy)
	errBusyRefusal = fmt.Errorf("upload: put video.webm: %w: %w", domain.ErrArchiveBusy, domain.ErrNothingUploaded)
)

func failedReport(url string, err error) Report {
	return Report{Results: []Result{{URL: url, Status: StatusFailed, Err: err}}}
}

// busyReport is a run that ends like an upload the archive did not take: with
// the status that every upload error gets.
func busyReport(err error) func(url string) (Report, error) {
	return func(url string) (Report, error) {
		return Report{Results: []Result{ResultFor(url, err)}}, nil
	}
}

func TestDispatcherWaitsWhileArchiveIsBusy(t *testing.T) {
	t.Parallel()

	const maxAttempts = 3
	for _, tt := range []struct {
		name    string
		earlier int // attempts that failed for another reason
		run     func(url string) (Report, error)
	}{
		{name: "first attempt", run: busyReport(errBusyUpload)},
		{name: "last attempt", earlier: maxAttempts - 1, run: busyReport(errBusyUpload)},
		{name: "first file refused", earlier: maxAttempts - 1, run: busyReport(errBusyRefusal)},
		{name: "runner stopped by it", earlier: maxAttempts - 1,
			run: func(string) (Report, error) { return Report{}, errBusyUpload }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/busy"})
			failJob(t, store, tt.earlier, clock.now())
			busy := true
			d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: maxAttempts, Now: clock.now,
				Jitter: func(time.Duration) time.Duration { return 0 },
				RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
					if busy {
						return tt.run(url)
					}
					return doneReport(url), nil
				})}
			for run := 1; run <= 3; run++ {
				mustDispatch(t, &d)
				stored := mustGetJob(t, store, job.ID)
				if stored.State != domain.JobQueued || stored.Attempts != tt.earlier || stored.ErrorKind != "archive_busy" ||
					!stored.NotBefore.Equal(clock.now().Add(time.Hour)) ||
					!strings.Contains(stored.ErrorMessage, domain.ErrArchiveBusy.Error()) {
					t.Fatalf("run %d: job = %+v, want it queued for an hour later with %d attempts", run, stored, tt.earlier)
				}
				clock.advance(time.Hour)
			}
			busy = false
			mustDispatch(t, &d)
			if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobDone {
				t.Fatalf("job after the archive had room again = %+v, want done", stored)
			}
		})
	}
}

func TestDispatcherStoresSafeMessageOfBusyArchive(t *testing.T) {
	t.Parallel()

	const proxy = "socks5://alice:proxy-secret@203.0.113.20:1080"
	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/busy"})
	d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 1, Now: clock.now,
		RuntimeFetch: domain.FetchOptions{Proxy: proxy},
		RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
			return failedReport(url, fmt.Errorf("upload through %s:\n%w", proxy, domain.ErrArchiveBusy)), nil
		})}
	mustDispatch(t, &d)
	stored := mustGetJob(t, store, job.ID)
	if stored.ErrorKind != "archive_busy" || strings.Contains(stored.ErrorMessage, "proxy-secret") ||
		strings.Contains(stored.ErrorMessage, "\n") || !strings.Contains(stored.ErrorMessage, domain.ErrArchiveBusy.Error()) {
		t.Fatalf("stored message = %q (%s)", stored.ErrorMessage, stored.ErrorKind)
	}
}

// The wait is never shorter than an hour; the jitter only adds to it.
func TestDispatcherSpreadsRunsAfterBusyArchive(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/busy"})
	d := Dispatcher{Store: store, Owner: "worker", Now: clock.now, BackoffBase: 40 * time.Second,
		Jitter: func(maximum time.Duration) time.Duration { return maximum },
		RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
			return failedReport(url, errBusyUpload), nil
		})}
	mustDispatch(t, &d)
	if stored := mustGetJob(t, store, job.ID); !stored.NotBefore.Equal(clock.now().Add(time.Hour + 40*time.Second)) {
		t.Fatalf("next run at %s, want an hour and the whole jitter after %s", stored.NotBefore, clock.now())
	}
}

// A live job that waits for its stream keeps that wait when a leftover segment
// could not be sent: the busy archive tells nothing about the stream.
func TestBusyArchiveDoesNotRestartTheWaitForAStream(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/upcoming", Kind: domain.JobLive})
	cause := error(&domain.StreamNotStartedError{})
	d := Dispatcher{Store: store, Owner: "worker", Now: clock.now,
		Jitter: func(time.Duration) time.Duration { return 0 },
		RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
			return failedReport(url, cause), nil
		})}
	mustDispatch(t, &d)
	waitsSince := mustGetJob(t, store, job.ID).StartedAt
	clock.advance(streamStartRecheck)
	cause = errBusyUpload
	mustDispatch(t, &d)
	stored := mustGetJob(t, store, job.ID)
	if stored.State != domain.JobQueued || stored.ErrorKind != streamNotStartedKind ||
		!stored.StartedAt.Equal(waitsSince) || !stored.NotBefore.Equal(clock.now().Add(time.Hour)) {
		t.Fatalf("job = %+v, want it to keep waiting for the stream since %s", stored, waitsSince)
	}
}

func TestBusyArchiveIsAFailedResult(t *testing.T) {
	t.Parallel()

	for _, err := range []error{errBusyUpload, errBusyRefusal, fmt.Errorf("verify upload: %w", errBusyUpload)} {
		if result := ResultFor(videoURL, err); result.Status != StatusFailed {
			t.Errorf("status of %q = %s, want failed so that the job waits", err, result.Status)
		}
	}
}

func TestDispatcherDownloadsAgainOnceTheArchiveHasRoom(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
	e := newEnv()
	setInfo(e, func(info *domain.Info) { info.Availability = "public" })
	e.archive.uploadErr = fmt.Errorf("put: %w: %w", domain.ErrArchiveBusy, domain.ErrNothingUploaded)
	archiver := e.archiver(t)
	d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 1, Now: clock.now,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }}
	for run := 1; run <= 2; run++ {
		mustDispatch(t, &d)
		stored := mustGetJob(t, store, job.ID)
		if stored.State != domain.JobQueued || stored.Attempts != 0 || stored.ErrorKind != "archive_busy" ||
			stored.NotBefore.Before(clock.now().Add(time.Hour)) {
			t.Fatalf("run %d: job = %+v, want it to wait for the archive", run, stored)
		}
		clock.advance(stored.NotBefore.Sub(clock.now()))
	}
	e.archive.uploadErr = nil
	mustDispatch(t, &d)
	if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobDone ||
		len(e.downloader.downloaded) != 3 || len(e.archive.uploaded) != 1 {
		t.Fatalf("job = %+v after %d downloads and %d uploads, want done after 3 and 1",
			stored, len(e.downloader.downloaded), len(e.archive.uploaded))
	}
}
