package app

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// However long archive.org answers look-ups with "busy", the job waits and uses
// up no attempt. Also when that begins after the upload: nothing is sent again.
func TestBusyLookUpsUseUpNoAttempt(t *testing.T) {
	t.Parallel()
	for name, afterUpload := range map[string]bool{"before the upload": false, "after the upload": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clock, f := newTestClock(), &probeIA{busy: !afterUpload}
			if afterUpload {
				f.refuse = func(w http.ResponseWriter, _ string) bool {
					f.setBusy(true)
					w.WriteHeader(http.StatusOK) // accepted, and lost
					return true
				}
			}
			e := newEnv()
			setInfo(e, func(info *domain.Info) { info.Availability = "public" })
			store := openDispatchStore(t, clock.now)
			archiver := e.archiver(t)
			archiver.Store = probeClient(t, f, iarchive.DefaultRetryPolicy())
			d := &Dispatcher{Store: store, Owner: "worker", Now: clock.now,
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }}
			id := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL}).ID

			mustDispatch(t, d)
			sent := len(f.sent())
			for range 100 {
				job := mustGetJob(t, store, id)
				if job.State != domain.JobQueued {
					break
				}
				clock.advance(job.NotBefore.Sub(clock.now()) + time.Second)
				mustDispatch(t, d)
			}

			job := mustGetJob(t, store, id)
			if job.State != domain.JobQueued || job.Attempts != 0 || len(f.sent()) != sent {
				t.Fatalf("job %s (%s: %s), %d attempts, sent %v", job.State, job.ErrorKind, job.ErrorMessage, job.Attempts, f.sent())
			}
		})
	}
}

// A look-up that gives up is tried again like any hiccup: it must neither end a
// recording nor keep it waiting for an hour.
func TestLiveBusyLookUpDoesNotEndTheRecording(t *testing.T) {
	b := newLiveBench(t)
	b.tries = 0
	b.archive.fails["present"] = []error{domain.ErrLookupBusy, domain.ErrLookupBusy, domain.ErrLookupBusy}
	b.recorder.plays(segments("one", "two"))
	b.want(b.run(Options{}), StatusDone, nil)
	b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
}

func TestBusyLookUpOfALiveStreamIsRepeatedSoon(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		kind domain.JobKind
		soon bool
	}{"live": {domain.JobLive, true}, "video": {"", false}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			d := &Dispatcher{Store: store, Owner: "worker", Now: clock.now,
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
					return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
						return Report{Results: []Result{{Status: StatusFailed, Err: domain.ErrLookupBusy}}}, nil
					}), nil
				}}
			id := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL, Kind: tt.kind}).ID
			mustDispatch(t, d)

			job := mustGetJob(t, store, id)
			wait := job.NotBefore.Sub(clock.now())
			if job.State != domain.JobQueued || job.Attempts != 0 || (wait < archiveBusyRecheck) != tt.soon {
				t.Fatalf("job %s, %d attempts, again in %s", job.State, job.Attempts, wait)
			}
		})
	}
}
