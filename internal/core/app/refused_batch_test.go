package app

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// refusingStore refuses every upload, as archive.org does with what it takes for
// spam or keeps turning down.
type refusingStore struct {
	*fakeArchive
	refusal error
	sent    atomic.Int32
}

func (s *refusingStore) Upload(context.Context, domain.Item) error {
	s.sent.Add(1)
	return fmt.Errorf("%w: HTTP 503", s.refusal)
}

// A run of several videos ends its uploads with the first one that archive.org
// refuses, also when several workers are at it.
func TestBatchRunSendsNothingAfterARefusedUpload(t *testing.T) {
	for name, refusal := range map[string]error{"spam": domain.ErrArchiveSpam, "refused": domain.ErrArchiveRefused} {
		for _, workers := range []int{1, 4} {
			t.Run(fmt.Sprintf("%s/%d", name, workers), func(t *testing.T) {
				e := newEnv()
				a := e.archiver(t)
				store := &refusingStore{fakeArchive: e.archive, refusal: refusal}
				a.Store, a.Workers, a.Uploads = store, workers, 1

				report, err := a.Archive(t.Context(), channelURL, Options{Collection: "test_collection"})
				if err != nil {
					t.Fatal(err)
				}

				if n := store.sent.Load(); n != 1 {
					t.Errorf("sent %d uploads, want 1", n)
				}
				for _, result := range report.Results {
					if result.Status != StatusBlocked || !errors.Is(result.Err, refusal) {
						t.Errorf("result = %s %v, want blocked with the refusal", result.Status, result.Err)
					}
				}
			})
		}
	}
}
