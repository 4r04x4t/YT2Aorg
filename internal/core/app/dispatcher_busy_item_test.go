package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// halfwayArchive takes the first file of an upload and is too busy for the
// rest, so the item exists afterwards but is not complete.
type halfwayArchive struct {
	*fakeArchive
	// hasMedia is whether the archive lists the stored file as the video.
	hasMedia bool
}

func (a *halfwayArchive) Upload(_ context.Context, item domain.Item) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.existing[item.Identifier] = domain.ExistingItem{
		Identifier: item.Identifier, Files: []string{item.Files[0].Name}, HasMedia: a.hasMedia,
	}
	return fmt.Errorf("put %s: %w", item.Files[1].Name, domain.ErrArchiveBusy)
}

func requireJob(t *testing.T, step string, job domain.Job, state domain.JobState, kind string, attempts int) {
	t.Helper()
	if job.State != state || job.ErrorKind != kind || job.Attempts != attempts {
		t.Fatalf("%s: job = %s (%s) after %d attempts, want %s (%s) after %d: %+v",
			step, job.State, job.ErrorKind, job.Attempts, state, kind, attempts, job)
	}
}

// The archive became busy after it had stored part of the item. The server
// never goes on into an existing item by itself, so the job must not promise
// that it tries again by itself: the next run stops in front of the item, and
// the owner's retries lead to what the archive holds.
func TestBusyArchiveAfterPartOfTheItemNeedsTheOwner(t *testing.T) {
	t.Parallel()

	const identifier = "youtube-aaaaaaaaaaa"
	for _, tt := range []struct {
		name     string
		hasMedia bool
		// afterLook is the outcome of the retry after the owner looked at the item.
		afterLook domain.JobState
		lookKind  string
	}{
		{name: "the video was stored", hasMedia: true, afterLook: domain.JobSkipped, lookKind: "already_archived"},
		{name: "the video is missing", afterLook: domain.JobBlocked, lookKind: "incomplete_item"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL})
			e := newEnv()
			setInfo(e, func(info *domain.Info) { info.Availability = "public" })
			archiver := e.archiver(t)
			archiver.Store = &halfwayArchive{fakeArchive: e.archive, hasMedia: tt.hasMedia}
			d := Dispatcher{Store: store, Owner: "worker", Now: clock.now,
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }}

			mustDispatch(t, &d)
			stored := mustGetJob(t, store, job.ID)
			requireJob(t, "busy run", stored, domain.JobQueued, ArchiveBusyPartialKind, 0)
			if stored.Identifier != identifier || stored.NotBefore.Before(clock.now().Add(time.Hour)) {
				t.Fatalf("job = %+v, want it to name item %s and to wait an hour", stored, identifier)
			}

			clock.advance(stored.NotBefore.Sub(clock.now()))
			mustDispatch(t, &d)
			requireJob(t, "next run", mustGetJob(t, store, job.ID), domain.JobBlocked, "item_ownership_unverified", 1)

			retryByHand(t, store, job.ID, clock.now())
			mustDispatch(t, &d)
			requireJob(t, "after the owner looked", mustGetJob(t, store, job.ID), tt.afterLook, tt.lookKind, 1)

			if !tt.hasMedia {
				// The administrator completes the item; one more retry is enough.
				e.archive.existing[identifier] = domain.ExistingItem{Identifier: identifier, HasMedia: true}
				retryByHand(t, store, job.ID, clock.now())
				mustDispatch(t, &d)
				requireJob(t, "after the item was completed", mustGetJob(t, store, job.ID),
					domain.JobSkipped, "already_archived", 1)
			}
			if len(e.downloader.downloaded) != 1 || len(e.archive.uploaded) != 0 {
				t.Fatalf("downloads = %d, uploads = %d, want only the download of the busy run",
					len(e.downloader.downloaded), len(e.archive.uploaded))
			}
		})
	}
}

func retryByHand(t *testing.T, store ports.JobStore, id string, at time.Time) {
	t.Helper()
	if err := store.Retry(t.Context(), id, at); err != nil {
		t.Fatal(err)
	}
}

// reachedRunner reports the steps of a run up to the given one and then ends
// with err, like an archiver that the archive stopped there.
func reachedRunner(steps []EventKind, err error) JobRunnerFactory {
	return func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
		return dispatchRunnerFunc(func(_ context.Context, urls []string, options Options) (Report, error) {
			for _, step := range steps {
				options.OnEvent(Event{Kind: step, URL: urls[0], Identifier: "youtube-x"})
			}
			return failedReport(urls[0], err), nil
		}), nil
	}
}

// Only a job whose upload had begun can have left a part of its item behind. A
// live job recorded on while it waited, and its next run may stop in front of
// those files, so it never promises to go on by itself.
func TestKindOfJobThatWaitsForTheArchive(t *testing.T) {
	t.Parallel()

	download := []EventKind{EventChecking, EventDownloading}
	upload := []EventKind{EventChecking, EventDownloading, EventUploading}
	verify := []EventKind{EventChecking, EventDownloading, EventUploading, EventVerifying}
	for _, tt := range []struct {
		name  string
		kind  domain.JobKind
		steps []EventKind
		err   error
		want  string
	}{
		{name: "a later file was refused", steps: upload, err: errBusyUpload, want: ArchiveBusyPartialKind},
		{name: "the check after the upload was refused", steps: verify, err: errBusyUpload, want: ArchiveBusyPartialKind},
		{name: "the first file was refused", steps: upload, err: errBusyRefusal, want: ArchiveBusyKind},
		{name: "nothing was sent yet", steps: download, err: errBusyUpload, want: ArchiveBusyKind},
		{name: "live job", kind: domain.JobLive, steps: upload, err: errBusyUpload, want: ArchiveBusyPartialKind},
		{name: "live job without an item", kind: domain.JobLive, steps: upload, err: errBusyRefusal, want: ArchiveBusyPartialKind},
		{name: "live job that sent nothing yet", kind: domain.JobLive, steps: download, err: errBusyUpload, want: ArchiveBusyKind},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			store := openDispatchStore(t, clock.now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: "https://example.test/busy", Kind: tt.kind})
			d := Dispatcher{Store: store, Owner: "worker", MaxAttempts: 1, Now: clock.now,
				RunnerFactory: reachedRunner(tt.steps, tt.err)}
			mustDispatch(t, &d)
			requireJob(t, "busy run", mustGetJob(t, store, job.ID), domain.JobQueued, tt.want, 0)
		})
	}
}
