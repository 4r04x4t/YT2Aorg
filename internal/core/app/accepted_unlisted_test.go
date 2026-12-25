package app

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// What archive.org has accepted and does not list, however long, is never sent
// again by itself. Only the owner's retry does.
func TestAnAcceptedUploadIsNeverSentAgainByItself(t *testing.T) {
	t.Parallel()
	clock, f := newTestClock(), &probeIA{}
	// Accepted, and lost on the way to the listing.
	f.refuse = func(w http.ResponseWriter, _ string) bool { w.WriteHeader(http.StatusOK); return true }
	e := newEnv()
	setInfo(e, func(info *domain.Info) { info.Availability = "public" })
	store := openDispatchStore(t, clock.now)
	archiver := e.archiver(t)
	archiver.Store = probeClient(t, f, iarchive.DefaultRetryPolicy())
	d := &Dispatcher{Store: store, Owner: "worker", Now: clock.now,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }}
	id := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL}).ID

	mustDispatch(t, d)
	sent := f.sent()
	var job domain.Job
	for range 200 {
		if job = mustGetJob(t, store, id); job.State != domain.JobQueued {
			break
		}
		clock.advance(job.NotBefore.Sub(clock.now()) + time.Second)
		mustDispatch(t, d)
	}
	job = mustGetJob(t, store, id)

	if !slices.Equal(f.sent(), sent) {
		t.Fatalf("sent again: %v after %v", f.sent(), sent)
	}
	if job.State != domain.JobBlocked || job.ErrorKind != "upload_unlisted" {
		t.Fatalf("job %s (%s: %s), want blocked as upload_unlisted", job.State, job.ErrorKind, job.ErrorMessage)
	}
	if err := store.Retry(t.Context(), id, clock.now()); err != nil {
		t.Fatal(err)
	}
	f.refuse = nil
	mustDispatch(t, d)
	if job = mustGetJob(t, store, id); job.State != domain.JobDone || len(f.sent()) == len(sent) {
		t.Errorf("after the retry: job %s (%s), sent %v", job.State, job.ErrorKind, f.sent())
	}
}
