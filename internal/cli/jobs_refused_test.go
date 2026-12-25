package cli

import (
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func spamJob() domain.Job {
	return domain.Job{
		ID: "job-7", URL: vURL, Identifier: "youtube-refused", State: domain.JobBlocked, ErrorKind: app.ArchiveSpamKind,
		ErrorMessage: "503 SlowDown: appears to be spam", Options: domain.JobOptions{Title: "Refused video"},
	}
}

// A program that shows the run, such as the notebook, has to name the refused upload
// and pass on what archive.org answered, also when nothing was tried this time.
func TestJobsRunNamesTheRefusedUpload(t *testing.T) {
	t.Parallel()
	job := spamJob()
	q := &fakeQueue{
		filled: app.Filled{Refused: []domain.Job{job}},
		report: app.QueueReport{End: app.QueueHeld, Problem: app.ArchiveSpamKind, Held: job.ID, HeldBy: job},
	}
	code, out, _ := runWith(t, q.deps(t), "jobs", "run", "--json", "--collection", "mine", vURL)
	if code != ExitIncomplete {
		t.Errorf("code %d", code)
	}
	lines := jsonLines(t, out)
	first, end := lines[0], lines[len(lines)-1]
	if first.Type != lineResult || first.Status != "blocked" || first.Reason != app.ArchiveSpamKind || first.Job != job.ID ||
		first.Title != "Refused video" || first.Identifier != job.Identifier || first.Detail != job.ErrorMessage {
		t.Errorf("result = %+v", first)
	}
	want := heldUpload{Job: job.ID, Identifier: job.Identifier, Title: "Refused video", Detail: job.ErrorMessage}
	if end.Status != "held" || end.Reason != app.ArchiveSpamKind || end.Held == nil || *end.Held != want || end.Counts["blocked"] != 1 {
		t.Errorf("end = %+v, held %+v", end, end.Held)
	}
	_, out, _ = runWith(t, q.deps(t), "jobs", "run", "--collection", "mine", vURL)
	requireContains(t, out, "Refused video", "yt2aorg jobs retry job-7")
}

func TestPlanNamesTheRefusedUpload(t *testing.T) {
	t.Parallel()
	job := spamJob()
	q := &fakeQueue{planned: app.QueuePlan{Refused: []domain.Job{job}, Held: job}}
	code, out, _ := runWith(t, q.deps(t), "jobs", "run", "--dry-run", "--json", vURL)
	lines := jsonLines(t, out)
	end := lines[len(lines)-1]
	if code != ExitIncomplete || lines[0].Reason != app.ArchiveSpamKind || lines[0].Job != job.ID ||
		end.Held == nil || end.Held.Job != job.ID || end.Plan == nil || end.Plan.Videos != 0 {
		t.Errorf("code %d, first %+v, end %+v", code, lines[0], end)
	}
	_, out, _ = runWith(t, q.deps(t), "jobs", "run", "--dry-run", vURL)
	requireContains(t, out, "Refused video", "no video starts", "job-7")
	_, out, _ = runWith(t, q.deps(t), "--lang", "hu", "jobs", "run", "--dry-run", vURL)
	requireContains(t, out, "egy videó sem indul", "job-7")
}

// The notebook for Google Colab looks for these words before it uses a program. An older one
// would send a refused upload again.
func TestHelpOfJobsRunSpeaksOfRefusedUploads(t *testing.T) {
	t.Parallel()
	_, out, _ := runWith(t, (&fakeQueue{}).deps(t), "jobs", "run", "--help")
	requireContains(t, out, "archive.org has refused")
}

// A program that asks people what to do with a refused upload has to know when they have
// answered already: a second `jobs cancel` fails.
func TestJobsRunTellsWhatWasLeftOut(t *testing.T) {
	t.Parallel()
	for state, want := range map[domain.JobState]bool{domain.JobBlocked: false, domain.JobCancelled: true} {
		job := spamJob()
		job.State = state
		q := &fakeQueue{planned: app.QueuePlan{Refused: []domain.Job{job}}}
		_, out, _ := runWith(t, q.deps(t), "jobs", "run", "--dry-run", "--json", vURL)
		if first := jsonLines(t, out)[0]; first.Job != job.ID || first.LeftOut != want {
			t.Errorf("%s: %+v", state, first)
		}
	}
}
