package app

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// TestForeignItemsAreNeverTouched covers items that are not proven to be this
// job's own: whatever they hold, no byte is sent to them. A retry by hand makes
// the job take such an item for what the archive says it is.
func TestForeignItemsAreNeverTouched(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		cut    string
		change func(*recovery)
		state  domain.JobState // after the retry
		kind   string
	}{
		"somebody added a file to our item": {
			cut:    ".webm",
			change: func(r *recovery) { r.site.add("extra.txt", "not ours") },
			state:  domain.JobBlocked, kind: "incomplete_item",
		},
		"somebody replaced our thumbnail": {
			cut:    ".webm",
			change: func(r *recovery) { r.site.add(recoveryVideo+".webp", "not ours") },
			state:  domain.JobBlocked, kind: "incomplete_item",
		},
		"somebody else's item with the same description": {
			cut:    ".info.json",
			change: func(r *recovery) { r.site.add(recoveryVideo+".description", "the same for everybody") },
			state:  domain.JobBlocked, kind: "incomplete_item",
		},
		"somebody else's complete item": {
			cut: ".info.json",
			change: func(r *recovery) {
				r.site.add(recoveryVideo+".info.json", `{"attempt":"theirs"}`)
				r.site.add(recoveryVideo+".webm", "video theirs")
			},
			state: domain.JobSkipped, kind: "already_archived",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRecovery(t)
			r.cutOff(tt.cut, false)
			tt.change(r)
			files, uploads := r.site.files(), r.site.uploads()
			job := r.settle()
			requireKind(t, job, domain.JobBlocked, "item_ownership_unverified")
			if !strings.Contains(job.ErrorMessage, "https://archive.org/details/"+recoveryItem) {
				t.Errorf("message without the item: %q", job.ErrorMessage)
			}
			r.retry(job)
			requireKind(t, r.settle(), tt.state, tt.kind)
			if !maps.Equal(files, r.site.files()) || !slices.Equal(uploads, r.site.uploads()) {
				t.Fatalf("item was touched: %v", r.site.uploads())
			}
		})
	}
}

// Somebody else creates the item after the first look of this job.
func TestItemCreatedMeanwhileIsNotTouched(t *testing.T) {
	t.Parallel()
	theirs := func(r *recovery) {
		r.site.add(recoveryVideo+".info.json", `{"attempt":"theirs"}`)
		r.site.add(recoveryVideo+".webm", "video theirs")
	}
	t.Run("during the download", func(t *testing.T) {
		t.Parallel()
		r := newRecovery(t)
		w := r.worker()
		w.source.onDownload = func() { theirs(r) }
		if _, err := w.DispatchNext(t.Context()); err != nil {
			t.Fatal(err)
		}
		requireKind(t, r.stored(), domain.JobSkipped, "already_archived")
		if len(r.site.uploads()) != 0 {
			t.Fatalf("uploads = %v", r.site.uploads())
		}
	})
	t.Run("right before the first upload", func(t *testing.T) {
		t.Parallel()
		r := newRecovery(t)
		r.site.configure(func(s *archiveSite) {
			// The archive refuses to write to the item of another account.
			s.onPut = func(w http.ResponseWriter, _ *http.Request, _, _ string) bool {
				theirs(r)
				w.WriteHeader(http.StatusForbidden)
				_, _ = fmt.Fprint(w, `<Error><Code>AccessDenied</Code><Message>not yours</Message></Error>`)
				return true
			}
		})
		job := r.runOnce()
		if job.State != domain.JobBlocked {
			t.Fatalf("job = %+v", job)
		}
		files := r.site.files()
		r.site.configure(func(s *archiveSite) { s.onPut = nil })
		r.retry(job)
		requireKind(t, r.settle(), domain.JobBlocked, "item_ownership_unverified")
		if !maps.Equal(files, r.site.files()) || len(r.site.uploads()) != 0 {
			t.Fatalf("item was touched: %v", r.site.uploads())
		}
	})
}
