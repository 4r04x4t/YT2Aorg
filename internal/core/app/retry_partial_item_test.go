package app

import (
	"net/http"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// The side files arrive, the video is refused as spam, and the owner retries.
// Whatever the job remembers, it must not call the item without the video
// archived.
func TestRetryAfterTheVideoWasRefused(t *testing.T) {
	t.Parallel()
	refused := func(t *testing.T) (*recovery, domain.Job) {
		r := newRecovery(t)
		r.site.configure(func(s *archiveSite) {
			s.onPut = func(w http.ResponseWriter, _ *http.Request, _, name string) bool {
				if !strings.HasSuffix(name, ".webm") {
					return false
				}
				probeSpam(w)
				return true
			}
		})
		job := r.runOnce()
		requireKind(t, job, domain.JobBlocked, "archive_spam")
		if len(r.site.files()) == 0 {
			t.Fatal("nothing arrived before the refusal")
		}
		r.site.configure(func(s *archiveSite) { s.onPut = nil })
		return r, job
	}
	t.Run("the job continues its own item", func(t *testing.T) {
		t.Parallel()
		r, job := refused(t)
		r.retry(job)
		r.requireArchived(r.settle())
	})
	// The deployed version stored the identifier and no record of the upload.
	t.Run("job without a journal", func(t *testing.T) {
		t.Parallel()
		r, job := refused(t)
		r.editOptions(`json_remove(options, '$.upload')`)
		// However often it is retried, the item is not taken for complete.
		for range 2 {
			r.retry(job)
			job = r.settle()
			if job.State != domain.JobBlocked {
				t.Fatalf("job = %s %q %q, want blocked: the video is missing", job.State, job.ErrorKind, job.ErrorMessage)
			}
		}
		r.claim(job)
		r.requireArchived(r.settle())
	})
}

// The deployed version sent the video first. An item of its refused job can hold
// the video and nothing that says what it is.
func TestRetryOfAJobThatLeftOnlyTheVideo(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.requireArchived(r.settle())
	for name := range r.site.files() {
		if !strings.HasSuffix(name, ".webm") {
			r.site.remove(name)
		}
	}
	r.editJobs(`state = 'blocked', error_kind = 'archive_spam', finished_at = ''`)
	r.editOptions(`json_remove(options, '$.upload')`)
	job := r.stored()
	for range 2 {
		r.retry(job)
		job = r.settle()
		t.Logf("after the retry: %s %q %q", job.State, job.ErrorKind, job.ErrorMessage)
		if job.State == domain.JobSkipped || job.State == domain.JobDone {
			t.Fatalf("job = %s %q, although the item holds only %v", job.State, job.ErrorKind, r.names())
		}
	}
}
