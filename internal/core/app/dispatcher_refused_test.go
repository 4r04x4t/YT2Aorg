package app

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// TestDispatcherStopsAtARefusedUpload: every further run would download the
// video again only to be refused again, so the first refusal ends the job, and
// what the archive answered stays with it.
func TestDispatcherStopsAtARefusedUpload(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		kind string
		err  error
	}{
		{ArchiveSpamKind, fmt.Errorf("upload: %w: %w: HTTP 503 SlowDown (it appears to be spam)", domain.ErrNothingUploaded, domain.ErrArchiveSpam)},
		{ArchiveSpamKind, fmt.Errorf("upload: %w: HTTP 503 SlowDown (it appears to be spam)", domain.ErrArchiveSpam)},
		{ArchiveRefusedKind, fmt.Errorf("upload: %w: %w: HTTP 503 SlowDown (some reason)", domain.ErrNothingUploaded, domain.ErrArchiveRefused)},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/refused"})
			runs := 0
			d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 5, Now: clock.now,
				RunnerFactory: runnerFactory(func(_ context.Context, url string) (Report, error) {
					runs++
					if runs > 1 {
						return doneReport(url), nil
					}
					return Report{Results: []Result{ResultFor(url, tt.err)}}, nil
				})}
			mustDispatch(t, &d)
			stored := mustGetJob(t, store, job.ID)
			if stored.State != domain.JobBlocked || stored.ErrorKind != tt.kind || !strings.Contains(stored.ErrorMessage, "HTTP 503 SlowDown (") {
				t.Fatalf("job = %+v, want it blocked as %s with the archive's answer", stored, tt.kind)
			}
			if err := store.Retry(t.Context(), job.ID, clock.now()); err != nil {
				t.Fatal(err)
			}
			mustDispatch(t, &d)
			if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobDone || runs != 2 {
				t.Errorf("job after a retry by hand = %+v in %d runs, want done in the second", stored, runs)
			}
		})
	}
}
