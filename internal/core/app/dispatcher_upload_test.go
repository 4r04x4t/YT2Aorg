package app

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type replacingRecovery struct{}

func (replacingRecovery) Prepare(context.Context, domain.Job) (domain.JobOptions, bool, error) {
	return domain.JobOptions{Collection: "other"}, true, nil
}

// New access options after a bot check must not cost the job its evidence.
func TestBotCheckRecoveryKeepsTheUploadEvidence(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	store := openDispatchStore(t, func() time.Time { return now })
	queued := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL, Options: domain.JobOptions{
		OwnItem: "own", Upload: &domain.UploadJournal{Identifier: "item", Names: []string{"a"}},
	}})
	d := Dispatcher{
		Store: store, Owner: "worker", LeaseTTL: time.Minute, MaxAttempts: 5, Recovery: replacingRecovery{},
		Now: func() time.Time { return now },
		RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
			return dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
				return Report{Results: []Result{{URL: videoURL, Status: StatusBlocked, Err: domain.ErrBotCheck}}}, nil
			}), nil
		},
	}
	for range 2 {
		if handled, err := d.DispatchNext(t.Context()); err != nil || !handled {
			t.Fatalf("dispatch: handled=%t err=%v", handled, err)
		}
		now = now.Add(48 * time.Hour)
	}
	stored, err := store.Get(t.Context(), queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Options.Collection != "other" || stored.Options.OwnItem != "own" ||
		stored.Options.Upload == nil || stored.Options.Upload.Identifier != "item" {
		t.Fatalf("options = %+v", stored.Options)
	}
}

// A journal describes one video. A link with several must not mix them up.
func TestProofIsForOneVideo(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	w := r.worker()
	archiver, err := w.RunnerFactory(t.Context(), r.job, nil)
	if err != nil {
		t.Fatal(err)
	}
	saved := 0
	options := Options{Collection: "tests", Proof: &UploadProof{
		Now:  time.Now,
		Save: func(context.Context, domain.UploadJournal) error { saved++; return nil },
	}}
	for urls, want := range map[string]int{videoURL + " " + videoURL + "&other": 0, videoURL + "&third": 12} {
		r.site.configure(func(s *archiveSite) { s.items = map[string]*siteItem{} })
		report, err := archiver.ArchiveMany(t.Context(), strings.Fields(urls), options)
		if err != nil || report.Count(StatusDone) == 0 {
			t.Fatalf("report = %+v, %v", report, err)
		}
		if saved != want {
			t.Errorf("%q: %d journal entries, want %d", urls, saved, want)
		}
		saved = 0
	}
}

// Cancelling during an upload leaves an unfinished item, which `jobs retry`
// completes.
func TestCancelledUploadContinuesAfterRetry(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	w := r.worker()
	r.site.configure(func(s *archiveSite) {
		s.onPut = func(_ http.ResponseWriter, _ *http.Request, _, name string) bool {
			if strings.HasSuffix(name, ".webm") {
				if err := w.store.Cancel(context.Background(), r.job.ID); err != nil {
					t.Error(err)
				}
			}
			return false
		}
	})
	if _, err := w.DispatchNext(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.site.configure(func(s *archiveSite) { s.onPut = nil })
	r.site.remove(recoveryVideo + ".webm")
	job := r.stored()
	if job.State != domain.JobCancelled {
		t.Fatalf("job = %+v", job)
	}
	r.cfg.Clock = r.cfg.Clock.Add(answerGrace)
	r.retry(job)
	r.requireArchived(r.settle())
}

// The data cap is charged for what is sent, not for what the item already has.
func TestContinuedUploadIsChargedForTheMissingFiles(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.cutOff(".webm", true)
	r.site.remove(recoveryVideo + ".webp")
	r.cfg.Clock = r.cfg.Clock.Add(listingGrace + time.Hour)
	r.release(r.runOnce())
	w := r.worker()
	budget := &fakeBudget{remaining: 1 << 30, limited: true}
	w.archiver.Budget = budget
	if _, err := w.DispatchNext(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.requireArchived(r.stored())
	want := int64(len("thumbnail"))
	for _, content := range r.site.files() {
		want += int64(len(content)) // the download, which has files of the same size
	}
	last := r.site.uploads()[4:]
	if !slices.Equal(last, []string{recoveryItem + "/" + recoveryVideo + ".webp"}) || budget.recorded != want {
		t.Fatalf("sent %v, charged %d, want %d", last, budget.recorded, want)
	}
}
