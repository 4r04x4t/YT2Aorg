package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// refuseOther makes the spam check hold the uploads, and returns the owner's decision.
func refuseOther(t *testing.T, store ports.JobStore) (lift func()) {
	t.Helper()
	memory := store.(interface {
		RememberRefusal(ctx context.Context, refusal domain.Refusal) error
	})
	if err := memory.RememberRefusal(t.Context(), domain.Refusal{Identifier: otherItem, Spam: true}); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := store.Retry(t.Context(), otherItem, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
}

func dispatchAll(t *testing.T, workers []*Dispatcher) {
	t.Helper()
	for _, d := range workers {
		if _, err := d.DispatchNext(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

// A job that meets a hold waits for its end without using up an attempt, also when that
// takes many runs. Then it goes on at once.
func TestAJobWaitsForTheEndOfAHold(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		kind domain.JobKind
		err  error
		want string
		// runs is how often the job may start during the hold.
		runs int
	}{
		{"video", domain.JobVideo, domain.ErrUploadsHeld, UploadsHeldKind, 1},
		{"recorded stream", domain.JobLive, domain.ErrUploadsHeld, UploadsHeldKind, 1},
		{"stream without room", domain.JobLive, fmt.Errorf("%w: %w", errHeldNoRoom, domain.ErrDiskFull), HeldNoRoomKind, 12},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/held", Kind: tt.kind})
			var lift func()
			runs := 0
			runner := runnerFactory(func(_ context.Context, url string) (Report, error) {
				runs++
				if runs > tt.runs {
					return doneReport(url), nil
				}
				if runs == 1 {
					lift = refuseOther(t, store) // it begins while the job runs
				}
				return Report{Results: []Result{ResultFor(url, tt.err)}}, nil
			})
			worker := func(kind domain.JobKind) *Dispatcher {
				return &Dispatcher{Store: store, Owner: "worker " + string(kind), MaxAttempts: 2, Now: clock.now, RunnerFactory: runner,
					Kinds: []domain.JobKind{kind}, TakesRecorded: kind == domain.JobVideo, LeavesRecorded: kind == domain.JobLive}
			}
			workers := []*Dispatcher{worker(domain.JobVideo), worker(domain.JobLive)}
			for range 2 * tt.runs {
				dispatchAll(t, workers)
				if runs == tt.runs {
					break
				}
				clock.advance(time.Minute)
			}
			stored := mustGetJob(t, store, job.ID)
			if stored.State != domain.JobQueued || stored.ErrorKind != tt.want || stored.Attempts != 0 || runs != tt.runs {
				t.Fatalf("after %d runs: job = %+v, want it queued as %s", runs, stored, tt.want)
			}

			lift()
			clock.advance(time.Minute)
			if tt.want == UploadsHeldKind && tt.kind == domain.JobLive {
				// The workers for streams stay free for streams.
				if handled, err := workers[1].DispatchNext(t.Context()); handled || err != nil {
					t.Fatalf("a worker for streams took it, %v", err)
				}
			}
			dispatchAll(t, workers)
			if stored = mustGetJob(t, store, job.ID); stored.State != domain.JobDone {
				t.Errorf("after the hold: job = %+v", stored)
			}
		})
	}
}

// A command and a job do not download what they may not send.
func TestNoVideoIsFetchedDuringAHold(t *testing.T) {
	t.Parallel()
	e, store := newEnv(), openDispatchStore(t, time.Now)
	a := e.archiver(t)
	a.Holds = store
	lift := refuseOther(t, store)
	report, err := a.Archive(t.Context(), channelURL, Options{Collection: "test_collection"})
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range report.Results {
		if result.Status != StatusBlocked || !errors.Is(result.Err, domain.ErrUploadsHeld) {
			t.Errorf("result = %s, %v", result.Status, result.Err)
		}
	}
	if len(e.archive.uploaded) != 0 || len(e.downloader.downloaded) != 0 {
		t.Errorf("uploaded %d, downloaded %d", len(e.archive.uploaded), len(e.downloader.downloaded))
	}
	lift()
	if report, err = a.Archive(t.Context(), videoURL, Options{}); err != nil || report.Results[0].Status != StatusDone {
		t.Errorf("after the hold: %+v, %v", report, err)
	}
}

// A hold that begins during the download charges nothing for the upload.
func TestAHoldThatBeginsDuringTheDownload(t *testing.T) {
	t.Parallel()
	e, budget := newEnv(), &fakeBudget{limited: true, remaining: 1 << 40}
	a := e.archiver(t)
	a.Holds, a.Budget = &laterHold{open: 1}, budget
	var paid int64
	e.archive.uploadErr = errors.New("not reached")
	report, err := a.Archive(t.Context(), videoURL, Options{})
	if err != nil || !errors.Is(report.Results[0].Err, domain.ErrUploadsHeld) {
		t.Fatalf("report = %+v, %v", report, err)
	}
	if paid = budget.recorded; paid == 0 {
		t.Error("the download is not charged")
	}
	a.Holds, budget.recorded = nil, 0
	if _, err := a.Archive(t.Context(), videoURL, Options{}); err != nil || budget.recorded <= paid {
		t.Errorf("charged %d without and %d with a hold, %v; want less", budget.recorded, paid, err)
	}
	if len(e.archive.uploaded) != 0 || len(e.downloader.downloaded) != 2 {
		t.Errorf("uploaded %d, downloaded %d", len(e.archive.uploaded), len(e.downloader.downloaded))
	}
}

// laterHold begins after so many looks.
type laterHold struct{ open int }

func (h *laterHold) UploadHold(context.Context) (domain.UploadHold, error) {
	if h.open > 0 {
		h.open--
		return domain.UploadHold{}, nil
	}
	return domain.UploadHold{Item: otherItem}, nil
}
