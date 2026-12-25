package app

import (
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// `yt2aorg queue run` ends when the spam check holds the queue; it does not wait
// for jobs that the store will not hand out.
func TestQueueRunEndsAfterASpamVerdict(t *testing.T) {
	t.Parallel()
	h := newQueueRun(t, siteA+"1", siteA+"2")
	h.answers[siteA+"1"] = []error{domain.ErrArchiveSpam}

	report := h.run(t.Context())

	if report.End != QueueHeld || report.Problem != ArchiveSpamKind || report.Left.Videos != 1 || report.Held == "" {
		t.Errorf("report = %+v", report)
	}
	if len(h.started) != 1 {
		t.Errorf("started %v, want only the first", h.started)
	}
}
