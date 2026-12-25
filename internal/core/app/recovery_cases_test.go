package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// cutOff kills the server during the upload of the file with this suffix:
// before the archive has it, or when only the answer is missing.
func (r *recovery) cutOff(suffix string, arrived bool) {
	r.t.Helper()
	ctx, stop := context.WithCancel(r.t.Context())
	defer stop()
	r.site.configure(func(s *archiveSite) {
		s.onPut = func(_ http.ResponseWriter, _ *http.Request, _, name string) bool {
			if !arrived && strings.HasSuffix(name, suffix) {
				stop()
				panic(http.ErrAbortHandler) // no answer at all
			}
			return false
		}
		s.afterPut = func(_, name string) {
			if arrived && strings.HasSuffix(name, suffix) {
				stop()
			}
		}
	})
	w := r.worker()
	if _, err := w.DispatchNext(ctx); err != nil {
		r.t.Fatal(err)
	}
	if err := w.store.Close(); err != nil {
		r.t.Fatal(err)
	}
	r.site.configure(func(s *archiveSite) { s.onPut, s.afterPut = nil, nil })
	if job := r.stored(); job.State != domain.JobQueued || job.Attempts != 0 {
		r.t.Fatalf("after the stop: %+v", job)
	}
}

func requireKind(t *testing.T, job domain.Job, state domain.JobState, kind string) {
	t.Helper()
	if job.State != state || job.ErrorKind != kind {
		t.Fatalf("job = %s %q %q, want %s %q", job.State, job.ErrorKind, job.ErrorMessage, state, kind)
	}
}

// TestStoppedServerFinishesTheUpload stops the server in the regular way at
// every step instead of killing it.
func TestStoppedServerFinishesTheUpload(t *testing.T) {
	t.Parallel()
	asked := 0
	for at := int64(1); ; at++ {
		r := newRecovery(t)
		r.cfg.KillAt = at
		ctx, stop := context.WithCancel(t.Context())
		w, err := newWorker(r.cfg, stop)
		if err != nil {
			t.Fatal(err)
		}
		_, err = w.DispatchNext(ctx)
		steps := w.steps.count.Load()
		stop()
		if err := errors.Join(err, w.store.Close()); err != nil {
			t.Fatalf("step %d: %v", at, err)
		}
		if steps < at {
			if at < 20 {
				t.Fatalf("only %d steps", steps)
			}
			if asked > 0 {
				t.Errorf("the owner was asked at %d steps, but a regular stop knows what it sent", asked)
			}
			return
		}
		r.cfg.KillAt = 0
		r.cfg.Media, r.cfg.Image = ".mp4", ".jpg"
		if r.requireFinished() {
			asked++
		}
	}
}

func TestSeparateStreamsAreFinished(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{".info.json", ".description", ".webp", ".f1.webm", ".f2.m4a"} {
		for _, arrived := range []bool{false, true} {
			r := newRecovery(t)
			r.separateStreams()
			r.cutOff(suffix, arrived)
			r.requireArchived(r.settle())
		}
	}
}

// separateStreams makes this a job with `streams: separate`.
func (r *recovery) separateStreams() {
	r.t.Helper()
	r.cfg.Separate = true
	r.editOptions(`json_set(options, '$.fetch.streams', 'separate')`)
}

// editOptions changes the stored options as another program would.
func (r *recovery) editOptions(expression string) {
	r.t.Helper()
	r.editJobs(`options = ` + expression)
}

// editJobs changes columns of the only job in the database.
func (r *recovery) editJobs(assignments string) {
	r.t.Helper()
	db, err := sql.Open("sqlite", r.cfg.DB)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(r.t.Context(), `UPDATE jobs SET `+assignments); err != nil { // #nosec G202 -- constant test SQL
		r.t.Fatal(err)
	}
}

// One of two streams is there under a name that the new download does not
// have. Adding the new ones would leave three media files.
func TestOtherSeparateStreamsNeedTheUser(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.separateStreams()
	r.cutOff(".f2.m4a", false)
	before := r.site.files()
	r.cfg.Media = ".mp4"
	job := r.settle()
	requireKind(t, job, domain.JobBlocked, "other_streams")
	if after := r.site.files(); !maps.Equal(before, after) {
		t.Fatalf("item changed: %v", slices.Sorted(maps.Keys(after)))
	}
	r.site.remove(recoveryVideo + ".f1.webm")
	r.retry(job)
	r.requireArchived(r.settle())
}

// retry does what `yt2aorg jobs retry` and the bot's Retry button do.
// release is the user's retry of a job that stopped for a file which the
// archive accepted and never listed. Nothing was sent again before.
func (r *recovery) release(job domain.Job) {
	r.t.Helper()
	requireKind(r.t, job, domain.JobBlocked, UploadUnlistedKind)
	if sent := r.site.uploads(); len(slices.Compact(slices.Sorted(slices.Values(sent)))) != len(sent) {
		r.t.Fatalf("sent again by itself: %v", sent)
	}
	r.retry(job)
}

func (r *recovery) retry(job domain.Job) {
	r.t.Helper()
	store := r.openStore()
	defer func() { _ = store.Close() }()
	if err := store.Retry(r.t.Context(), job.ID, r.cfg.Clock); err != nil {
		r.t.Fatal(err)
	}
}

// An interrupted upload that was complete needs neither the video nor its site.
func TestCompleteUploadIsNotDownloadedAgain(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.cutOff(".webm", true)
	r.requireArchived(r.settle())
	if r.requests != 0 || len(r.site.uploads()) != 4 {
		t.Fatalf("requests = %d, uploads = %v", r.requests, r.site.uploads())
	}
}

// The look right before the upload concerns one item. A search could fail then,
// and the download would be lost.
func TestSearchComesOnlyBeforeTheDownload(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.requireArchived(r.runOnce())
	r.site.configure(func(s *archiveSite) {
		if s.searches != 1 {
			t.Errorf("searches = %d, want 1", s.searches)
		}
	})
}

func TestVerifyTimeoutWaitsWithoutUsingAttempts(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.site.configure(func(s *archiveSite) { s.lag = 5 * time.Hour })
	job := r.runOnce()
	runs := 0
	for job.State == domain.JobQueued {
		requireKind(t, job, domain.JobQueued, "upload_pending")
		if job.Attempts != 0 {
			t.Fatalf("attempts = %d", job.Attempts)
		}
		r.wait(job)
		asked := r.requests
		job = r.runOnce()
		if r.requests != asked {
			t.Fatal("the video's site was asked although only the archive can answer")
		}
		runs++
	}
	r.requireArchived(job)
	if r.downloads != 1 || len(r.site.uploads()) != 4 || runs > 30 {
		t.Fatalf("downloads = %d, uploads = %v, runs = %d", r.downloads, r.site.uploads(), runs)
	}
}

// The archive confirmed the video but takes hours to list it. Sending it again
// would cost another download.
func TestConfirmedVideoIsAwaited(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.site.configure(func(s *archiveSite) { s.mediaLag = 3 * time.Hour })
	requireKind(t, r.runOnce(), domain.JobQueued, "upload_pending")
	r.requireArchived(r.settle())
	if r.downloads != 1 || len(r.site.uploads()) != 4 {
		t.Fatalf("downloads = %d, uploads = %v", r.downloads, r.site.uploads())
	}
}

// Files the archive accepted but never lists are sent again only when the user
// asks for it. The job stops for them after a day.
func TestLostFilesAreSentAgainOnlyByHand(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.cutOff(".webm", true)
	r.site.remove(recoveryVideo + ".webp")
	started := r.cfg.Clock
	r.release(r.settle())
	if waited := r.cfg.Clock.Sub(started); waited < listingGrace || waited > listingGrace+time.Hour {
		t.Fatalf("waited %s", waited)
	}
	r.requireArchived(r.settle())
	if last := r.site.uploads()[4:]; !slices.Equal(last, []string{recoveryItem + "/" + recoveryVideo + ".webp"}) {
		t.Fatalf("sent again: %v", last)
	}
}

func TestMissingChecksumsEndInTheSafeBlock(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.site.configure(func(s *archiveSite) { s.sumLag = 1000 * time.Hour })
	r.cutOff(".webm", false)
	before := r.site.uploads()
	requireKind(t, r.settle(), domain.JobBlocked, "item_ownership_unverified")
	if !slices.Equal(before, r.site.uploads()) || r.downloads != 0 {
		t.Fatalf("uploads = %v, downloads = %d", r.site.uploads(), r.downloads)
	}
}

// A worker that lost its job must not send another file, and the worker that
// took the job over finishes the item.
func TestStolenLeaseStopsTheOldWorker(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{".info.json", ".webp", ".webm"} {
		t.Run(suffix, func(t *testing.T) {
			t.Parallel()
			r := newRecovery(t)
			reached, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release() // a failed test must not leave the request hanging
			r.site.configure(func(s *archiveSite) {
				s.afterPut = func(_, name string) {
					if strings.HasSuffix(name, suffix) {
						s.configure(func(s *archiveSite) { s.afterPut = nil })
						close(reached)
						<-resume
					}
				}
			})
			old := r.worker()
			ended := make(chan error, 1)
			go func() {
				_, err := old.DispatchNext(context.Background())
				ended <- err
			}()
			<-reached
			// The old server hangs until its lease is over.
			r.wait(r.stored())
			r.requireArchived(r.settle())
			uploads := r.site.uploads()
			release()
			if err := <-ended; err != nil {
				t.Fatal(err)
			}
			if after := r.site.uploads(); !slices.Equal(uploads, after) {
				t.Fatalf("the old worker went on: %v", after[len(uploads):])
			}
			r.requireArchived(r.stored())
		})
	}
}

func TestTwoWorkersShareTheQueue(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.cutOff(".webp", true)
	r.wait(r.stored())
	r.site.setClock(r.cfg.Clock)
	workers := []*worker{r.worker(), r.worker(), r.worker()}
	results := make(chan bool, len(workers))
	for _, w := range workers {
		go func() {
			handled, err := w.DispatchNext(context.Background())
			if err != nil {
				t.Error(err)
			}
			results <- handled
		}()
	}
	handled := 0
	for range workers {
		if <-results {
			handled++
		}
	}
	if handled != 1 {
		t.Fatalf("%d workers ran the job", handled)
	}
	r.requireArchived(r.stored())
}

// Without a stored journal entry no file is sent.
func TestNoUploadWithoutJournal(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	w := r.worker()
	w.source.onDownload = func() {
		// The job is cancelled and removed from this worker during the download.
		store := r.openStore()
		defer func() { _ = store.Close() }()
		if err := store.Cancel(t.Context(), r.job.ID); err != nil {
			t.Error(err)
		}
	}
	if _, err := w.DispatchNext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(r.site.uploads()) != 0 {
		t.Fatalf("uploads = %v", r.site.uploads())
	}
}

// Version 0.1 does not know the journal and drops it when it writes the job.
// The job then ends in the safe block, and the user can still finish it.
func TestJobWithoutJournalNeedsTheUser(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{".description", ".webm"} {
		r := newRecovery(t)
		r.cutOff(suffix, suffix == ".webm")
		if journal := r.stored().Options.Upload; journal == nil || journal.Identifier != recoveryItem {
			t.Fatalf("journal = %+v", journal)
		}
		if suffix == ".webm" {
			// An older version sent the thumbnail last, so it is missing.
			r.site.remove(recoveryVideo + ".webp")
		}
		r.editOptions(`json_remove(options, '$.upload')`)
		uploads := r.site.uploads()
		job := r.settle()
		requireKind(t, job, domain.JobBlocked, "item_ownership_unverified")
		if suffix == ".webm" {
			r.claim(job)
			r.requireArchived(r.settle())
			continue
		}
		// A retry by hand only looks at the item again, and the job can still
		// be told that it is the user's own.
		r.retry(job)
		job = r.settle()
		requireKind(t, job, domain.JobBlocked, "incomplete_item")
		if !slices.Equal(uploads, r.site.uploads()) {
			t.Fatalf("item was touched: %v", r.site.uploads())
		}
		r.claim(job)
		// The confirmation outlives further interruptions. The job records what
		// it sends to the claimed item too, so that it knows what to wait for.
		r.cutOff(".webm", false)
		options := r.stored().Options
		if options.OwnItem != recoveryItem || options.Upload == nil || !options.Upload.Mentions(recoveryVideo+".webm") {
			t.Fatalf("options = %+v", options)
		}
		r.requireArchived(r.settle())
	}
}

// A refusal of the last file blocks the job; after `jobs retry` it goes on.
func TestRetryContinuesAfterARefusedFile(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.site.configure(func(s *archiveSite) {
		s.onPut = func(w http.ResponseWriter, _ *http.Request, _, name string) bool {
			if !strings.HasSuffix(name, ".webm") {
				return false
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `<Error><Code>AccessDenied</Code></Error>`)
			return true
		}
	})
	job := r.runOnce()
	if job.State != domain.JobBlocked {
		t.Fatalf("job = %+v", job)
	}
	r.site.configure(func(s *archiveSite) { s.onPut = nil })
	r.retry(job)
	r.requireArchived(r.settle())
}

// An item with more files than the journal holds is uploaded, but not continued
// after an interruption; one that fits is.
func TestLargeJournal(t *testing.T) {
	t.Parallel()
	for _, subtitles := range []int{200, 600} {
		t.Run(fmt.Sprint(subtitles), func(t *testing.T) {
			t.Parallel()
			r := newRecovery(t)
			r.cfg.Subtitles = subtitles
			r.cutOff(".webm", false)
			job := r.settle()
			if subtitles > 500 {
				requireKind(t, job, domain.JobBlocked, "item_ownership_unverified")
				return
			}
			if job.State != domain.JobDone || len(r.site.files()) != subtitles+4 {
				t.Fatalf("job = %s %q, %d files", job.State, job.ErrorMessage, len(r.site.files()))
			}
		})
	}
}
