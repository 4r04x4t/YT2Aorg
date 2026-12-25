package ytdlp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// The callback of a closed segment uploads it. After it failed, the recorder must
// not hand the same segment to it again: that would be another upload, for example
// of one that archive.org has refused.
func TestRecordDoesNotHandOverAFailedSegmentAgain(t *testing.T) {
	t.Parallel()
	setup := newLiveSetup(t, []fakeRun{quiet(20)}, []fakeRun{quiet(20)})
	refused := errors.New("refused")
	var calls []int
	setup.take = func(_ context.Context, segment domain.LiveSegment) error {
		calls = append(calls, segment.Sequence)
		time.Sleep(200 * time.Millisecond) // many polls of the recorder, as any upload is
		return refused
	}
	if _, err := setup.record(t.Context()); !errors.Is(err, refused) {
		t.Fatalf("err = %v", err)
	}
	if len(calls) != 1 {
		t.Errorf("callback ran %d times after it failed once, for segments %v; want once", len(calls), calls)
	}
}
