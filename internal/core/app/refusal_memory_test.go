package app

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Adding the link again, or a channel that queues it again, must not send what
// archive.org has refused. Only a retry of the owner does.
func TestARefusedItemIsNotSentAgain(t *testing.T) {
	t.Parallel()
	for name, refuse := range map[string]func(http.ResponseWriter){
		"spam":    probeSpam,
		"refused": func(w http.ResponseWriter) { probeSlowDown(w, "") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clock, f := newTestClock(), &probeIA{}
			f.refuse = func(w http.ResponseWriter, _ string) bool { refuse(w); return true }
			e := newEnv()
			setInfo(e, func(info *domain.Info) { info.Availability = "public" })
			store := openDispatchStore(t, clock.now)
			archiver := e.archiver(t)
			archiver.Store = probeClient(t, f, iarchive.RetryPolicy{MaxAttempts: 2, BusyPatience: time.Second}, iarchive.WithRefusalMemory(store))
			d := &Dispatcher{Store: store, Owner: "worker", Now: clock.now,
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }}
			first := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
			mustDispatch(t, d)
			refusedKind := mustGetJob(t, store, first.ID).ErrorKind
			sent := len(f.sent())
			f.refuse = nil

			// Cancelled and added again.
			if err := store.Cancel(t.Context(), first.ID); err != nil {
				t.Fatal(err)
			}
			second := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
			mustDispatch(t, d)
			// And a command that does not use the queue.
			if _, err := archiver.Archive(t.Context(), videoURL, Options{}); err != nil {
				t.Fatal(err)
			}

			job := mustGetJob(t, store, second.ID)
			if job.State != domain.JobBlocked || job.ErrorKind != refusedKind || len(f.sent()) != sent {
				t.Fatalf("job %s (%s, want %s), sent %v after %d", job.State, job.ErrorKind, refusedKind, f.sent(), sent)
			}
			if err := store.Retry(t.Context(), job.ID, clock.now()); err != nil {
				t.Fatal(err)
			}
			mustDispatch(t, d)
			if job = mustGetJob(t, store, second.ID); job.State != domain.JobDone || len(f.sent()) == sent {
				t.Errorf("after the retry: job %s (%s), sent %v", job.State, job.ErrorKind, f.sent())
			}
		})
	}
}
