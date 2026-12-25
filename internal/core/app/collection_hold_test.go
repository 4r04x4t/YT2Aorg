package app

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// choosyArchive is a queue of which archive.org refuses the videos for one collection.
type choosyArchive struct {
	*Dispatcher
	clock   *testClock
	refused string
	ran     []string // the videos that were downloaded
}

func newChoosyArchive(t *testing.T, refused string) *choosyArchive {
	t.Helper()
	q := &choosyArchive{clock: newTestClock(), refused: refused}
	q.Dispatcher = &Dispatcher{Store: openDispatchStore(t, q.clock.now), Owner: "worker", Now: q.clock.now,
		Kinds: []domain.JobKind{domain.JobVideo}, Jitter: func(time.Duration) time.Duration { return 0 },
		RunnerFactory: func(_ context.Context, job domain.Job, _ func(Event)) (ArchiveJobRunner, error) {
			return runnerOf(func(ctx context.Context, options Options) (Report, error) {
				q.ran = append(q.ran, job.URL)
				journal := domain.UploadJournal{Identifier: "item", Names: []string{"a.mp4"}, Files: []domain.SentFile{{Name: "a.mp4", At: q.clock.now()}}}
				if err := options.Proof.Save(ctx, journal); err != nil {
					return Report{}, err
				}
				if options.Collection == q.refused {
					err := fmt.Errorf("%w: %w", errCreateRefused, domain.ErrArchiveAccess)
					return Report{Results: []Result{ResultFor(job.URL, err)}}, nil
				}
				return Report{Results: []Result{{URL: job.URL, Status: StatusDone}}}, nil
			}), nil
		}}
	return q
}

func (q *choosyArchive) add(t *testing.T, name, collection, source string) domain.Job {
	t.Helper()
	q.clock.advance(time.Second)
	return mustDispatchEnqueue(t, q.Store, domain.Job{URL: "https://a.example/" + name, Kind: domain.JobVideo,
		Options: domain.JobOptions{Collection: collection, Source: source}})
}

// work dispatches until nothing is due.
func (q *choosyArchive) work(t *testing.T) {
	t.Helper()
	for range 50 {
		handled, err := q.DispatchNext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !handled {
			return
		}
		q.clock.advance(time.Second)
	}
	t.Fatal("the queue does not come to rest")
}

func (q *choosyArchive) wantRan(t *testing.T, when string, names ...string) {
	t.Helper()
	for i, name := range names {
		names[i] = "https://a.example/" + name
	}
	if !slices.Equal(q.ran, names) {
		t.Errorf("%s: downloaded %q, want %q", when, q.ran, names)
	}
	q.ran = nil
}

// A collection that the account may not use must not cost the download of every video of
// a channel. The others wait, and go on when it works or when they get another one.
func TestVideosOfARefusedCollectionWait(t *testing.T) {
	q := newChoosyArchive(t, "wrong")
	store := q.Store.(interface {
		ChangeCollection(context.Context, domain.CollectionChange) (int, error)
	})
	first, second := q.add(t, "1", "wrong", "UCa"), q.add(t, "2", "wrong", "UCa")
	q.add(t, "3", "wrong", "UCb")
	q.add(t, "4", "right", "")
	q.work(t)
	q.wantRan(t, "at first", "1", "4")
	if job := mustGetJob(t, q.Store, first.ID); job.State != domain.JobBlocked || job.ErrorKind != "archive_access" {
		t.Errorf("the refused job: %s, %s", job.State, job.ErrorKind)
	}
	if job := mustGetJob(t, q.Store, second.ID); job.State != domain.JobQueued || job.ErrorKind != "archive_access" ||
		job.Attempts != 0 || !job.NotBefore.After(q.clock.now().Add(5*time.Hour)) {
		t.Errorf("a waiting job: %+v", job)
	}

	q.clock.advance(7 * time.Hour)
	q.work(t)
	q.wantRan(t, "one tries after the pause", "2")

	// The channel gets another collection.
	if changed, err := store.ChangeCollection(t.Context(), domain.CollectionChange{From: "wrong", To: "right", Source: "UCa"}); err != nil || changed != 2 {
		t.Fatalf("changed %d, %v", changed, err)
	}
	q.work(t)
	q.wantRan(t, "with another collection", "1", "2")
	if job := mustGetJob(t, q.Store, first.ID); job.State != domain.JobDone || job.Options.Collection != "right" {
		t.Errorf("the job that was blocked: %s in %s", job.State, job.Options.Collection)
	}

	// Archive.org gives access, and somebody repeats nothing but restarts the server.
	q.refused = ""
	q.Hold = &QueueHold{}
	q.work(t)
	q.wantRan(t, "after a restart", "3")
}

// Archive.org gives access, and somebody retries the job that was refused.
func TestARetryOpensTheCollection(t *testing.T) {
	q := newChoosyArchive(t, "c")
	first := q.add(t, "1", "c", "")
	q.add(t, "2", "c", "")
	q.add(t, "3", "c", "")
	q.work(t)
	q.wantRan(t, "refused", "1")
	q.refused = ""
	q.work(t)
	q.wantRan(t, "nobody has done anything")
	if err := q.Store.Retry(t.Context(), first.ID, q.clock.now()); err != nil {
		t.Fatal(err)
	}
	q.work(t)
	q.wantRan(t, "after the retry", "1", "2", "3")
}

// One refused video among others is a problem of that video.
func TestOneRefusedVideoHoldsNoOther(t *testing.T) {
	q := newChoosyArchive(t, "")
	q.add(t, "1", "c", "")
	q.work(t)
	q.refused = "c"
	q.add(t, "2", "c", "")
	q.work(t)
	q.refused = ""
	q.add(t, "3", "c", "")
	q.work(t)
	q.wantRan(t, "all", "1", "2", "3")
}
