package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// sweptQueue is a queue of many videos whose site is paused.
type sweptQueue struct {
	*Dispatcher
	t       *testing.T
	e       *env
	archive *indexArchive
	clock   *testClock
	leases  int
}

func newSweptQueue(t *testing.T, videos int, archived ...int) *sweptQueue {
	t.Helper()
	e, archive := indexEnv(videos)
	for _, n := range archived {
		archive.hold(videoID(n))
	}
	q := &sweptQueue{t: t, e: e, archive: archive, clock: newTestClock()}
	store := openDispatchStore(t, q.clock.now)
	for n := range videos {
		mustDispatchEnqueue(t, store, domain.Job{URL: watch(videoID(n))})
	}
	q.Dispatcher = &Dispatcher{Store: store, Owner: "worker", Now: q.clock.now, Kinds: []domain.JobKind{domain.JobVideo},
		Sweep: &PauseSweep{Archived: ArchivedVideos{Archive: archive, Items: e.items}},
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			q.leases++
			return e.indexed(t, archive), nil
		}}
	q.pause(time.Hour)
	return q
}

func (q *sweptQueue) pause(length time.Duration) {
	q.t.Helper()
	q.pauseSite(q.t.Context(), watch(videoID(0)), q.clock.now().Add(length))
}

// rest dispatches until nothing is runnable and returns the number of jobs per state.
func (q *sweptQueue) rest() map[domain.JobState]int {
	q.t.Helper()
	for range 50 {
		handled, err := q.DispatchNext(q.t.Context())
		if err != nil {
			q.t.Fatal(err)
		}
		if !handled {
			states := map[domain.JobState]int{}
			for _, job := range storedJobs(q.t, q.Store) {
				states[job.State]++
				if job.State == domain.JobQueued && (job.ErrorKind != "bot_check" || job.Attempts != 0) {
					q.t.Errorf("waiting job = %+v", job)
				}
			}
			return states
		}
	}
	q.t.Fatal("the queue does not come to rest: every job is taken once")
	return nil
}

// A pause must not turn into thousands of requests to archive.org, where the server
// has to upload later.
func TestPausedQueueAsksTheArchiveOnce(t *testing.T) {
	q := newSweptQueue(t, 150, 3, 140)
	if states := q.rest(); states[domain.JobSkipped] != 2 || states[domain.JobQueued] != 148 {
		t.Fatalf("states = %v", states)
	}
	if len(q.archive.searches) != 1 || len(q.archive.finds) > 4 {
		t.Errorf("%d searches, %d single looks", len(q.archive.searches), len(q.archive.finds))
	}
	if q.e.contacts() != 0 {
		t.Errorf("the paused site got %d requests", q.e.contacts())
	}
	searches, finds := len(q.archive.searches), len(q.archive.finds)
	q.clock.advance(time.Hour + time.Second)
	q.pause(2 * time.Hour)
	if states := q.rest(); states[domain.JobQueued] != 148 {
		t.Fatalf("after the second pause: %v", states)
	}
	if len(q.archive.searches) != searches || len(q.archive.finds) != finds {
		t.Errorf("the second pause asked again: %d searches, %d looks", len(q.archive.searches)-searches, len(q.archive.finds)-finds)
	}
	// A new video is looked for, the others are asked about again after a day.
	mustDispatchEnqueue(t, q.Store, domain.Job{URL: videoURL})
	q.rest()
	if len(q.archive.finds) != finds+1 {
		t.Errorf("%d looks for one new video", len(q.archive.finds)-finds)
	}
	q.clock.advance(25 * time.Hour)
	q.pause(time.Hour)
	q.rest()
	if len(q.archive.searches) != searches+1 {
		t.Errorf("%d searches a day later", len(q.archive.searches)-searches)
	}
}

// Without an answer from archive.org the jobs wait all the same. Each looks again
// when its turn comes.
func TestPausedQueueWithoutAnAnswer(t *testing.T) {
	q := newSweptQueue(t, 20, 3)
	q.archive.searchErr = errors.New("HTTP 503")
	if states := q.rest(); states[domain.JobQueued] != 20 {
		t.Errorf("states = %v", states)
	}
}

// What a job has already sent does not depend on the paused site.
func TestPausedQueueLetsAnUploadFinish(t *testing.T) {
	q := newSweptQueue(t, 5)
	job, _, err := q.Store.Lease(t.Context(), "earlier", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	job.Options.Upload = &domain.UploadJournal{Identifier: fmt.Sprintf("youtube-%s", videoID(0))}
	if err := q.Store.Defer(t.Context(), job, q.clock.now()); err != nil {
		t.Fatal(err)
	}
	q.rest()
	if q.leases == 0 {
		t.Error("the job with an upload was not looked at")
	}
}
