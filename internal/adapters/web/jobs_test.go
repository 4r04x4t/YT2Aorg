package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func watch(id string) string { return "https://www.youtube.com/watch?v=" + (id + "aaaaaaaaaaa")[:11] }

func TestJobsAreListedByView(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.addJob(userID, watch("done"), domain.JobDone)
	f.addJob(userID, watch("failed"), domain.JobFailed)
	f.addJob(userID, watch("blocked"), domain.JobBlocked)
	f.addJob(userID, watch("login"), domain.JobNeedsSession)
	f.addJob(userID, watch("skipped"), domain.JobSkipped)
	f.addJob(userID, watch("cancel"), domain.JobCancelled)
	f.addJob(userID, watch("run"), domain.JobDownloading)
	f.addJob(userID, watch("queued"), domain.JobQueued)
	b := f.login(userID)
	for query, want := range map[string]string{
		"view=queue":                  "downloading queued", // what runs, and then what comes next
		"view=attention":              "needs_session blocked failed",
		"view=history":                "cancelled skipped failed done",
		"view=history&state=done":     "done",
		"view=history&q=" + "skipped": "skipped",
		"view=history&q=%25":          "",
	} {
		var jobs jobsView
		b.get("/api/v1/jobs?"+query, &jobs)
		var states []string
		for _, job := range jobs.Jobs {
			states = append(states, job.State)
		}
		if got := strings.Join(states, " "); got != want || jobs.HasMore {
			t.Errorf("%s = %q, want %q", query, got, want)
		}
	}
	var first, second jobsView
	b.get("/api/v1/jobs?view=history&limit=3", &first)
	b.get("/api/v1/jobs?view=history&limit=3&offset=3", &second)
	if len(first.Jobs) != 3 || !first.HasMore || len(second.Jobs) != 1 || second.HasMore {
		t.Errorf("pages: %d %v, %d %v", len(first.Jobs), first.HasMore, len(second.Jobs), second.HasMore)
	}
	for query, field := range map[string]string{
		"": "view", "view=all": "view", "view=queue&state=done": "state", "view=queue&limit=0": "limit",
		"view=queue&limit=101": "limit", "view=queue&limit=x": "limit", "view=queue&offset=-1": "offset",
		"view=queue&offset=99999999999999999999": "offset", "view=queue&q=" + strings.Repeat("x", 201): "q",
		"view=queue&q=%ff": "q",
	} {
		failure := b.refused("GET", "/api/v1/jobs?"+query, nil, http.StatusBadRequest, "bad_request")
		if failure.Field == nil || *failure.Field != field {
			t.Errorf("%s: field %v, want %s", query, failure.Field, field)
		}
	}
}

// TestHistoryBeginsWithTheLastEnd: an old job that was repeated today belongs on
// the first page, not where it was when somebody added it.
func TestHistoryBeginsWithTheLastEnd(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	old := f.addJob(userID, watch("old"), domain.JobFailed)
	newer := f.addJob(userID, watch("newer"), domain.JobDone)
	b := f.login(userID)
	b.call("POST", "/api/v1/jobs/"+old.ID+"/retry", nil, http.StatusOK, nil)
	time.Sleep(5 * time.Millisecond) // the store has the real clock and compares milliseconds
	again, ok, err := f.store.Lease(t.Context(), "worker", time.Hour)
	if err != nil || !ok || again.ID != old.ID {
		t.Fatalf("lease: %v %v %v", again.ID, ok, err)
	}
	again.State = domain.JobDone
	if err := f.store.Complete(t.Context(), again); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]string{
		"view=history":            old.ID + " " + newer.ID,
		"view=history&state=done": old.ID + " " + newer.ID,
	} {
		var jobs jobsView
		b.get("/api/v1/jobs?"+query, &jobs)
		var ids []string
		for _, job := range jobs.Jobs {
			ids = append(ids, job.ID)
		}
		if got := strings.Join(ids, " "); got != want {
			t.Errorf("%s = %q, want %q", query, got, want)
		}
	}
}

func TestJobTellsWhatHappenedAndWhatToDo(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	blocked := func(kind string) func(*domain.Job) {
		return func(job *domain.Job) {
			job.ErrorKind, job.ErrorMessage, job.Identifier = kind, "raw detail", "youtube-x"
		}
	}
	unverified := f.addJob(userID, watch("a"), domain.JobBlocked, blocked("access_unverified"))
	taken := f.addJob(userID, watch("b"), domain.JobBlocked, blocked("identifier_taken"))
	unproven := f.addJob(userID, watch("c"), domain.JobBlocked, blocked("item_ownership_unverified"))
	strange := f.addJob(userID, watch("d"), domain.JobFailed, blocked("something_new"))
	skipped := f.addJob(userID, watch("e"), domain.JobSkipped, func(job *domain.Job) {
		job.ErrorKind, job.ErrorMessage, job.ItemURL = "already_archived", "already archived", "https://archive.org/details/other"
	})
	odd := f.addJob(userID, watch("f"), domain.JobDone, func(job *domain.Job) { job.ItemURL = "javascript:alert(1)" })

	admin, user := f.login(adminID), f.login(userID)
	for _, test := range []struct {
		what string
		who  *browser
		job  domain.Job
		want body
	}{
		{"for an administrator", admin, unverified, body{
			"problem.key": "access_unverified", "problem.continues": false, "problem.detail": "raw detail", "item_url": nil,
			"problem.command": "yt2aorg archive '" + watch("a") + "'", "can_retry": true, "can_cancel": true,
		}},
		{"for a user", user, unverified, body{"problem.key": "access_unverified", "problem.command": nil, "problem.detail": nil}},
		{"item in the way", user, taken, body{"item_url": "https://archive.org/details/youtube-x"}},
		{"unproven item", user, unproven, body{"problem.key": "unproven_item", "item_url": "https://archive.org/details/youtube-x"}},
		{"unknown kind", user, strange, body{"problem.key": "generic", "item_url": nil}},
		{"skipped", admin, skipped, body{
			"problem.key": "already_archived", "problem.detail": nil, "can_retry": false, "item_url": "https://archive.org/details/other",
		}},
		{"address of another scheme", user, odd, body{"item_url": nil}},
	} {
		shows(t, test.what, test.who.get("/api/v1/jobs/"+test.job.ID, nil), test.want)
	}
}

func TestRetryAndCancel(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	failed := f.addJob(userID, watch("a"), domain.JobFailed)
	done := f.addJob(userID, watch("b"), domain.JobDone)
	b := f.login(userID)
	var job jobDetailView
	b.call("POST", "/api/v1/jobs/"+failed.ID+"/retry", nil, http.StatusOK, &job)
	if job.State != "queued" || job.Problem != nil {
		t.Errorf("retried job = %+v", job)
	}
	b.refused("POST", "/api/v1/jobs/"+failed.ID+"/retry", nil, http.StatusConflict, "job_not_retryable")
	b.call("POST", "/api/v1/jobs/"+failed.ID+"/cancel", nil, http.StatusOK, &job)
	if job.State != "cancelled" || job.CanCancel {
		t.Errorf("cancelled job = %+v", job)
	}
	b.refused("POST", "/api/v1/jobs/"+failed.ID+"/cancel", nil, http.StatusConflict, "job_not_cancellable")
	b.refused("POST", "/api/v1/jobs/"+done.ID+"/cancel", nil, http.StatusConflict, "job_not_cancellable")
	f.addJob(userID, watch("a"), domain.JobQueued)
	b.refused("POST", "/api/v1/jobs/"+failed.ID+"/retry", nil, http.StatusConflict, "job_replaced")
}

func TestJobShowsProgress(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	running := f.addJob(userID, watch("a"), domain.JobDownloading)
	entered, release := make(chan struct{}), make(chan struct{})
	run, err := f.hub.Runner(func(_ context.Context, _ domain.Job, _ func(app.Event)) (app.ArchiveJobRunner, error) {
		return runnerFunc(func(c context.Context) {
			ports.ReportProgress(c, ports.TransferProgress{
				Step: ports.StepDownload, File: "video\u202e.mp4", Done: 50, Total: 200, BytesPerSecond: 10, Left: 15 * time.Second,
			})
			close(entered)
			<-release
		}), nil
	})(t.Context(), running, nil)
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, _ = run.ArchiveMany(t.Context(), nil, app.Options{})
	}()
	<-entered
	b := f.login(userID)
	shows(t, "during the run", b.get("/api/v1/jobs/"+running.ID, nil), body{
		"progress.step": "download", "progress.file": "video.mp4", "progress.done_bytes": 50, "progress.total_bytes": 200,
		"progress.bytes_per_second": 10, "progress.seconds_left": 15, "live": nil,
	})
	close(release)
	<-finished
	shows(t, "after the run", b.get("/api/v1/jobs/"+running.ID, nil), body{"progress": nil})
}

func TestJobShowsTheRecording(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	live, err := f.store.Enqueue(t.Context(), domain.Job{URL: watch("live"), Kind: domain.JobLive, UserID: userID})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Date(2026, 12, 23, 10, 15, 0, 0, time.UTC)
	for sequence := 1; sequence <= 2; sequence++ {
		if err := f.store.SaveLiveSegment(t.Context(), domain.LiveSegment{
			JobID: live.ID, Sequence: sequence, Name: "part.mkv", Path: "/tmp/part.mkv", Size: 1,
			StartedAt: started.Add(time.Duration(sequence-1) * time.Hour), EndedAt: started.Add(3 * time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.store.MarkLiveSegmentUploaded(t.Context(), live.ID, 1, started); err != nil {
		t.Fatal(err)
	}
	shows(t, "recording", f.login(userID).get("/api/v1/jobs/"+live.ID, nil), body{
		"live.parts_uploaded": 1, "live.from_start": false, "live.first_captured_at": "2026-12-23T10:15:00Z",
	})
}

func TestTextFromASiteIsCleaned(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	title := "<script>alert(1)</script>\u202e\x00\n" + strings.Repeat("ő", 400)
	job, err := f.store.Enqueue(t.Context(), domain.Job{
		URL: watch("a"), UserID: userID, Options: domain.JobOptions{Title: title},
	})
	if err != nil {
		t.Fatal(err)
	}
	var view jobDetailView
	body := f.login(userID).get("/api/v1/jobs/"+job.ID, &view)
	if runes := []rune(*view.Title); len(runes) != 300 || strings.ContainsAny(*view.Title, "\x00\n\u202e") {
		t.Errorf("title = %q", *view.Title)
	}
	if strings.Contains(body, "<script>") {
		t.Error("the answer contains markup that is not escaped")
	}
}

// runnerFunc is a job that does what a test wants.
type runnerFunc func(context.Context)

func (r runnerFunc) ArchiveMany(ctx context.Context, _ []string, _ app.Options) (app.Report, error) {
	r(ctx)
	return app.Report{}, nil
}
