package app

import (
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// twoQueues are the queue of a new session and the copy of the one before.
type twoQueues struct {
	t          *testing.T
	own, other *fillHarness
}

func newTwoQueues(t *testing.T) *twoQueues {
	return &twoQueues{t: t, own: newFillHarness(t), other: newFillHarness(t)}
}

func (q *twoQueues) takeOver(want int) {
	q.t.Helper()
	uploads, err := TakeOver(q.t.Context(), q.own.store.(*sqlstore.Store), q.other.store.(*sqlstore.Store))
	if err != nil || uploads != want {
		q.t.Fatalf("TakeOver() = %d, %v; want %d", uploads, err, want)
	}
}

// job returns the only unfinished job for url in the own queue.
func (q *twoQueues) job(url string) domain.Job {
	q.t.Helper()
	jobs, err := unfinishedJobs(q.t.Context(), q.own.store)
	if err != nil {
		q.t.Fatal(err)
	}
	var found []domain.Job
	for _, job := range jobs {
		if job.URL == url && job.State != domain.JobCancelled {
			found = append(found, job)
		}
	}
	if len(found) != 1 {
		q.t.Fatalf("jobs for %s: %+v, want one", url, found)
	}
	return found[0]
}

func journal(files ...string) domain.JobOptions {
	sent := domain.UploadJournal{Identifier: "youtube-aaaaaaaaaaa"}
	for _, name := range files {
		sent = sent.Announce(domain.SentFile{Name: name, Size: 1, MD5: "x"}).Accept()
	}
	return domain.JobOptions{Collection: "before", Upload: &sent}
}

// The user began again without the list, was told that an upload had been cut
// off, and fetches the list only now. The proof whose item it is must replace the
// job that has none.
func TestTakeOverBringsTheProof(t *testing.T) {
	t.Parallel()
	q := newTwoQueues(t)
	q.other.add(domain.Job{URL: videoURL, Options: journal("a.info.json")}, domain.JobQueued)
	if _, ok, err := q.other.store.Lease(t.Context(), "vanished", 2*time.Minute); !ok || err != nil {
		t.Fatal(ok, err)
	}
	q.other.add(domain.Job{URL: "https://videos.example/waits"}, domain.JobQueued)
	blocked := q.own.add(domain.Job{URL: videoURL, Options: domain.JobOptions{Collection: "now", Upload: &domain.UploadJournal{}}}, domain.JobBlocked)
	mine := q.own.add(domain.Job{URL: video2URL}, domain.JobQueued)

	q.takeOver(1)
	job := q.job(videoURL)
	if job.Options.Upload == nil || !job.Options.Upload.Mentions("a.info.json") || job.State != domain.JobQueued ||
		job.LeaseOwner != "" || job.Attempts != 0 || job.ID == blocked.ID {
		t.Errorf("job = %+v, want the one with the proof, ready to run", job)
	}
	if got := q.own.get(blocked.ID); got.State != domain.JobCancelled {
		t.Errorf("the job without proof is %s", got.State)
	}
	if got := q.own.get(mine.ID); got.State != domain.JobQueued {
		t.Errorf("a job of the new list is %s", got.State)
	}
	// The other list is what the user has replaced.
	jobs, err := q.own.store.List(t.Context(), domain.JobFilter{Query: "waits"}, domain.JobPage{})
	if err != nil || len(jobs) != 0 {
		t.Errorf("jobs = %+v, %v", jobs, err)
	}
	q.takeOver(1) // a second time changes nothing
	if again := q.job(videoURL); again.ID != job.ID {
		t.Errorf("job = %+v after the second time", again)
	}
}

func TestTakeOverKeepsWhatTheOwnQueueKnowsBetter(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		job   domain.Job
		state domain.JobState
	}{
		"the video is archived":      {domain.Job{URL: videoURL}, domain.JobDone},
		"it was archived before":     {domain.Job{URL: videoURL}, domain.JobSkipped},
		"an upload of its own":       {domain.Job{URL: videoURL, Options: journal("a.mp4")}, domain.JobQueued},
		"the user said it is theirs": {domain.Job{URL: videoURL, Options: domain.JobOptions{OwnItem: "youtube-aaaaaaaaaaa"}}, domain.JobFailed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := newTwoQueues(t)
			q.other.add(domain.Job{URL: videoURL, Options: journal("a.info.json")}, domain.JobQueued)
			known := q.own.add(tt.job, tt.state)
			q.takeOver(0)
			if got := q.own.get(known.ID); got.State != tt.state {
				t.Errorf("the own job is %s, want %s", got.State, tt.state)
			}
		})
	}
	// A job that failed or was dropped before it sent anything knows nothing.
	for _, state := range []domain.JobState{domain.JobFailed, domain.JobCancelled} {
		q := newTwoQueues(t)
		q.other.add(domain.Job{URL: videoURL, Options: journal("a.info.json")}, domain.JobQueued)
		q.own.add(domain.Job{URL: videoURL}, state)
		q.takeOver(1)
	}
}

// Two sessions had the same list, one after the other. The later one is right.
func TestTakeOverRefreshesSharedJobs(t *testing.T) {
	t.Parallel()
	q := newTwoQueues(t)
	finished := q.own.add(domain.Job{URL: videoURL, Options: journal("a.info.json")}, domain.JobQueued)
	stale := q.own.add(domain.Job{URL: video2URL, Options: journal("b.info.json", "b.mp4")}, domain.JobQueued)
	other := q.other.store.(*sqlstore.Store)
	later := finished
	later.State, later.UpdatedAt = domain.JobDone, finished.UpdatedAt.Add(time.Hour)
	earlier := stale
	earlier.Options, earlier.UpdatedAt = journal("b.info.json"), stale.UpdatedAt.Add(-time.Hour)
	for _, job := range []domain.Job{later, earlier} {
		if err := other.Import(t.Context(), job); err != nil {
			t.Fatal(err)
		}
	}
	q.takeOver(1)
	if got := q.own.get(finished.ID); got.State != domain.JobDone {
		t.Errorf("a video that the other session archived is %s", got.State)
	}
	if got := q.own.get(stale.ID); !got.Options.Upload.Mentions("b.mp4") {
		t.Errorf("an older record replaced the newer one: %+v", got.Options.Upload)
	}
}

func TestTakeOverKeepsThePauses(t *testing.T) {
	t.Parallel()
	q := newTwoQueues(t)
	own, other := q.own.store.(*sqlstore.Store), q.other.store.(*sqlstore.Store)
	later := time.Date(2026, time.December, 24, 9, 0, 0, 0, time.UTC)
	for _, err := range []error{
		other.PauseSite(t.Context(), "youtube.com", later), other.PauseSite(t.Context(), "b.example", later.Add(-time.Hour)),
		own.PauseSite(t.Context(), "b.example", later),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	q.takeOver(0)
	for _, site := range []string{"youtube.com", "b.example"} {
		if until, ok, err := own.PausedUntil(t.Context(), site); err != nil || !ok || !until.Equal(later) {
			t.Errorf("%s is left alone until %s, %v; want the later time", site, until, err)
		}
	}
}

func TestTakeOverReportsABrokenQueue(t *testing.T) {
	t.Parallel()
	q := newTwoQueues(t)
	other := q.other.store.(*sqlstore.Store)
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := TakeOver(t.Context(), q.own.store.(*sqlstore.Store), other); err == nil {
		t.Error("no error")
	}
}
