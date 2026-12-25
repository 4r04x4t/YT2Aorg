package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// crashes leases the job again and again. Every run records for some time, calls
// work and is then cut off, so that only its lease ends.
func crashes(t *testing.T, runs int, work func(store segmentKeeper, job domain.Job, now time.Time)) (ran bool, job domain.Job) {
	t.Helper()
	now := recoveryStart
	store := openDispatchStore(t, func() time.Time { return now })
	mustDispatchEnqueue(t, store, domain.Job{Kind: domain.JobLive, URL: liveURL})
	for range runs {
		leased, ok, err := store.Lease(t.Context(), "server", 2*time.Minute)
		if err != nil || !ok {
			t.Fatalf("lease: %t, %v", ok, err)
		}
		now = now.Add(8 * time.Hour)
		if err := store.Heartbeat(t.Context(), leased.ID, "server", 2*time.Minute); err != nil {
			t.Fatal(err)
		}
		work(store, leased, now)
		// A later step of the same run must not bring the old count back.
		leased.State = domain.JobDownloading
		if err := store.Update(t.Context(), leased); err != nil {
			t.Fatal(err)
		}
		now = now.Add(3 * time.Minute)
	}
	d := &Dispatcher{Store: store, Owner: "next", Now: func() time.Time { return now }, MaxAttempts: 5,
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			ran = true
			return nil, errors.New("not today")
		}}
	if _, err := d.DispatchNext(t.Context()); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{})
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs = %v, %v", jobs, err)
	}
	return ran, jobs[0]
}

type segmentKeeper interface {
	SaveLiveSegment(ctx context.Context, segment domain.LiveSegment) error
	MarkLiveSegmentUploaded(ctx context.Context, jobID string, sequence int, at time.Time) error
}

// A crash after progress is not the crash of a job that never gets anywhere.
func TestCrashesOfARecordingThatMakesProgress(t *testing.T) {
	sequence := 0
	ran, job := crashes(t, 12, func(store segmentKeeper, job domain.Job, now time.Time) {
		sequence++
		segment := domain.LiveSegment{JobID: job.ID, Sequence: sequence, Name: segmentName(sequence), StartedAt: now, EndedAt: now}
		if err := errors.Join(store.SaveLiveSegment(t.Context(), segment),
			store.MarkLiveSegmentUploaded(t.Context(), job.ID, sequence, now)); err != nil {
			t.Fatal(err)
		}
	})
	if !ran || job.State != domain.JobQueued {
		t.Errorf("ran = %t, job = %s, %s after %d attempts", ran, job.State, job.ErrorKind, job.Attempts)
	}
}

// A stream is worth more runs than a video, because what is not recorded is lost.
// Still, a recording that takes the server down every time has to end.
func TestCrashesOfARecordingWithoutProgress(t *testing.T) {
	for runs, want := range map[int]bool{5: true, 9: true, 10: false} {
		ran, job := crashes(t, runs, func(segmentKeeper, domain.Job, time.Time) {})
		if ran != want {
			t.Errorf("after %d crashes: ran = %t, job = %s, %s", runs, ran, job.State, job.ErrorKind)
		}
	}
}

// With separate streams, the first one is progress of the job.
func TestFirstOfTwoStreamsIsProgress(t *testing.T) {
	r := newRecovery(t)
	r.separateStreams()
	r.cfg.Attempts = 1
	r.site.configure(func(s *archiveSite) {
		s.onPut = func(w http.ResponseWriter, _ *http.Request, _, name string) bool {
			if strings.HasSuffix(name, ".f2.m4a") {
				http.Error(w, "<Error><Code>InternalError</Code></Error>", http.StatusInternalServerError)
				return true
			}
			return false
		}
	})
	if job := r.runOnce(); job.State != domain.JobQueued || job.Attempts != 0 {
		t.Fatalf("after the first stream: job = %s, %d attempts", job.State, job.Attempts)
	}
	// The second stream never gets through, and that has to end.
	if job := r.settle(); job.State != domain.JobFailed {
		t.Errorf("job = %s, %s", job.State, job.ErrorKind)
	}
}
