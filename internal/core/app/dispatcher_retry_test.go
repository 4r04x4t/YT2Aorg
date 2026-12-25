package app

import (
	"context"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// The owner looked at the item and retried by hand: the next run no longer
// treats the item as an unknown leftover and reports what the archive holds.
func TestDispatcherTrustsItemAfterRetryByHand(t *testing.T) {
	t.Parallel()

	const identifier = "youtube-aaaaaaaaaaa"
	for _, tt := range []struct {
		name      string
		hasMedia  bool
		wantState domain.JobState
		wantKind  string
	}{
		{name: "complete item", hasMedia: true, wantState: domain.JobSkipped, wantKind: "already_archived"},
		{name: "item without media", wantState: domain.JobBlocked, wantKind: "incomplete_item"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL, Identifier: identifier})
			e := newEnv()
			setInfo(e, func(info *domain.Info) { info.Availability = "public" })
			e.archive.existing[identifier] = domain.ExistingItem{Identifier: identifier, HasMedia: tt.hasMedia}
			archiver := e.archiver(t)
			d := Dispatcher{Store: store, Owner: "worker", Now: clock.now,
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }}
			mustDispatch(t, &d)
			if stored := mustGetJob(t, store, job.ID); stored.State != domain.JobBlocked ||
				stored.ErrorKind != "item_ownership_unverified" || stored.Identifier != identifier {
				t.Fatalf("job before the retry = %+v, want blocked for ownership", stored)
			}
			if err := store.Retry(t.Context(), job.ID, clock.now()); err != nil {
				t.Fatal(err)
			}
			mustDispatch(t, &d)
			stored := mustGetJob(t, store, job.ID)
			if stored.State != tt.wantState || stored.ErrorKind != tt.wantKind ||
				stored.Identifier != identifier || stored.ItemURL != itemURL(identifier) {
				t.Fatalf("job after the retry = %+v, want %s (%s) with its item", stored, tt.wantState, tt.wantKind)
			}
			if len(e.downloader.downloaded) != 0 || len(e.archive.uploaded) != 0 {
				t.Fatalf("downloads = %d, uploads = %d, want none", len(e.downloader.downloaded), len(e.archive.uploaded))
			}
		})
	}
}
