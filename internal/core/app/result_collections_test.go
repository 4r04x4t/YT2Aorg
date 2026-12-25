package app

import (
	"context"
	"slices"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// An item keeps the collection that it began with, whatever is chosen when its upload goes
// on. So the result has to name the collection that archive.org tells.
func TestOwnItemTellsItsCollections(t *testing.T) {
	t.Parallel()
	const id = "youtube-aaaaaaaaaaa"
	res := Result{URL: videoURL}
	existing := domain.ExistingItem{Identifier: id, Collections: []string{"test_collection"}}
	item, done, decided := (&Archiver{}).lookupOwn(t.Context(), &res, id, existing, true,
		Options{Collection: "opensource_movies", Proof: &UploadProof{OwnItem: id}})
	if item.own == nil || done || !decided || !slices.Equal(res.Collections, existing.Collections) {
		t.Errorf("own %v, done %t, decided %t, collections %q", item.own, done, decided, res.Collections)
	}
}

func TestPlanTellsWhereUnfinishedUploadsGo(t *testing.T) {
	t.Parallel()
	const id = "youtube-aaaaaaaaaaa"
	for name, tt := range map[string]struct {
		listed []Result
		want   string
	}{
		"archive.org knows it": {[]Result{{URL: videoURL, Identifier: id, Status: StatusBlocked, Err: domain.ErrIncompleteItem, Collections: []string{"moved"}}}, "moved"},
		"only the queue knows": {nil, "test_collection"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newFillHarness(t)
			h.add(domain.Job{URL: videoURL, Options: domain.JobOptions{
				Collection: "test_collection", Upload: &domain.UploadJournal{Identifier: id, Files: []domain.SentFile{{Name: "a.mp4", Accepted: true}}},
			}}, domain.JobQueued)
			planner := QueuePlanner{
				Store: h.store.(QueueStore), Gate: LinkGate{Store: h.store.(QueueStore), Now: h.clock.now},
				Archiver: dispatchRunnerFunc(func(context.Context, []string, Options) (Report, error) { return Report{Results: tt.listed}, nil }),
			}
			plan, err := planner.Plan(t.Context(), []string{videoURL}, Options{Collection: "opensource_movies"})
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Results) != 1 || plan.Results[0].Status != StatusUnfinished || !slices.Equal(plan.Results[0].Collections, []string{tt.want}) {
				t.Errorf("plan = %+v", plan.Results)
			}
		})
	}
}
