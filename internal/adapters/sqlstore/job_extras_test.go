package sqlstore

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// extrasStore is a job store in which jobs end at once.
type extrasStore struct {
	*Store
	t *testing.T
}

func openExtrasStore(t *testing.T, path string) extrasStore {
	t.Helper()
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return extrasStore{Store: store, t: t}
}

func (s extrasStore) get(id string) domain.Job {
	s.t.Helper()
	job, err := s.Get(s.t.Context(), id)
	if err != nil {
		s.t.Fatal(err)
	}
	return job
}

// finish adds a job and lets it end as change says.
func (s extrasStore) finish(url string, change func(*domain.Job)) domain.Job {
	s.t.Helper()
	mustEnqueue(s.t, s.Store, domain.Job{URL: url, Options: domain.JobOptions{Title: "A", Chat: domain.ChatMessages}})
	job := mustLease(s.t, s.Store, "worker")
	change(&job)
	if err := s.Complete(s.t.Context(), job); err != nil {
		s.t.Fatal(err)
	}
	return s.get(job.ID)
}

var heldExtras = domain.ExtrasReport{
	Comments: &domain.CommentsReport{Count: 500, Total: 1200, Cut: domain.CutLimit},
	Chat:     &domain.ChatReport{Lines: 7, Last: time.Minute, Length: time.Hour, Page: true, MissingPictures: 2},
}

func finishedWithExtras(job *domain.Job) {
	job.State, job.Extras, job.ExtrasNoted = domain.JobDone, heldExtras, true
}

// TestFinishedJobKeepsItsExtras checks that a job tells what was archived next to its
// video as long as it is done, also in a copy of the queue.
func TestFinishedJobKeepsItsExtras(t *testing.T) {
	t.Parallel()

	store := openExtrasStore(t, filepath.Join(t.TempDir(), "jobs.db"))
	done := store.finish("https://example.org/1", finishedWithExtras)
	if !done.ExtrasNoted || !reflect.DeepEqual(done.Extras, heldExtras) {
		t.Errorf("extras = %+v", done.Extras)
	}
	if done.Options.Title != "A" || done.Options.Chat != domain.ChatMessages {
		t.Errorf("options = %+v", done.Options)
	}

	copied := filepath.Join(t.TempDir(), "copy.db")
	if err := store.Snapshot(t.Context(), copied); err != nil {
		t.Fatal(err)
	}
	if job := openExtrasStore(t, copied).get(done.ID); !reflect.DeepEqual(job.Extras, heldExtras) {
		t.Errorf("copy = %+v", job.Extras)
	}

	if err := store.Retry(t.Context(), done.ID, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if again := store.get(done.ID); again.ExtrasNoted || again.Options.Title != "A" {
		t.Errorf("retried = %+v", again)
	}
}

// TestOnlyNotedExtrasAreKnown tells a job whose item holds nothing next to the video from
// one of which nobody knows.
func TestOnlyNotedExtrasAreKnown(t *testing.T) {
	t.Parallel()

	store := openExtrasStore(t, filepath.Join(t.TempDir(), "jobs.db"))
	none := store.finish("https://example.org/1", func(job *domain.Job) { job.State, job.ExtrasNoted = domain.JobDone, true })
	if !none.ExtrasNoted || none.Extras != (domain.ExtrasReport{}) {
		t.Errorf("done without extras = %+v", none)
	}
	// What an older version wrote, and what did not end well, says nothing.
	old := store.finish("https://example.org/2", func(job *domain.Job) { job.State = domain.JobDone })
	blocked := store.finish("https://example.org/3", func(job *domain.Job) {
		finishedWithExtras(job)
		job.State = domain.JobBlocked
	})
	if old.ExtrasNoted || blocked.ExtrasNoted {
		t.Errorf("old = %+v, blocked = %+v", old, blocked)
	}
}
