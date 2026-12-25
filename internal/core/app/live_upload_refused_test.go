package app

import (
	"fmt"
	"slices"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// After archive.org has refused an upload, the run of a stream sends nothing any
// more: not the same segment, and not the next one.
func TestLiveSendsNothingAfterARefusedUpload(t *testing.T) {
	for name, refusal := range map[string]error{"spam": domain.ErrArchiveSpam, "refused": domain.ErrArchiveRefused} {
		t.Run(name, func(t *testing.T) {
			b := newLiveBench(t)
			b.archive.fails["upload"] = slices.Repeat([]error{fmt.Errorf("%w: HTTP 503", refusal)}, 5)
			b.recorder.plays(segments("one", "two"))
			b.want(b.run(Options{}), StatusBlocked, refusal)
			if n := b.archive.count("upload") + b.archive.count("append"); n != 1 {
				t.Errorf("sent %d uploads, want 1", n)
			}
		})
	}
}
