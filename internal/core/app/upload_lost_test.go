package app

import (
	"context"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// A video that the archive had accepted, does not hold, and that its site has deleted
// meanwhile is lost. "The video is unavailable" would hide that it had been there.
func TestALostUploadIsNamed(t *testing.T) {
	for _, accepted := range []bool{true, false} {
		clock, e := newTestClock(), newEnv()
		store := openDispatchStore(t, clock.now)
		e.resolver.probeErr = map[string]error{videoURL: domain.ErrUnavailable}
		job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL, Options: domain.JobOptions{Upload: &domain.UploadJournal{
			Identifier: "youtube-aaaaaaaaaaa", Names: []string{"aaaaaaaaaaa.mp4"},
			Files: []domain.SentFile{{Name: "aaaaaaaaaaa.mp4", At: clock.now().Add(-listingGrace - time.Hour), Accepted: accepted}},
		}}})
		d := &Dispatcher{Store: store, Owner: "worker", Now: clock.now, MaxAttempts: 1,
			RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return e.archiver(t), nil }}
		mustDispatch(t, d)
		if accepted {
			// The job stops first: only the user may have the file sent again.
			if got := mustGetJob(t, store, job.ID); got.ErrorKind != UploadUnlistedKind {
				t.Fatalf("%s, %s; want upload_unlisted", got.State, got.ErrorKind)
			}
			if err := store.Retry(t.Context(), job.ID, clock.now()); err != nil {
				t.Fatal(err)
			}
			mustDispatch(t, d)
		}
		want := "unavailable"
		if accepted {
			want = "upload_lost"
		}
		if got := mustGetJob(t, store, job.ID); got.State != domain.JobFailed || got.ErrorKind != want {
			t.Errorf("accepted %v: %s, %s (%s); want %s", accepted, got.State, got.ErrorKind, got.ErrorMessage, want)
		}
	}
}
