package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// A stream that is over, or that another job archives as a video, ends its job
// at once: repeating it cannot help, and nothing went wrong.
func TestStreamsWithNothingToRecordAreSkipped(t *testing.T) {
	t.Parallel()

	for kind, cause := range map[string]error{"not_live": domain.ErrNotLive, "live_handed_over": ErrLiveHandedOver} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			err := fmt.Errorf("record: %w", cause)
			if result := ResultFor("https://www.twitch.tv/examplestreamer?stream=1", err); result.Status != StatusSkipped {
				t.Errorf("status = %s, want skipped", result.Status)
			}
			store := openDispatchStore(t, time.Now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://www.twitch.tv/examplestreamer?stream=1", Kind: domain.JobLive})
			d := Dispatcher{Store: store, Owner: "worker", RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
				return Report{Results: []Result{ResultFor(url, err)}}, nil
			})}
			mustDispatch(t, &d)
			if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobSkipped || stored.ErrorKind != kind || stored.Attempts != 1 {
				t.Errorf("job = %s, %s after %d attempts; want skipped as %s", stored.State, stored.ErrorKind, stored.Attempts, kind)
			}
		})
	}
}

// A stream that the site keeps as a video has not failed: its job waits for the end.
func TestJobWaitsForAStreamThatTheSiteKeeps(t *testing.T) {
	t.Parallel()

	clock := newTestClock()
	store := openDispatchStore(t, clock.now)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://www.twitch.tv/videos/1"})
	outcome := error(ErrLiveKept)
	d := Dispatcher{Store: store, Owner: "worker", Now: clock.now, RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
		if outcome == nil {
			return Report{Results: []Result{{URL: url, Status: StatusDone}}}, nil
		}
		return Report{Results: []Result{ResultFor(url, outcome)}}, nil
	})}
	if !errors.Is(outcome, ErrLiveNotFinished) {
		t.Fatal("the resolver's answer no longer means that the stream still runs")
	}
	for range 2 * 71 { // as long as the longest stream and the wait for its video
		mustDispatch(t, &d)
		if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobQueued || stored.ErrorKind != "live_not_finished" {
			t.Fatalf("job = %s, %s; want it to wait", stored.State, stored.ErrorKind)
		}
		clock.advance(30 * time.Minute)
	}
	outcome = nil
	mustDispatch(t, &d)
	if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobDone {
		t.Errorf("job = %s, want done after the end", stored.State)
	}
}
