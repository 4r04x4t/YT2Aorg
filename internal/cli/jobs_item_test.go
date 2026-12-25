package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const unprovenPage = "https://archive.org/details/youtube-x"

func unprovenItemJob() domain.Job {
	return domain.Job{ID: "job-1", URL: "https://example.test/v", State: domain.JobBlocked,
		ErrorKind: "item_ownership_unverified", ErrorMessage: "raw text", Identifier: "youtube-x"}
}

func itemDeps(lang string, service *fakeJobService) Deps {
	return Deps{Lang: lang, NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
		return service, nil
	}}
}

func requireParts(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("%q does not contain %q", text, part)
		}
	}
}

// The user has to see the item before saying that it is theirs, and the exact
// command to say so.
func TestUnprovenItemNamesTheWayOut(t *testing.T) {
	t.Parallel()
	const command = "yt2aorg jobs retry --item-is-mine job-1"
	for lang, own := range map[string]string{"en": "If it is yours", "hu": "Ha az Öné"} {
		job := unprovenItemJob()
		service := &fakeJobService{jobs: []domain.Job{job}}
		code, out, errOut := runWith(t, itemDeps(lang, service), "jobs", "show", "job-1")
		if code != ExitOK || strings.Contains(out, "raw text") {
			t.Fatalf("code=%d out=%q stderr=%q", code, out, errOut)
		}
		requireParts(t, out, unprovenPage, command, own, "yt2aorg jobs cancel job-1")

		job.Existing = true
		service = &fakeJobService{added: []domain.Job{job}}
		_, out, _ = runWith(t, itemDeps(lang, service), "jobs", "add", "https://example.test/v")
		requireParts(t, out, unprovenPage, command)
		if strings.Contains(out, "jobs retry job-1") {
			t.Errorf("%s: a plain retry is offered: %q", lang, out)
		}
	}
}

func TestUploadPendingIsExplained(t *testing.T) {
	t.Parallel()
	for lang, want := range map[string]string{"en": "still processing an earlier upload", "hu": "még feldolgozza"} {
		service := &fakeJobService{jobs: []domain.Job{{ID: "job-1", State: domain.JobQueued,
			ErrorKind: "upload_pending", ErrorMessage: "raw text"}}}
		_, out, _ := runWith(t, itemDeps(lang, service), "jobs", "show", "job-1")
		requireParts(t, out, want)
	}
}

func TestOtherStreamsNameTheFile(t *testing.T) {
	t.Parallel()
	for lang, step := range map[string]string{"en": "remove x.f137.mp4 from the item", "hu": "törölje az elemből ezt: x.f137.mp4"} {
		job := unprovenItemJob()
		job.ErrorKind, job.ErrorMessage = "other_streams", domain.ErrOtherStreams.Error()+": x.f137.mp4"
		service := &fakeJobService{jobs: []domain.Job{job}}
		_, out, _ := runWith(t, itemDeps(lang, service), "jobs", "show", "job-1")
		requireParts(t, out, unprovenPage, step, "yt2aorg jobs retry job-1", "yt2aorg jobs cancel job-1")
	}
}

func TestRetryItemIsMine(t *testing.T) {
	t.Parallel()
	for lang, want := range map[string]string{"en": "adds what is missing", "hu": "pótolja, ami hiányzik"} {
		service := &fakeJobService{jobs: []domain.Job{unprovenItemJob()}}
		code, out, errOut := runWith(t, itemDeps(lang, service), "jobs", "retry", "--item-is-mine", "job-1")
		if code != ExitOK || service.ownItem != "job-1 youtube-x" || service.retried != "" {
			t.Fatalf("code=%d own=%q retried=%q stderr=%q", code, service.ownItem, service.retried, errOut)
		}
		requireParts(t, out, unprovenPage, "job-1", want)
	}
}

func TestRetryItemIsMineRefusesOtherJobs(t *testing.T) {
	t.Parallel()
	failed := unprovenItemJob()
	failed.State, failed.ErrorKind = domain.JobFailed, "unknown"
	changed := &fakeJobService{jobs: []domain.Job{unprovenItemJob()}, errOwn: domain.ErrNoOwnershipQuestion}
	for name, service := range map[string]*fakeJobService{
		"other reason":            {jobs: []domain.Job{failed}},
		"changed in the meantime": changed,
	} {
		code, out, errOut := runWith(t, itemDeps("en", service), "jobs", "retry", "--item-is-mine", "job-1")
		if code == ExitOK || strings.Contains(out, "queued again") {
			t.Fatalf("%s: code=%d out=%q", name, code, out)
		}
		requireParts(t, errOut, "job-1", string(service.jobs[0].State), "--item-is-mine is only for")
	}
	unknown := &fakeJobService{errGet: domain.ErrJobNotFound}
	if code, _, _ := runWith(t, itemDeps("en", unknown), "jobs", "retry", "--item-is-mine", "nope"); code == ExitOK || unknown.ownItem != "" {
		t.Fatalf("unknown job: code=%d", code)
	}
}
