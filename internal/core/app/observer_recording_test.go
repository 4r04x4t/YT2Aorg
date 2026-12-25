package app

import (
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// A recording that failed after its first parts is not the whole stream. When the
// stream is over, its job takes the rest from the finished video. That is tried once:
// afterwards the message of the job and its Retry button are enough.
func TestObserverResumesARecordingThatFailed(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		length time.Duration // as the site tells after the end; 0 when it does not
		owner  int64
		jobs   string
		retry  bool
	}{
		"length known":        {length: time.Hour, jobs: "live/queued", retry: true},
		"length unknown":      {jobs: "live/queued", retry: true},
		"job of another user": {length: time.Hour, owner: 4711, jobs: "live/failed video/queued"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newObserverHarness(t, nil)
			stream := observedStream(h.now, h.now)
			stream.length = tc.length
			h.site.videos = []*siteVideo{stream}
			h.scan(5 * time.Minute)
			h.wantJobs("live/queued")
			fail := func() {
				job := h.jobs.jobs[0]
				job.State, job.UpdatedAt = domain.JobFailed, h.now
				job.UserID += tc.owner
				h.jobs.recorded[job.ID] = true
			}
			h.now = h.now.Add(10 * time.Minute)
			fail()
			h.watch(40*time.Minute, 5*time.Minute)
			if got := h.jobs.jobs[0].State; got != domain.JobFailed {
				t.Fatalf("job = %s while the stream runs", got)
			}
			h.watch(6*time.Hour, 5*time.Minute)
			h.wantJobs(tc.jobs)
			if !tc.retry {
				return
			}
			h.now = h.now.Add(time.Minute)
			fail()
			h.watch(72*time.Hour, 15*time.Minute)
			h.wantJobs("live/failed")
			h.wantState(observedStreamID, "public")
		})
	}
}
