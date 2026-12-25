package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// The site has removed the video after the upload. What the archive holds
// decides then, not the site.
func TestRemovedVideo(t *testing.T) {
	t.Parallel()
	gone := fmt.Errorf("yt-dlp: %w: removed by the uploader", domain.ErrUnavailable)
	for name, tt := range map[string]struct {
		change func(*recovery)
		done   bool
		// asked is whether the video's site has to be asked at all.
		asked bool
		// lost says that the job first stops for the file that is not listed.
		lost bool
		// question is why the job stops when the archive alone raises it.
		question string
	}{
		"everything uploaded": {change: func(*recovery) {}, done: true},
		"not listed yet": {done: true, change: func(r *recovery) {
			r.site.configure(func(s *archiveSite) { s.lag = 3 * time.Hour })
		}},
		"thumbnail missing": {done: true, asked: true, lost: true, change: func(r *recovery) {
			r.site.remove(recoveryVideo + ".webp")
			r.cfg.Clock = r.cfg.Clock.Add(listingGrace + time.Hour)
		}},
		"video missing": {asked: true, lost: true, change: func(r *recovery) {
			r.site.remove(recoveryVideo + ".webm")
			r.cfg.Clock = r.cfg.Clock.Add(listingGrace + time.Hour)
		}},
		// The archive is asked before the site, so the user learns about the item.
		"somebody else's file in the item": {question: "item_ownership_unverified", change: func(r *recovery) {
			r.site.add("extra.txt", "not ours")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRecovery(t)
			r.cutOff(".webm", true)
			// The stop can come before the answer of the archive is noted.
			kind := "unavailable"
			if journal := r.stored().Options.Upload; journal != nil && journal.Delivered() {
				kind = "upload_lost"
			}
			tt.change(r)
			r.gone = gone
			job := r.settle()
			if tt.lost {
				r.release(job)
				job = r.settle()
			}
			if tt.question != "" {
				requireKind(t, job, domain.JobBlocked, tt.question)
			} else if !tt.done {
				requireKind(t, job, domain.JobFailed, kind)
			} else if job.State != domain.JobDone || job.ItemURL != itemURL(recoveryItem) || job.ErrorKind != "" {
				t.Fatalf("job = %+v", job)
			}
			if (r.requests > 0) != tt.asked || len(r.site.uploads()) != 4 {
				t.Fatalf("requests = %d, uploads = %v", r.requests, r.site.uploads())
			}
		})
	}
}

// Two streams are an archived video, one of them is not.
func TestRemovedVideoWithSeparateStreams(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.separateStreams()
	r.claim(r.blockedAt(map[string]string{".f1.webm": "video old"}))
	r.gone = domain.ErrUnavailable
	requireKind(t, r.settle(), domain.JobFailed, "unavailable")

	r = newRecovery(t)
	r.separateStreams()
	r.cutOff(".f2.m4a", true)
	r.site.remove(recoveryVideo + ".webp")
	r.cfg.Clock = r.cfg.Clock.Add(listingGrace + time.Hour)
	r.release(r.runOnce())
	r.gone = domain.ErrUnavailable
	requireKind(t, r.settle(), domain.JobDone, "")
}

// Any other answer of the site may be different next time, so the thumbnail that
// is missing is not given up.
func TestSiteErrorIsNoReasonToFinish(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.cutOff(".webm", true)
	r.site.remove(recoveryVideo + ".webp")
	r.cfg.Clock = r.cfg.Clock.Add(listingGrace + time.Hour)
	r.release(r.runOnce())
	r.gone = errors.New("connection reset")
	requireKind(t, r.settle(), domain.JobFailed, "unknown")
	r.gone = nil
	r.retry(r.stored())
	r.requireArchived(r.settle())
}

// The last attempt sends every file, and the archive lists them after the
// verify timeout. That is no failure.
func TestLastAttemptWaitsForTheArchive(t *testing.T) {
	t.Parallel()
	for name, configure := range map[string]func(*archiveSite){
		"slow listing": func(s *archiveSite) { s.lag = 40 * time.Minute },
		"slow video":   func(s *archiveSite) { s.mediaLag = 40 * time.Minute },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRecovery(t)
			r.cfg.Attempts = 1
			r.site.configure(configure)
			requireKind(t, r.runOnce(), domain.JobQueued, "upload_pending")
			r.requireArchived(r.settle())
			if r.downloads != 1 || len(r.site.uploads()) != 4 {
				t.Fatalf("downloads = %d, uploads = %v", r.downloads, r.site.uploads())
			}
		})
	}
}

// The server crashed so often that the job has no attempt left. The last run had
// sent everything, so there is nothing to give up.
func TestUsedUpAttemptsDoNotFailACompleteUpload(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.site.configure(func(s *archiveSite) { s.lag = 5 * time.Minute })
	requireKind(t, r.runOnce(), domain.JobQueued, "upload_pending")
	r.editJobs(`attempts = 9`)
	r.requireArchived(r.settle())

	r = newRecovery(t)
	r.cutOff(".webm", false)
	r.editJobs(`attempts = 9`)
	requireKind(t, r.settle(), domain.JobFailed, "attempts_exhausted")
}

// Everything was sent, and then archive.org does not answer for hours.
func TestOutageAfterTheUploadIsNoFailure(t *testing.T) {
	t.Parallel()
	for _, outage := range []time.Duration{5 * time.Hour, listingGrace + time.Hour} {
		t.Run(outage.String(), func(t *testing.T) {
			t.Parallel()
			r := newRecovery(t)
			r.cfg.Attempts = 1
			r.site.configure(func(s *archiveSite) {
				s.afterPut = func(_, name string) {
					if strings.HasSuffix(name, ".webm") {
						s.configure(func(s *archiveSite) { s.down = true })
					}
				}
			})
			job := r.runOnce()
			for r.cfg.Clock.Before(recoveryStart.Add(outage)) {
				requireKind(t, job, domain.JobQueued, "upload_pending")
				r.wait(job)
				if job = r.runOnce(); job.State == domain.JobFailed {
					break
				}
			}
			if outage > listingGrace {
				requireKind(t, job, domain.JobFailed, "archive_down")
				return
			}
			r.site.configure(func(s *archiveSite) { s.down = false })
			r.requireArchived(r.settle())
			if r.downloads != 1 {
				t.Errorf("downloads = %d", r.downloads)
			}
		})
	}
}

// An archive that does not answer before everything was sent is no failure of the job
// either. (It used to use up an attempt, so that a job could end as failed within minutes
// although nothing was wrong with it.) The site is not asked meanwhile.
func TestOutageDuringTheUploadIsNoFailure(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.cutOff(".webm", false)
	r.site.configure(func(s *archiveSite) { s.down = true })
	r.wait(r.stored())
	job := r.runOnce()
	requireKind(t, job, domain.JobQueued, "archive_down")
	if job.Attempts != 0 || r.requests != 0 {
		t.Fatalf("attempts = %d, requests = %d", job.Attempts, r.requests)
	}
	r.site.configure(func(s *archiveSite) { s.down = false })
	r.requireArchived(r.settle())
}

// A file that the job has seen in the item and that is gone after an explicit
// retry was removed on purpose. Nobody waits a day for it.
func TestRetryDoesNotAwaitRemovedFiles(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(*recovery) domain.Job{
		"done job, thumbnail removed": func(r *recovery) domain.Job {
			job := r.settle()
			r.site.remove(recoveryVideo + ".webp")
			return job
		},
		"done job, video removed": func(r *recovery) domain.Job {
			job := r.settle()
			r.site.remove(recoveryVideo + ".webm")
			r.cfg.Media = ".mp4"
			return job
		},
		// The second run sends only a thumbnail. The video still belongs to what
		// the finished item holds.
		"continued job, video removed": func(r *recovery) domain.Job {
			r.cutOff(".webm", true)
			r.site.remove(recoveryVideo + ".webp")
			r.cfg.Clock = r.cfg.Clock.Add(listingGrace + time.Hour)
			r.release(r.runOnce())
			job := r.settle()
			r.site.remove(recoveryVideo + ".webm")
			return job
		},
		"other streams": func(r *recovery) domain.Job {
			r.separateStreams()
			r.cutOff(".f2.m4a", false)
			r.cfg.Media = ".mp4"
			job := r.settle()
			requireKind(r.t, job, domain.JobBlocked, "other_streams")
			if file, ok := UnwantedStream(job.ErrorMessage); !ok || file != recoveryVideo+".f1.webm" {
				r.t.Fatalf("message %q names %q", job.ErrorMessage, file)
			}
			r.site.remove(recoveryVideo + ".f1.webm")
			return job
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRecovery(t)
			job := prepare(r)
			started := r.cfg.Clock
			r.retry(job)
			r.requireArchived(r.settle())
			if waited := r.cfg.Clock.Sub(started); waited > time.Minute {
				t.Fatalf("waited %s", waited)
			}
		})
	}
}

// The server's clock was a year ahead during the upload.
func TestClockThatWasAheadDoesNotProlongTheWait(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.cutOff(".webm", true)
	r.site.remove(recoveryVideo + ".webp")
	future := recoveryStart.AddDate(1, 0, 0).Format("2006-01-02")
	r.editOptions(`replace(options, '"at":"2026-12-23', '"at":"` + future + `')`)
	if at := r.stored().Options.Upload.Files[0].At; at.Before(recoveryStart.AddDate(0, 11, 0)) {
		t.Fatalf("the journal was not changed: %s", at)
	}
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
