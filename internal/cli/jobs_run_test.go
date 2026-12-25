package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// fakeQueue is a QueueRunner. talk is what happens during its run.
type fakeQueue struct {
	urls    []string
	opts    app.Options
	replace bool
	options QueueRunOptions
	planned app.QueuePlan
	filled  app.Filled
	fillErr error // also of a plan
	report  app.QueueReport
	runErr  error
	talk    func(QueueRunOptions)
	closed  bool
}

func (q *fakeQueue) Plan(_ context.Context, urls []string, opts app.Options) (app.QueuePlan, error) {
	q.urls, q.opts = urls, opts
	return q.planned, q.fillErr
}

func (q *fakeQueue) Fill(_ context.Context, urls []string, opts app.Options, replace bool) (app.Filled, error) {
	q.urls, q.opts, q.replace = urls, opts, replace
	return q.filled, q.fillErr
}

func (q *fakeQueue) Run(context.Context) (app.QueueReport, error) {
	if q.talk != nil {
		q.talk(q.options)
	}
	return q.report, q.runErr
}

func (q *fakeQueue) Close() error { q.closed = true; return nil }

func (q *fakeQueue) deps(t *testing.T) Deps {
	t.Helper()
	dir := t.TempDir()
	return Deps{
		Lang:  "en",
		Paths: func() (config.Paths, error) { return config.Paths{Config: dir, Data: dir}, nil },
		ServerStatus: func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
			return ServerStatus{Ready: true}, nil
		},
		NewQueueRun: func(_ context.Context, _ config.Config, _ config.Paths, options QueueRunOptions) (QueueRunner, error) {
			q.options = options
			return q, nil
		},
	}
}

func jsonLines(t *testing.T, out string) []outputLine {
	t.Helper()
	var lines []outputLine
	for text := range strings.Lines(out) {
		var line outputLine
		if err := json.Unmarshal([]byte(text), &line); err != nil {
			t.Fatalf("%q is no JSON: %v", text, err)
		}
		lines = append(lines, line)
	}
	return lines
}

func requireContains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("%q is missing in:\n%s", part, text)
		}
	}
}

func TestJobsRunPassesTheListOn(t *testing.T) {
	t.Parallel()
	q := &fakeQueue{filled: app.Filled{Queued: 2}, report: app.QueueReport{End: app.QueueFinished,
		Report: app.Report{Results: []app.Result{{Status: app.StatusDone}, {Status: app.StatusDone}}}}}
	list := filepath.Join(t.TempDir(), "links.txt")
	if err := os.WriteFile(list, []byte("# mine\n"+vURL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runWith(t, q.deps(t), "jobs", "run", "--batch-file", list, "--collection", "mine", "--limit", "5",
		"--comments", "all", "--chat", "messages", "--replace-waiting", "--backup", "/drive", "--max-wait", "10m")
	if code != ExitOK || errOut != "" {
		t.Fatalf("code %d, %s", code, errOut)
	}
	requireContains(t, out, "Videos to archive from these links: 2", "2 done", "Nothing waits any more.")
	if !slices.Equal(q.urls, []string{vURL}) || q.opts.Collection != "mine" || q.opts.Limit != 5 || q.opts.Comments.Mode != domain.CommentsAll ||
		q.opts.Chat != domain.ChatMessages || !q.replace || q.options.Backup != "/drive" || q.options.MaxWait != 10*time.Minute || !q.closed {
		t.Errorf("queue = %+v", q)
	}
}

func TestJobsRunWithoutLinksWorksOnTheQueue(t *testing.T) {
	t.Parallel()
	q := &fakeQueue{report: app.QueueReport{End: app.QueueFinished}}
	if code, out, _ := runWith(t, q.deps(t), "jobs", "run"); code != ExitOK || q.urls != nil || q.options.MaxWait != defaultMaxWait {
		t.Errorf("code %d, urls %v, %s", code, q.urls, out)
	}
}

func TestJobsRunPrintsJSON(t *testing.T) {
	t.Parallel()
	now := time.Now()
	video := app.Event{Kind: app.EventUploading, URL: vURL, Title: "A \x1b[31m<title>"}
	blocked := domain.Job{ID: "job-2", URL: vURL, State: domain.JobBlocked, ErrorKind: "item_ownership_unverified", Identifier: "youtube-x"}
	q := &fakeQueue{
		filled: app.Filled{Queued: 2, Report: app.Report{Results: []app.Result{{Status: app.StatusSkipped, Err: domain.ErrAlreadyArchived,
			Title: "Old", ItemURL: "https://archive.org/details/old"}}, Unseen: app.Unseen{Links: 1, Videos: 4}}},
		talk: func(o QueueRunOptions) {
			o.OnStep(app.QueueStep{Event: video, Number: 1, Total: 2})
			o.OnStep(app.QueueStep{Event: app.Event{Kind: app.EventDone}, Number: 1, Total: 2})
			o.OnStep(app.QueueStep{Event: app.Event{Kind: app.EventWarning, Detail: "no subtitles"}})
			o.OnOutcome(app.QueueOutcome{Job: domain.Job{ID: "job-1", State: domain.JobDone},
				Result: app.Result{Status: app.StatusDone, Title: "New", ItemURL: "https://archive.org/details/new",
					Warnings: []error{&app.ExtraWarning{Extra: app.ExtraChat, Gap: app.GapAll, Err: domain.ErrNeedsSpace}}}})
			o.OnOutcome(app.QueueOutcome{Job: blocked, Result: app.Result{Status: app.StatusBlocked, Err: domain.ErrItemOwnershipUnverified}})
			o.OnOutcome(app.QueueOutcome{Job: domain.Job{ID: "job-3", State: domain.JobQueued},
				Result: app.Result{Status: app.StatusBlocked, URL: vURL, Err: domain.ErrBotCheck}})
			o.OnWait(domain.Job{State: domain.JobQueued, ErrorKind: "upload_pending"}, 90*time.Second)
			o.OnWait(domain.Job{State: domain.JobUploading}, 2*time.Minute)
			o.OnWait(domain.Job{State: domain.JobQueued}, 30*time.Second)
			o.OnProblem(errors.New("drive is full"))
		},
		report: app.QueueReport{End: app.QueueWaits, Left: domain.QueueOutlook{Videos: 3, Streams: 1,
			Next: domain.Job{ErrorKind: "bot_check"}, NextAt: now.Add(80 * time.Minute)},
			Report: app.Report{Results: []app.Result{{Status: app.StatusDone}, {Status: app.StatusBlocked}}}},
	}
	code, out, _ := runWith(t, q.deps(t), "jobs", "run", "--json", "--collection", "mine", vURL)
	if code != ExitIncomplete {
		t.Errorf("code %d", code)
	}
	lines := jsonLines(t, out)
	var short []string
	for _, line := range lines {
		short = append(short, strings.Join([]string{line.Type, line.Status, line.Reason}, " "))
	}
	want := []string{
		"result skipped already_archived", "note  limit", "note  ", "step  ", "note  ", "result done ", "note  ",
		"result blocked item_ownership_unverified", "result later bot_check", "wait  upload_pending", "wait  ", "wait  ",
		"note  backup_failed", "end waits bot_check",
	}
	if !slices.Equal(short, want) {
		t.Errorf("lines:\n%s\nwant:\n%s", strings.Join(short, "\n"), strings.Join(want, "\n"))
	}
	if step := lines[3]; step.Text != "1/2  Uploading: A [31m<title>" || step.Step != "uploading" || step.Number != 1 {
		t.Errorf("step = %+v", step)
	}
	if line := lines[7]; line.Job != "job-2" || line.ItemURL != "https://archive.org/details/youtube-x" {
		t.Errorf("the item to look at is missing: %+v", line)
	}
	end := lines[len(lines)-1]
	requireContains(t, end.Text, "not a bot", "1 h 20 min", "Live streams in the queue: 1")
	if end.Left != 3 || end.WaitSeconds < 4700 || end.WaitSeconds > 4800 || lines[9].WaitSeconds != 90 || end.Counts["done"] != 1 || end.Counts["blocked"] != 1 {
		t.Errorf("end = %+v", end)
	}
}

func TestJobsRunNamesTheReasonForTheEnd(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		report app.QueueReport
		want   string
	}{
		{app.QueueReport{End: app.QueueHeld, Problem: "archive_keys"}, "rejected your access keys"},
		{app.QueueReport{End: app.QueueHeld, Problem: "cookies_file"}, "cookies file"},
		{app.QueueReport{End: app.QueueHeld, Problem: "disk_full"}, "disk of this computer is full"},
		{app.QueueReport{End: app.QueueWaits, Left: domain.QueueOutlook{Next: domain.Job{ErrorKind: "live_not_finished"}}}, "streams that have not ended"},
		{app.QueueReport{End: app.QueueRefused}, "another collection"},
		{app.QueueReport{End: app.QueueStopped}, "Stopped."},
		{app.QueueReport{End: app.QueueTakenOver}, "jobs restore"},
		{app.QueueReport{End: app.QueueWaits, Left: domain.QueueOutlook{NextAt: time.Now().Add(26 * time.Hour)}}, "26 h 00 min"},
	} {
		code, out, _ := runWith(t, (&fakeQueue{report: tt.report}).deps(t), "jobs", "run")
		if code != ExitIncomplete || !strings.Contains(out, tt.want) || strings.ContainsAny(out, "{}") {
			t.Errorf("%s: code %d, %q", tt.report.End, code, out)
		}
	}
}

func TestJobsRunReportsProblems(t *testing.T) {
	t.Parallel()
	broken := errors.New("broken")
	for name, tt := range map[string]struct {
		queue fakeQueue
		deps  func(*Deps)
		args  []string
		want  string
	}{
		"no collection": {queue: fakeQueue{fillErr: app.ErrCollectionRequired}, args: []string{vURL}, want: "--collection"},
		"lookup":        {queue: fakeQueue{fillErr: broken}, args: []string{vURL}, want: "broken"},
		"store":         {queue: fakeQueue{runErr: broken}, want: "broken"},
		"limit":         {args: []string{"--limit", "-1"}, want: "--limit"},
		"list":          {args: []string{"--batch-file", "/no/such/list"}, want: "batch file"},
		"sections":      {args: []string{"--sections", "nonsense", vURL}, want: "nonsense"},
		"status": {deps: func(d *Deps) {
			d.ServerStatus = func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
				return ServerStatus{}, broken
			}
		}, want: "broken"},
		"not ready": {deps: func(d *Deps) {
			d.ServerStatus = func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
				return ServerStatus{Checks: []CheckItem{{Name: "yt-dlp", Detail: "not found", Hint: "run setup"},
					{Name: "Deno", Optional: true, Detail: "no Deno"}}}, nil
			}
		}, want: "yt-dlp: not found\n  fix: run setup"},
		"open":      {deps: func(d *Deps) { d.NewQueueRun = failingQueue(broken) }, want: "broken"},
		"not wired": {deps: func(d *Deps) { d.NewQueueRun = nil }, want: "not available"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			deps := tt.queue.deps(t)
			if tt.deps != nil {
				tt.deps(&deps)
			}
			code, _, errOut := runWith(t, deps, append([]string{"jobs", "run"}, tt.args...)...)
			if code != ExitError || !strings.Contains(errOut, tt.want) || strings.Contains(errOut, "no Deno") {
				t.Errorf("code %d, %q; want %q", code, errOut, tt.want)
			}
		})
	}
}

func failingQueue(err error) func(context.Context, config.Config, config.Paths, QueueRunOptions) (QueueRunner, error) {
	return func(context.Context, config.Config, config.Paths, QueueRunOptions) (QueueRunner, error) {
		return nil, err
	}
}

// A link that leads nowhere is a failure even when everything else worked.
func TestJobsRunFailsForABrokenLink(t *testing.T) {
	t.Parallel()
	q := &fakeQueue{filled: app.Filled{Report: app.Report{Results: []app.Result{{Status: app.StatusFailed, URL: vURL, Err: app.ErrNoVideos}}}},
		report: app.QueueReport{End: app.QueueFinished}}
	code, out, _ := runWith(t, q.deps(t), "jobs", "run", vURL)
	if code != ExitIncomplete {
		t.Errorf("code %d", code)
	}
	requireContains(t, out, "Failed: "+vURL+" (no video found at this link)")
}

// People see the page of the item below its line.
func TestJobsRunPrintsForPeople(t *testing.T) {
	t.Parallel()
	const page = "https://archive.org/details/youtube-x"
	q := &fakeQueue{report: app.QueueReport{End: app.QueueFinished}, talk: func(o QueueRunOptions) {
		o.OnStep(app.QueueStep{Event: app.Event{Kind: app.EventUploading, Title: "Title\nof a video"}, Number: 1, Total: 1})
		o.OnOutcome(app.QueueOutcome{Job: domain.Job{State: domain.JobDone}, Result: app.Result{Status: app.StatusDone, Title: "One", ItemURL: page}})
		o.OnOutcome(app.QueueOutcome{Job: domain.Job{State: domain.JobBlocked}, Result: app.Result{Status: app.StatusBlocked, Title: "Two", Err: domain.ErrAgeRestricted}})
	}}
	_, out, _ := runWith(t, q.deps(t), "jobs", "run")
	requireContains(t, out, "1/1  Uploading: Title of a video\nArchived: One\n  "+page+"\nNot archived: Two (", "\n  hint: age-restricted")
}

func TestJobsRestore(t *testing.T) {
	t.Parallel()
	deps := (&fakeQueue{}).deps(t)
	if code, _, errOut := runWith(t, deps, "jobs", "restore", "/drive"); code != ExitError || !strings.Contains(errOut, "not available") {
		t.Errorf("not wired: %d, %s", code, errOut)
	}
	var restoreErr error
	restored := Restored{How: RestoredAll, SavedAt: time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC), Uploads: 2,
		Stats: domain.JobStats{ByState: map[domain.JobState]int64{
			domain.JobQueued: 4, domain.JobUploading: 1, domain.JobDone: 2, domain.JobSkipped: 1, domain.JobBlocked: 1, domain.JobCancelled: 9,
		}}}
	deps.RestoreQueue = func(_ context.Context, _ config.Config, _ config.Paths, options RestoreOptions) (Restored, error) {
		if options.Dir != "/drive" {
			t.Errorf("dir = %q", options.Dir)
		}
		options.OnWait(3 * time.Minute)
		return restored, restoreErr
	}
	for how, want := range map[RestoreHow]string{
		RestoredAll:     "Queue restored from the copy of 2026-12-23 12:00 UTC: 5 waiting, 3 finished, 1 not archived.",
		RestoredUploads: "cut off: 2.",
		RestoredOwn:     "is the one of this computer",
		RestoredNothing: "no copy in this directory yet",
	} {
		restored.How = how
		code, out, _ := runWith(t, deps, "jobs", "restore", "/drive")
		if code != ExitOK || strings.ContainsAny(out, "{}") {
			t.Errorf("%s: code %d, %s", how, code, out)
		}
		requireContains(t, out, "It takes 3 min to find out.", want)
	}
	restored.How = RestoredNothing
	code, out, _ := runWith(t, deps, "jobs", "restore", "--json", "/drive")
	lines := jsonLines(t, out)
	if code != ExitOK || len(lines) != 2 || lines[0].Type != lineWait || lines[0].WaitSeconds != 180 || lines[1].Status != "nothing" {
		t.Errorf("code %d, lines %+v", code, lines)
	}
	restoreErr = errors.New("no copy")
	if code, _, errOut := runWith(t, deps, "jobs", "restore", "/drive"); code != ExitError || !strings.Contains(errOut, "no copy") {
		t.Errorf("code %d, %s", code, errOut)
	}
}

func TestArchivePlanTellsTheSums(t *testing.T) {
	h := newHarness(t)
	h.runner.reports[vURL] = app.Report{Results: []app.Result{
		{Status: app.StatusPlanned, Title: "One", Identifier: "youtube-1", Duration: 3 * time.Hour, Size: 2_000_000_000},
		{Status: app.StatusPlanned, Title: "Two", Identifier: "youtube-2", Duration: 45 * time.Second},
		{Status: app.StatusSkipped, Err: domain.ErrAlreadyArchived, Title: "Old", ItemURL: "https://archive.org/details/old"},
	}}
	if code := h.run("archive", "--dry-run", "--limit", "2", vURL); code != ExitOK || h.runner.opts[0].Limit != 2 {
		t.Fatalf("code %d, options %+v", code, h.runner.opts)
	}
	requireContains(t, h.stdout.String(), "Plan: 2 videos, 3 h 01 min long, about 2.0 GB", "of 1 of them")

	h.stdout.Reset()
	if code := h.run("archive", "--dry-run", "--json", vURL); code != ExitOK {
		t.Fatalf("code %d", code)
	}
	lines := jsonLines(t, h.stdout.String())
	end := lines[len(lines)-1]
	if want := (planTotals{Videos: 2, Seconds: 10845, Bytes: 2_000_000_000, UnknownSize: 1}); end.Plan == nil || *end.Plan != want {
		t.Errorf("plan = %+v, want %+v", end.Plan, want)
	}
	if lines[0].Type != lineStep || lines[1].Text != "Would be archived: One (3 h 00 min, 2.0 GB)" || lines[2].Text != "Would be archived: Two (45 s, ?)" {
		t.Errorf("lines = %+v", lines)
	}

	h.runner.err = errors.New("stopped")
	h.stdout.Reset()
	if code := h.run("archive", "--dry-run", "--json", vURL); code != ExitError || strings.Contains(h.stdout.String(), `"type":"end"`) {
		t.Errorf("code %d for a run that broke off:\n%s", code, h.stdout.String())
	}
	h.runner.err = nil

	h.stdout.Reset()
	h.run("archive", "--json", vURL)
	lines = jsonLines(t, h.stdout.String())
	if end := lines[len(lines)-1]; end.Status != "finished" || end.Counts["skipped"] != 1 || end.Plan != nil {
		t.Errorf("end of an archive run = %+v", end)
	}
}

// The size of videos that were not looked at is worked out from those that were, and the
// plan says so. Everything about a plan comes before the last line, which programs wait
// for.
func TestPlanFromTheListingTellsTheSums(t *testing.T) {
	t.Parallel()
	report := app.Report{FromListing: 3, Taken: 4, Results: []app.Result{
		{Status: app.StatusPlanned, Title: "One", Duration: 1000 * time.Second, Size: 2_000_000_000},
		{Status: app.StatusPlanned, Title: "Two", Listed: true, Duration: 500 * time.Second},
		{Status: app.StatusPlanned, Title: "Three", Listed: true},
		{Status: app.StatusPlanned, Title: "Four", Listed: true, Duration: 100 * time.Second},
	}}
	want := planTotals{Videos: 4, Seconds: 1600, Bytes: 3_200_000_000, UnknownLength: 1, UnknownSize: 1, FromListing: 3, GuessedSize: 2, Taken: 4}
	for _, command := range [][]string{{"archive", "--dry-run", vURL}, {"jobs", "run", "--dry-run", vURL}} {
		q := &fakeQueue{planned: app.QueuePlan{Report: report}}
		deps := q.deps(t)
		deps.NewRunner = func(context.Context, config.Config, config.Paths, bool, func(app.Event)) (Runner, error) {
			return planRunner{report}, nil
		}
		code, out, errOut := runWith(t, deps, append(command, "--json")...)
		if code != ExitOK {
			t.Fatalf("%v: code %d, %s", command, code, errOut)
		}
		lines := jsonLines(t, out)
		if end := lines[len(lines)-1]; end.Plan == nil || *end.Plan != want {
			t.Errorf("%v: plan = %+v, want %+v", command, end.Plan, want)
		}
		requireContains(t, out, "3 videos were planned from the listing only", "To archive several videos, add --collection")
		_, out, _ = runWith(t, deps, command...)
		requireContains(t, out, "Plan: 4 videos, 27 min long, about 3.2 GB", "length or size of 1 of them", "The size of 2 of them is only estimated",
			"3 videos were planned from the listing only", "--plan-details")
	}
}

type planRunner struct{ report app.Report }

func (r planRunner) ArchiveMany(context.Context, []string, app.Options) (app.Report, error) {
	return r.report, nil
}

func TestJobsRunTakesPlanDetails(t *testing.T) {
	t.Parallel()
	q := &fakeQueue{}
	if code, _, errOut := runWith(t, q.deps(t), "jobs", "run", "--dry-run", "--plan-details", vURL); code != ExitOK || !q.opts.PlanDetails {
		t.Errorf("code %d, %s, options %+v", code, errOut, q.opts)
	}
	if code, _, errOut := runWith(t, q.deps(t), "jobs", "run", "--plan-details", vURL); code != ExitError || !strings.Contains(errOut, "--dry-run") {
		t.Errorf("without --dry-run: code %d, %s", code, errOut)
	}
}

// Twitch channels have sections of their own, and a trial with something that Twitch
// deletes needs a warning.
func TestJobsRunKnowsTwitch(t *testing.T) {
	t.Parallel()
	q := &fakeQueue{report: app.QueueReport{End: app.QueueFinished}}
	code, out, errOut := runWith(t, q.deps(t), "jobs", "run", "--sections", "highlights", "--collection", "test_collection", "twitch.tv/ExampleStreamer", twitchVideo)
	if code != ExitOK || !slices.Equal(q.urls, []string{twitchChannelURL + "/videos?filter=highlights&sort=time", twitchVideo}) {
		t.Errorf("code %d, %s, urls %q", code, errOut, q.urls)
	}
	requireContains(t, out, "the video exists nowhere")
}

// Whoever has no login yet learns which command saves one, also after the end.
func TestJobsRunSaysHowToAddALogin(t *testing.T) {
	t.Parallel()
	needed := &domain.SessionNeededError{Site: "youtube.com", Need: domain.SessionNeed{AgeVerified: true}, Cause: domain.ErrAgeRestricted}
	q := &fakeQueue{report: app.QueueReport{End: app.QueueFinished, Left: domain.QueueOutlook{NeedSession: 2}}, talk: func(o QueueRunOptions) {
		for _, user := range []int64{0, 7} {
			o.OnOutcome(app.QueueOutcome{Job: domain.Job{ID: "1", URL: vURL, UserID: user, State: domain.JobNeedsSession, ErrorKind: "session_age"},
				Result: app.Result{Status: app.StatusBlocked, URL: vURL, Title: "V", Err: needed}})
		}
	}}
	_, out, _ := runWith(t, q.deps(t), "jobs", "run")
	requireContains(t, out, "Not archived: V (the site shows it only to signed-in adults", "yt2aorg sessions add cookies.txt --site youtube.com --age-verified\n",
		"--age-verified --user 7\n", "Videos that wait for a login: 2.")
	if strings.ContainsAny(out, "{}") {
		t.Errorf("a placeholder is left:\n%s", out)
	}
	_, out, _ = runWith(t, q.deps(t), "jobs", "run", "--json")
	if lines := jsonLines(t, out); lines[len(lines)-1].NeedLogin != 2 || lines[0].Reason != "session_age" || lines[0].Status != "blocked" {
		t.Errorf("lines = %+v", lines)
	}
}

// A copy that another computer uses, or that is broken, needs an answer of the
// user, and so does a missing collection. A program has to tell these cases apart.
func TestJobsRunAndRestoreExplainWhyTheyCannot(t *testing.T) {
	t.Parallel()
	for status, tt := range map[string]struct {
		err  error
		want string
	}{
		"copy_in_use":      {domain.ErrQueueCopyInUse, "still works with this copy"},
		"copy_taken_over":  {domain.ErrQueueCopyTakenOver, "Run yt2aorg jobs restore"},
		"copy_too_new":     {domain.ErrQueueCopyTooNew, "newer version of yt2aorg"},
		"copy_damaged":     {domain.ErrQueueCopyDamaged, "damaged"},
		"no_collection":    {app.ErrCollectionRequired, "test_collection       for a try"},
		"copy_unreachable": {domain.ErrQueueCopyUnreachable, "cannot be used, so nothing was archived"},
	} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			deps := (&fakeQueue{}).deps(t)
			deps.NewQueueRun = failingQueue(fmt.Errorf("open: %w", tt.err))
			deps.RestoreQueue = func(context.Context, config.Config, config.Paths, RestoreOptions) (Restored, error) {
				return Restored{}, fmt.Errorf("read: %w", tt.err)
			}
			for _, args := range [][]string{{"jobs", "run", "--backup", "/drive"}, {"jobs", "restore", "/drive"}} {
				if code, out, errOut := runWith(t, deps, args...); code != ExitError || out != "" || !strings.Contains(errOut, tt.want) {
					t.Errorf("%v: code %d, %q, %q", args, code, out, errOut)
				}
				_, out, _ := runWith(t, deps, append(args, "--json")...)
				if lines := jsonLines(t, out); len(lines) != 1 || lines[0].Type != lineEnd || lines[0].Status != status || !strings.Contains(lines[0].Text, tt.want) {
					t.Errorf("%v: lines %+v", args, lines)
				}
			}
		})
	}
}

// plannedQueue is a queue with a plan that has something of everything, on a
// computer without keys.
func plannedQueue(t *testing.T) (*fakeQueue, Deps) {
	t.Helper()
	q := &fakeQueue{planned: app.QueuePlan{
		Report: app.Report{Lists: 1, Taken: 4, Unseen: app.Unseen{Videos: 3}, Results: []app.Result{
			{Status: app.StatusPlanned, Title: "One", Duration: time.Hour, Size: 2_000_000_000},
			{Status: app.StatusUnfinished, Identifier: "youtube-cut", ItemURL: "https://archive.org/details/youtube-cut"},
			{Status: app.StatusSkipped, Title: "Tried", Err: domain.ErrAlreadyArchived, ItemURL: "https://archive.org/details/tried",
				Collections: []string{"test_collection"}},
			{Status: app.StatusFailed, Title: "Huge", Err: fmt.Errorf("%w: need 9 bytes, 1 free", domain.ErrNeedsSpace)},
		}},
		Closed: app.ClosedLinks{Count: 2, Until: time.Now().Add(80*time.Minute + time.Second)},
	}}
	deps := q.deps(t)
	deps.ServerStatus = func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
		return ServerStatus{}, errors.New("a plan needs nothing of this")
	}
	return q, deps
}

func TestJobsRunPlansWithoutKeys(t *testing.T) {
	t.Parallel()
	q, deps := plannedQueue(t)
	code, out, errOut := runWith(t, deps, "jobs", "run", "--dry-run", "--limit", "4", vURL, "https://www.youtube.com/watch?v=short")
	if code != ExitIncomplete || errOut != "" || q.opts.Limit != 4 || !slices.Equal(q.urls, []string{vURL}) || !q.closed {
		t.Fatalf("code %d, %q, queue %+v", code, errOut, q)
	}
	requireContains(t, out, "Failed: https://www.youtube.com/watch?v=short (there is no video behind this link",
		"Would be archived: One (1 h 00 min, 2.0 GB)", "will be finished: youtube-cut", "only in test_collection", "Failed: Huge (it needs more free disk space",
		"left alone for another 1 h 20 min. Not looked at because of that: 2.", "Plan: 1 videos, 1 h 00 min long", "will be finished: 1.")

	q.planned = app.QueuePlan{}
	if code, out, _ := runWith(t, deps, "jobs", "run", "--dry-run"); code != ExitOK || !strings.Contains(out, "no new video") {
		t.Errorf("an empty plan: code %d, %s", code, out)
	}
	q.fillErr = app.ErrCollectionRequired
	if code, _, errOut := runWith(t, deps, "jobs", "run", "--dry-run", vURL); code != ExitError || !strings.Contains(errOut, "--collection") {
		t.Errorf("no collection: code %d, %s", code, errOut)
	}
}

func TestJobsRunPlansForPrograms(t *testing.T) {
	t.Parallel()
	_, deps := plannedQueue(t)
	_, out, _ := runWith(t, deps, "jobs", "run", "--dry-run", "--json", vURL, "ftp://x.example/")
	lines := jsonLines(t, out)
	end := lines[len(lines)-1]
	if want := (planTotals{Videos: 1, Seconds: 3600, Bytes: 2_000_000_000, Unfinished: 1, TooLarge: 1, Lists: 1, Taken: 4}); end.Plan == nil || *end.Plan != want {
		t.Errorf("plan = %+v, want %+v", end.Plan, want)
	}
	if end.Status != "planned" || end.Reason != "bot_check" || end.WaitSeconds < 4700 || end.Counts["failed"] != 2 {
		t.Errorf("end = %+v", end)
	}
	if first := lines[0]; first.Reason != "unsupported_url" || first.Detail == "" || first.URL != "ftp://x.example/" {
		t.Errorf("the broken link: %+v", first)
	}
}

// One mistake in a pasted list must not keep the other videos from being
// archived.
func TestJobsRunSkipsBrokenLinks(t *testing.T) {
	t.Parallel()
	q := &fakeQueue{report: app.QueueReport{End: app.QueueFinished}}
	code, out, _ := runWith(t, q.deps(t), "jobs", "run", "https://www.youtube.com/watch?v=short", vURL)
	if code != ExitIncomplete || !slices.Equal(q.urls, []string{vURL}) {
		t.Errorf("code %d, urls %v", code, q.urls)
	}
	requireContains(t, out, "Failed: https://www.youtube.com/watch?v=short")
	q = &fakeQueue{report: app.QueueReport{End: app.QueueFinished}}
	if code, _, _ := runWith(t, q.deps(t), "jobs", "run", "--replace-waiting", "ftp://x.example/"); code != ExitIncomplete || q.urls != nil {
		t.Errorf("code %d; a list without any link was filled in: %v", code, q.urls)
	}
}

// The totals at the end hold every link of the command: also those that are no links and those
// that needed no job. A section that a channel does not have is no video.
func TestJobsRunCountsWhatNeededNoJob(t *testing.T) {
	t.Parallel()
	q := &fakeQueue{
		filled: app.Filled{Queued: 1, Report: app.Report{Results: []app.Result{
			{Status: app.StatusSkipped, Err: domain.ErrAlreadyArchived},
			{Status: app.StatusFailed, Err: domain.ErrUnavailable},
			{Status: app.StatusSkipped, Err: domain.ErrSectionMissing},
		}}},
		report: app.QueueReport{End: app.QueueFinished, Report: app.Report{Results: []app.Result{{Status: app.StatusDone}}}},
	}
	code, out, _ := runWith(t, q.deps(t), "jobs", "run", "--collection", "mine", "ftp://x.example/", vURL)
	if code != ExitIncomplete {
		t.Errorf("code %d", code)
	}
	requireContains(t, out, "1 done, 0 planned, 1 skipped, 0 blocked, 2 failed")
}

// The reason is for people. The technical message has a field of its own.
func TestJobsRunTranslatesReasons(t *testing.T) {
	t.Parallel()
	technical := errors.New("yt-dlp exited with status 1: HTTPSConnection(host='x')")
	q := &fakeQueue{report: app.QueueReport{End: app.QueueFinished}, talk: func(o QueueRunOptions) {
		for _, err := range []error{technical, fmt.Errorf("read metadata: %w: [youtube] x", domain.ErrUnavailable), app.ErrLiveNotFinished} {
			o.OnOutcome(app.QueueOutcome{Job: domain.Job{State: domain.JobFailed, ErrorMessage: "english"}, Result: app.Result{Status: app.StatusFailed, Title: "V", Err: err}})
		}
	}}
	_, out, _ := runWith(t, q.deps(t), "--lang", "hu", "jobs", "run", "--json")
	lines := jsonLines(t, out)
	for i, want := range []string{"Sikertelen: V (műszaki hiba)", "Sikertelen: V (a videót eltávolították", "Sikertelen: V (az adás még nem ért véget"} {
		if !strings.HasPrefix(lines[i].Text, want) || strings.Contains(lines[i].Text, "yt") || lines[i].Detail == "" {
			t.Errorf("line %+v, want %q", lines[i], want)
		}
	}
	_, out, _ = runWith(t, q.deps(t), "jobs", "run")
	requireContains(t, out, "Failed: V ("+technical.Error()+")")
}

func TestJobsRunNamesWhatIsMissing(t *testing.T) {
	t.Parallel()
	deps := (&fakeQueue{}).deps(t)
	deps.ServerStatus = func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
		return ServerStatus{Checks: []CheckItem{{Name: "ffmpeg", OK: true}, {Name: "work directory", Detail: "full"}}}, nil
	}
	code, out, _ := runWith(t, deps, "jobs", "run", "--json")
	lines := jsonLines(t, out)
	if code != ExitError || len(lines) != 1 || lines[0].Status != "not_ready" || lines[0].Reason != "work directory" {
		t.Errorf("code %d, lines %+v", code, lines)
	}
}
