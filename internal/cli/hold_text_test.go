package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// heldJobs is a job service while uploads are held.
type heldJobs struct {
	*fakeJobService
	state app.UploadHoldState
	err   error
}

func (s *heldJobs) HoldState(context.Context) (app.UploadHoldState, error) { return s.state, s.err }

// `jobs list` begins with the decision that everything waits for, also when it lists nothing.
func TestJobsListShowsAHoldOfTheUploads(t *testing.T) {
	t.Parallel()
	state := app.UploadHoldState{UploadHold: domain.UploadHold{Item: "youtube-refused", Message: "HTTP 503 (appears to be \x1b[31mspam)"},
		Streams: 2, Segments: 5, Bytes: 3 << 30, RoomKnown: true, Room: 1 << 30, Low: true}
	recorded := domain.Job{ID: "recorded", URL: "https://example.test/1", Kind: domain.JobLive, State: domain.JobQueued, ErrorKind: app.UploadsHeldKind}
	for lang, want := range map[string][]string{
		"en": {"Nothing is sent to archive.org now", "youtube-refused", "appears to be", "on the disk: 5, together 3", "Warning: the room for recordings runs out",
			"yt2aorg jobs retry youtube-refused", "yt2aorg jobs cancel youtube-refused"},
		"hu": {"semmit sem küld az archive.org-ra", "youtube-refused", "appears to be", "fájlok száma: 5, összesen 3", "Figyelem: fogy a hely",
			"yt2aorg jobs retry youtube-refused", "yt2aorg jobs cancel youtube-refused"},
	} {
		for _, jobs := range [][]domain.Job{nil, {recorded}} {
			service := &heldJobs{fakeJobService: &fakeJobService{jobs: jobs}, state: state}
			code, out, errOut := runWith(t, queueDeps(lang, service), "jobs", "list")
			if code != ExitOK || errOut != "" {
				t.Fatalf("code = %d, %s", code, errOut)
			}
			requireLines(t, lang, out, want, "\x1b", "The video queue is on hold", "A videók sora várakozik")
		}
	}
	service := &heldJobs{fakeJobService: &fakeJobService{jobs: []domain.Job{recorded}}, err: errors.New("locked")}
	if code, _, _ := runWith(t, queueDeps("en", service), "jobs", "list"); code == ExitOK {
		t.Error("a hold that cannot be read is hidden")
	}
}
