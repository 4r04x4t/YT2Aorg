package access

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// TestVisitFromSeveralGoroutines: a list can name one video twice, and several
// workers take its entries at the same time. It is meant for the race detector.
func TestVisitFromSeveralGoroutines(t *testing.T) {
	const link = "https://www.youtube.com/watch?v=aaaaaaaaaaa"
	guard := &Guard{}
	visit := guard.Visit(Visitor{Owner: domain.OwnerOf(7)})
	var asking, most atomic.Int32
	probe := func(context.Context, string, domain.FetchOptions) (domain.Info, error) {
		now := asking.Add(1)
		defer asking.Add(-1)
		for old := most.Load(); now > old && !most.CompareAndSwap(old, now); old = most.Load() {
		}
		return domain.Info{ID: "aaaaaaaaaaa", Availability: "subscriber_only"}, nil
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			for range 50 {
				if _, err := visit.Look(t.Context(), link, domain.FetchOptions{}, probe); !errors.Is(err, domain.ErrMembersOnly) {
					t.Errorf("Look = %v", err)
				}
				// The metadata of the download says nothing; that opens nothing.
				if _, err := visit.Settle(t.Context(), link, domain.FetchOptions{}, domain.Info{ID: "aaaaaaaaaaa"}); !errors.Is(err, domain.ErrMembersOnly) {
					t.Errorf("Settle = %v", err)
				}
				visit.Follow(link, link+"&t=1")
				visit.Failed(t.Context(), link, domain.ErrBotCheck)
				visit.Trace()
			}
		})
	}
	group.Wait()
	if most.Load() != 1 {
		t.Errorf("%d requests for one video at the same time", most.Load())
	}
}
