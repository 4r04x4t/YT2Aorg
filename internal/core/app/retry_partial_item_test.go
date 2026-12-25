package app

import (
	"net/http"
	"slices"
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
	// The way out that the job names works.
	requireKind(t, job, domain.JobBlocked, "item_ownership_unverified")
	r.claim(job)
	if job = r.settle(); job.State != domain.JobDone || len(r.names()) != 4 {
		t.Fatalf("after --item-is-mine: %s %q, item holds %v", job.State, job.ErrorMessage, r.names())
	}
}

// oldRefusedJob is a job as the deployed version left it, without a record of its upload,
// whose item holds everything but the files with these suffixes.
func oldRefusedJob(t *testing.T, missing ...string) (*recovery, domain.Job) {
	t.Helper()
	r := newRecovery(t)
	r.requireArchived(r.settle())
	for _, suffix := range missing {
		r.site.remove(recoveryVideo + suffix)
	}
	r.editJobs(`state = 'blocked', error_kind = 'archive_spam', finished_at = ''`)
	r.editOptions(`json_remove(options, '$.upload')`)
	return r, r.stored()
}

// The item of an old job holds the video with its info.json and lacks smaller files. That
// is not "archived already": the job names them and sends nothing until its owner says so.
func TestAnOldJobNamesTheSideFilesThatAreMissing(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		missing []string
		words   []string
		unnamed string
	}{
		"both":        {[]string{".description", ".webp"}, []string{"description", "thumbnail"}, ""},
		"description": {[]string{".description"}, []string{"description"}, "thumbnail"},
		"thumbnail":   {[]string{".webp"}, []string{"thumbnail"}, "description"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, job := oldRefusedJob(t, tt.missing...)
			sent := len(r.site.uploads())
			for range 2 { // a second retry says the same
				r.retry(job)
				job = r.settle()
				requireKind(t, job, domain.JobBlocked, "side_files_missing")
				for _, word := range tt.words {
					if !strings.Contains(job.ErrorMessage, word) {
						t.Errorf("message %q does not name the %s", job.ErrorMessage, word)
					}
				}
				if tt.unnamed != "" && strings.Contains(job.ErrorMessage, tt.unnamed) {
					t.Errorf("message %q names the %s, which is there", job.ErrorMessage, tt.unnamed)
				}
			}
			if n := len(r.site.uploads()); n != sent || r.downloads != 1 {
				t.Fatalf("sent %d files by itself, %d downloads", n-sent, r.downloads)
			}

			r.claim(job)
			if job = r.settle(); job.State != domain.JobDone {
				t.Fatalf("after --item-is-mine: %s %q", job.State, job.ErrorMessage)
			}
			var want []string
			for _, suffix := range tt.missing {
				want = append(want, recoveryItem+"/"+recoveryVideo+suffix)
			}
			if added := r.site.uploads()[sent:]; !slices.Equal(slices.Sorted(slices.Values(added)), want) {
				t.Errorf("sent %v, want only %v", added, want)
			}
		})
	}
}

// Nothing is asked when the item is complete, or when the owner has completed it.
func TestAnOldJobWithACompleteItemIsArchived(t *testing.T) {
	t.Parallel()
	r, job := oldRefusedJob(t)
	r.retry(job)
	requireKind(t, r.settle(), domain.JobSkipped, "already_archived")

	r, job = oldRefusedJob(t, ".description")
	r.retry(job)
	job = r.settle()
	r.site.add(recoveryVideo+".description", "added by hand")
	r.retry(job)
	requireKind(t, r.settle(), domain.JobSkipped, "already_archived")
}
