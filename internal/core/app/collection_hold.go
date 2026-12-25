package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// archiveAccessKind is the error kind of a job whose upload archive.org refused, and of
// one that waits because it refused the same collection for another video.
const archiveAccessKind = "archive_access"

// collectionPause is how long the videos of a refused collection wait until one of them
// tries again. That costs a whole download, and rights change slowly.
const collectionPause = 6 * time.Hour

// refuseCollection notes that archive.org took no new item in a collection. One refusal
// after a video got through may be about that very video, so only the second one in a row
// holds the others. It returns true when they wait from now on.
func (h *QueueHold) refuseCollection(collection string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.worked[collection] {
		h.worked[collection] = false
		return false
	}
	if h.refused == nil {
		h.refused = map[string]time.Time{}
	}
	h.refused[collection] = now.Add(collectionPause)
	return true
}

// enterCollection returns until when a new video for collection has to wait, or zero. After
// the pause one video may try, and the others wait for another pause.
func (h *QueueHold) enterCollection(collection string, now time.Time) time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	until, refused := h.refused[collection]
	if !refused || until.After(now) {
		return until
	}
	h.refused[collection] = now.Add(collectionPause)
	return time.Time{}
}

// openCollection notes that archive.org has taken a video in collection.
func (h *QueueHold) openCollection(collection string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.worked == nil {
		h.worked = map[string]bool{}
	}
	h.worked[collection] = true
	if _, refused := h.refused[collection]; refused {
		delete(h.refused, collection)
		h.reviewed = false
	}
}

// mayReview reports, once after the start and after every change, that the videos which
// wait for a refused collection should be looked at again.
func (h *QueueHold) mayReview() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	may := !h.reviewed
	h.reviewed = true
	return may
}

// awaitCollection puts a video back into the queue whose collection archive.org has just
// refused for another one, before anything is downloaded for nothing. A job that has begun
// its item goes on: somebody has repeated it, or the archive holds a part already.
func (d *Dispatcher) awaitCollection(ctx context.Context, job domain.Job) (waits bool, err error) {
	if job.Kind == domain.JobLive || beganUpload(job) {
		return false, nil
	}
	until := d.queueHold().enterCollection(job.Options.Collection, d.now())
	if until.IsZero() {
		return false, nil
	}
	job.ErrorKind = archiveAccessKind
	job.ErrorMessage = fmt.Sprintf("%v: another video was refused in the collection %q", domain.ErrArchiveAccess, job.Options.Collection)
	return true, ignoreLeaseLost(d.deferJob(ctx, job, until))
}

// noteCollection learns from the result of a job whether its collection takes new items.
func (d *Dispatcher) noteCollection(job domain.Job, result Result) {
	switch {
	case job.Kind == domain.JobLive:
	case errors.Is(result.Err, errCreateRefused) && !errors.Is(result.Err, domain.ErrArchiveKeys):
		if d.queueHold().refuseCollection(job.Options.Collection, d.now()) && d.Logger != nil {
			d.Logger.Error("archive.org refuses new items in this collection; its other videos wait", "job_id", job.ID,
				"collection", job.Options.Collection, "retry_every", collectionPause.String(),
				"repair", "choose another one with `yt2aorg jobs change-collection <old> <new>`, or ask archive.org for access and retry this job")
		}
	case result.Status == StatusDone:
		d.queueHold().openCollection(job.Options.Collection)
	}
}

// reviewCollections lets the videos run that wait for a refused collection, when there is
// a reason to believe that they may: the server was started, the keys are new, or a video
// got through. A collection that is still refused stops them again at once.
func (d *Dispatcher) reviewCollections(ctx context.Context) error {
	if !d.queueHold().mayReview() {
		return nil
	}
	return wakeCollectionJobs(ctx, d.Store, d.now())
}

func wakeCollectionJobs(ctx context.Context, store ports.JobStore, now time.Time) error {
	waiting, err := queuedJobs(ctx, store, func(job domain.Job) bool {
		return job.ErrorKind == archiveAccessKind && job.NotBefore.After(now)
	})
	if err != nil {
		return err
	}
	for _, job := range waiting {
		if err := store.Retry(ctx, job.ID, job.CreatedAt); err != nil && !errors.Is(err, domain.ErrJobNotFound) {
			return fmt.Errorf("wake job %s: %w", job.ID, err)
		}
	}
	return nil
}
