package app

import (
	"context"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const refusalText = "PUT youtube-aaaaaaaaaaa: 503 SlowDown: appears to be spam"

// refuse queues a job for url that archive.org then refuses.
func (h *fillHarness) refuse(url, kind string) domain.Job {
	h.t.Helper()
	queued := h.add(domain.Job{URL: url, Options: domain.JobOptions{Title: "Refused video"}}, domain.JobQueued)
	leased, ok, err := h.store.Lease(h.t.Context(), "worker", time.Minute)
	if err != nil || !ok {
		h.t.Fatal(ok, err)
	}
	leased.State, leased.ErrorKind, leased.ErrorMessage = domain.JobBlocked, kind, refusalText
	leased.Identifier = "youtube-aaaaaaaaaaa"
	if err := h.store.Complete(h.t.Context(), leased); err != nil {
		h.t.Fatal(err)
	}
	return h.get(queued.ID)
}

// Somebody who gives the link of a refused upload again has to hear why nothing happens.
func TestFillNamesTheRefusedUploadsOfTheList(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{ArchiveSpamKind, ArchiveRefusedKind, UploadUnlistedKind} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			h := newFillHarness(t)
			job := h.refuse(videoURL, kind)
			const other = "https://videos.example/watch/7"
			filled, err := QueueFiller{Store: h.store, Picker: picks(videoURL, other)}.
				Fill(t.Context(), []string{videoURL}, Options{Collection: "mine"})
			if err != nil {
				t.Fatal(err)
			}
			if filled.Queued != 1 || len(filled.Refused) != 1 || filled.Refused[0].ID != job.ID {
				t.Errorf("filled = %+v", filled)
			}
		})
	}
}

// A plan must not promise an upload that archive.org has refused.
func TestPlanNamesTheRefusedUploads(t *testing.T) {
	t.Parallel()
	h := newFillHarness(t)
	job := h.refuse(videoURL, ArchiveSpamKind)
	const other = "https://videos.example/watch/7"
	planner := QueuePlanner{
		Store: h.store.(QueueStore), Gate: LinkGate{Store: h.store.(QueueStore), Now: h.clock.now},
		Archiver: dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) {
			return Report{Results: []Result{
				{URL: videoURL, Identifier: job.Identifier, Status: StatusPlanned},
				{URL: other, Identifier: "other", Status: StatusPlanned},
			}}, nil
		}),
	}
	plan, err := planner.Plan(t.Context(), []string{videoURL}, Options{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Results) != 1 || plan.Results[0].URL != other || len(plan.Refused) != 1 || plan.Refused[0].ID != job.ID {
		t.Errorf("plan = %+v", plan)
	}
	if plan.Held.ID != job.ID || plan.Held.ErrorMessage != refusalText {
		t.Errorf("held by %+v", plan.Held)
	}
}

func TestQueueRunNamesTheUploadThatHoldsIt(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"1", siteA+"2")
	h.answers[siteA+"1"] = []error{domain.ErrArchiveSpam}
	report := h.run(t.Context())
	if report.HeldBy.ID != report.Held || report.HeldBy.URL != siteA+"1" {
		t.Errorf("held by %+v", report.HeldBy)
	}
}

// A refusal that came from another computer may have no job. Its item is known then.
func TestHoldOfAnItemWithoutAJob(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t)
	store := h.store
	refusal := domain.RememberedRefusal{Refusal: domain.Refusal{Identifier: "youtube-x", Spam: true, Message: refusalText}, Holds: true, At: h.clock.now()}
	if err := store.ImportRefusal(t.Context(), refusal); err != nil {
		t.Fatal(err)
	}
	report := h.run(t.Context())
	want := domain.Job{ID: "youtube-x", Identifier: "youtube-x", State: domain.JobBlocked, ErrorKind: ArchiveSpamKind, ErrorMessage: refusalText}
	if report.End != QueueHeld || report.HeldBy.ID != want.ID || report.HeldBy.Identifier != want.Identifier || report.HeldBy.ErrorMessage != want.ErrorMessage {
		t.Errorf("held by %+v", report.HeldBy)
	}
}
