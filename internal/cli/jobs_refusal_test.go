package cli

import (
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// A refusal without a job is lifted with the item identifier, and the answer
// does not call it a job.
func TestJobsRetryAndCancelOfARefusedItem(t *testing.T) {
	t.Parallel()
	for command, want := range map[string]string{
		"retry":  "may be sent to youtube-x again",
		"cancel": "nothing is sent to youtube-x",
	} {
		service := &fakeJobService{errGet: domain.ErrJobNotFound}
		code, out, errOut := runWith(t, jobsDeps("en", service), "jobs", command, "youtube-x")
		if code != ExitOK || !strings.Contains(out, want) {
			t.Errorf("%s: code=%d out=%q stderr=%q, want %q", command, code, out, errOut, want)
		}
	}
}
