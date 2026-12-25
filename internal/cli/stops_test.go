package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// heldBySpam is a queue that a refusal by the spam check holds.
type heldBySpam struct {
	*fakeJobService
	by string
}

func (s heldBySpam) Outlook(context.Context) (domain.QueueOutlook, error) {
	return domain.QueueOutlook{SpamHold: s.by}, nil
}

// `jobs show` and `jobs list` name the cause, what helps and when it goes on for every
// reason, whatever state the job is in.
func TestJobCommandsExplainEveryReason(t *testing.T) {
	t.Parallel()
	labels := map[string][]string{
		"en": {"Cause: ", "When it goes on: ", "What you can do: "}, "hu": {"Ok: ", "Mikor folytatódik: ", "Mit tehet: "},
	}
	for _, lang := range i18n.Supported() {
		var jobs []domain.Job
		for _, kind := range app.ProblemKeys() {
			for _, state := range []domain.JobState{domain.JobQueued, domain.JobBlocked, domain.JobFailed} {
				jobs = append(jobs, domain.Job{ID: kind + "-" + string(state), URL: vURL, State: state, ErrorKind: kind,
					ErrorMessage: "RAW", NotBefore: time.Now().Add(time.Hour)})
			}
		}
		for _, job := range jobs {
			_, out, _ := runWith(t, queueDeps(lang, &fakeJobService{jobs: []domain.Job{job}}), "jobs", "show", job.ID)
			requireLines(t, lang, out, labels[lang][:2])
			if !strings.Contains(out, labels[lang][2]) && !strings.Contains(out, "hint: ") && !strings.Contains(out, "tipp: ") {
				t.Errorf("%s, %s: nothing about what helps:\n%s", lang, job.ID, out)
			}
		}
		_, out, errOut := runWith(t, queueDeps(lang, &fakeJobService{jobs: jobs}), "jobs", "list")
		if errOut != "" {
			t.Error(errOut)
		}
		for _, job := range jobs {
			u := &ui{lang: lang}
			var err error
			if u.bundle, err = i18n.Load(); err != nil {
				t.Fatal(err)
			}
			requireLines(t, lang, out, []string{"\n  " + job.ErrorKind + " (" + u.state(job.State) + "): " + u.stops().Cause(app.ProblemOf(job))})
		}
	}
}

func TestJobCommandsNameTheSpamHold(t *testing.T) {
	t.Parallel()
	job := domain.Job{ID: "next", URL: vURL, State: domain.JobQueued}
	for lang, want := range map[string][]string{
		"en": {"The queue is on hold", "(job-9)", "info@archive.org", "yt2aorg jobs cancel job-9"},
		"hu": {"A várólista áll", "(job-9)", "info@archive.org", "yt2aorg jobs cancel job-9"},
	} {
		service := heldBySpam{&fakeJobService{jobs: []domain.Job{job}}, "job-9"}
		for _, args := range [][]string{{"jobs", "list"}, {"jobs", "show", "next"}} {
			_, out, _ := runWith(t, queueDeps(lang, service), args...)
			requireLines(t, lang, out, want)
		}
	}
}

func TestJobCommandsNameAWaitingUpload(t *testing.T) {
	t.Parallel()
	job := domain.Job{ID: "busy", URL: vURL, State: domain.JobUploading, Options: domain.JobOptions{ArchiveBusyUntil: time.Now().Add(time.Hour)}}
	for _, args := range [][]string{{"jobs", "list"}, {"jobs", "show", "busy"}} {
		_, out, _ := runWith(t, queueDeps("en", &fakeJobService{jobs: []domain.Job{job}}), args...)
		requireLines(t, "en", out, []string{"archive.org is too busy to take uploads", "goes on by itself at"})
	}
}

// The last line for programs must not say that nothing waits when a block has left videos.
func TestArchiveJSONNamesTheEnd(t *testing.T) {
	t.Parallel()
	left := func(cause error) []app.Result {
		return []app.Result{
			{URL: vURL, Status: app.StatusBlocked, Err: cause},
			{URL: "https://example.test/2", Status: app.StatusBlocked, Err: fmt.Errorf("%w: %w", app.ErrNotAttempted, cause)},
		}
	}
	for name, tt := range map[string]struct {
		results              []app.Result
		status, reason, text string
		left                 int
	}{
		"bot check":    {left(domain.ErrBotCheck), "waits", "bot_check", "not a robot", 1},
		"rate limit":   {left(domain.ErrRateLimited), "waits", "rate_limited", "takes no more requests", 1},
		"full disk":    {left(domain.ErrDiskFull), "held", "disk_full", "disk", 1},
		"spam":         {left(domain.ErrArchiveSpam), "held", "archive_spam", "info@archive.org", 1},
		"keys":         {left(domain.ErrArchiveKeys), "held", "archive_keys", "archive.org/account/s3.php", 1},
		"collection":   {left(domain.ErrArchiveAccess), "refused", "archive_access", "--collection opensource_movies", 1},
		"data cap":     {left(domain.ErrDataCap)[:1], "waits", "data_cap", "data_cap.limit", 0},
		"one is gone":  {[]app.Result{{URL: vURL, Status: app.StatusBlocked, Err: domain.ErrUnavailable}}, "finished", "", "not archived: 1", 0},
		"all archived": {[]app.Result{{URL: vURL, Status: app.StatusDone}}, "finished", "", "Nothing waits", 0},
	} {
		var out bytes.Buffer
		bundle, err := i18n.Load()
		if err != nil {
			t.Fatal(err)
		}
		o := runOutput{u: &ui{bundle: bundle, lang: "en"}, out: &out, json: true}
		o.archived(app.Report{Results: tt.results}, false, nil, nil)
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		var end outputLine
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &end); err != nil {
			t.Fatal(err)
		}
		if end.Type != lineEnd || end.Status != tt.status || end.Reason != tt.reason || end.Left != tt.left || !strings.Contains(end.Text, tt.text) {
			t.Errorf("%s: %+v", name, end)
		}
		if tt.reason != "" && (end.Cause == "" || end.Action == "" || end.Next == "") {
			t.Errorf("%s: incomplete: %+v", name, end)
		}
	}
}

// Every result that is not archived has all three parts for other programs.
func TestJSONResultsAreComplete(t *testing.T) {
	t.Parallel()
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, cause := range []error{
		domain.ErrBotCheck, domain.ErrRateLimited, domain.ErrToolMissing, domain.ErrMembersOnly, domain.ErrUnavailable,
		domain.ErrArchiveSpam, domain.ErrNeedsSpace, domain.ErrDataCap, errors.New("anything else"),
	} {
		for _, job := range []*domain.Job{nil, {ID: "j", State: domain.JobQueued, NotBefore: time.Now().Add(time.Hour)}, {ID: "j", State: domain.JobBlocked}} {
			var out bytes.Buffer
			o := runOutput{u: &ui{bundle: bundle, lang: "hu"}, out: &out, json: true}
			o.result(app.Result{URL: vURL, Status: app.StatusBlocked, Err: cause}, job)
			var line outputLine
			if err := json.Unmarshal(out.Bytes(), &line); err != nil {
				t.Fatal(err)
			}
			if line.Cause == "" || line.Action == "" || line.Next == "" {
				t.Errorf("%v: %+v", cause, line)
			}
		}
	}
}

func TestArchiveSaysWhatHelpsAndThatNothingGoesOn(t *testing.T) {
	t.Parallel()
	for lang, want := range map[string][]string{
		"en": {"Cause: The video was removed", "What you can do: Open the link in a browser", "It does not go on by itself. Run the same command again"},
		"hu": {"Mit tehet: Nyissa meg a hivatkozást", "Magától nem folytatódik."},
	} {
		requireLines(t, lang, archiveOutput(t, lang, nil, app.Report{Results: []app.Result{
			{URL: vURL, Status: app.StatusBlocked, Err: domain.ErrUnavailable}}}), want)
	}
}

func TestArchiveSaysThatTheUploadWaits(t *testing.T) {
	t.Parallel()
	events := []app.Event{{Kind: app.EventArchiveBusy, URL: vURL, Identifier: "youtube-a", Wait: 10 * time.Minute}}
	requireLines(t, "en", archiveOutput(t, "en", events, app.Report{}), []string{"archive.org is too busy to take the upload of youtube-a", "goes on by itself"})
	requireLines(t, "hu", archiveOutput(t, "hu", events, app.Report{}), []string{"Az archive.org túlterhelt", "magától folytatódik"})
}

// The end of the server is no secret either.
func TestServeSaysWhyItEnded(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		stop bool
		err  error
		want string
	}{
		{true, nil, "The server has stopped because it was told to"},
		{false, errors.New("queue unavailable"), "The server has stopped because of the error below"},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		deps := Deps{Lang: "en",
			Paths: func() (config.Paths, error) { dir := t.TempDir(); return config.Paths{Config: dir, Data: dir}, nil },
			ServerStatus: func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
				return ServerStatus{Ready: true}, nil
			},
			Serve: func(context.Context, config.Config, config.Paths) error {
				if tt.stop {
					cancel()
				}
				return tt.err
			}}
		var out, errOut bytes.Buffer
		Execute(ctx, []string{"serve"}, &out, &errOut, testInfo, deps)
		cancel()
		requireLines(t, "en", out.String(), []string{tt.want, "in the queue again", "yt2aorg serve"})
	}
}

// A program that reads the output learns also about an end that nobody expected.
func TestJobsRunJSONEndsAlsoAfterATechnicalProblem(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	o := runOutput{u: &ui{bundle: bundle, lang: "en"}, out: &out, json: true}
	_ = o.refused(errors.New("database is locked"))
	if !strings.Contains(out.String(), `"type":"end"`) || !strings.Contains(out.String(), `"status":"failed"`) || !strings.Contains(out.String(), "database is locked") {
		t.Errorf("output = %s", out.String())
	}
	out.Reset()
	_, _ = o.refused(errIncomplete), o.refused(nil)
	if out.Len() != 0 {
		t.Errorf("output = %s", out.String())
	}
}
