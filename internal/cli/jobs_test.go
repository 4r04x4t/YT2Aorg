package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type fakeJobService struct {
	jobs      []domain.Job
	filter    domain.JobFilter
	page      domain.JobPage
	shown     string
	retried   string
	retryAt   time.Time
	cancelled string
	closed    bool
	errList   error
	errGet    error
	errRetry  error
	errCancel error
	errClose  error
	added     []domain.Job
	addURLs   []string
	addOpts   app.Options
}

func (f *fakeJobService) Add(_ context.Context, urls []string, options app.Options) ([]domain.Job, error) {
	f.addURLs = append([]string(nil), urls...)
	f.addOpts = options
	if f.added != nil {
		return append([]domain.Job(nil), f.added...), nil
	}
	return []domain.Job{{ID: "job-added", URL: urls[0]}}, nil
}

func (f *fakeJobService) List(_ context.Context, filter domain.JobFilter, page domain.JobPage) ([]domain.Job, error) {
	f.filter = filter
	f.page = page
	return append([]domain.Job(nil), f.jobs...), f.errList
}

func (f *fakeJobService) Get(_ context.Context, id string) (domain.Job, error) {
	f.shown = id
	for _, job := range f.jobs {
		if job.ID == id {
			return job, f.errGet
		}
	}
	return domain.Job{}, f.errGet
}

func (f *fakeJobService) Retry(_ context.Context, id string, retryAt time.Time) error {
	f.retried = id
	f.retryAt = retryAt
	return f.errRetry
}

func (f *fakeJobService) Cancel(_ context.Context, id string) error {
	f.cancelled = id
	return f.errCancel
}

func (f *fakeJobService) Close() error {
	f.closed = true
	return f.errClose
}

func TestJobsListFiltersAndSanitizesOutput(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	service := &fakeJobService{jobs: []domain.Job{{
		ID: "job-1", URL: "https://example.test/a\u001b[31m", State: domain.JobQueued,
		Attempts: 2, NotBefore: now, CreatedAt: now,
	}}}
	deps := Deps{
		Lang: "en",
		NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
			return service, nil
		},
	}
	code, out, errOut := runWith(t, deps,
		"jobs", "list", "--state", "queued,blocked", "--user", "7", "--limit", "12", "--offset", "3", "--query", "example")
	if code != ExitOK || errOut != "" {
		t.Fatalf("code=%d stderr=%s", code, errOut)
	}
	for _, want := range []string{"job-1", "queued", "https://example.test/a", "Attempts", "No jobs"}[:4] {
		if !strings.Contains(out, want) {
			t.Errorf("output %q does not contain %q", out, want)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Fatalf("output contains terminal controls: %q", out)
	}
	if len(service.filter.States) != 2 || service.filter.States[0] != domain.JobQueued ||
		service.filter.States[1] != domain.JobBlocked || service.filter.UserID != 7 ||
		service.filter.Query != "example" || service.page.Limit != 12 || service.page.Offset != 3 {
		t.Fatalf("filter=%+v page=%+v", service.filter, service.page)
	}
	if !service.closed {
		t.Fatal("job service was not closed")
	}
}

func TestJobsAddUsesArchiveLinkRules(t *testing.T) {
	t.Parallel()

	service := &fakeJobService{}
	deps := Deps{
		Lang: "en",
		NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
			return service, nil
		},
	}
	channel := "https://www.youtube.com/@invented"
	code, out, errOut := runWith(t, deps,
		"jobs", "add", channel,
		"--collection", "preservation",
		"--sections", "videos,streams",
		"--proxy", "socks5://203.0.113.2:1080",
	)
	if code != ExitOK || !strings.Contains(out, "Queued 1 job(s).") {
		t.Fatalf("code=%d out=%q stderr=%q", code, out, errOut)
	}
	if len(service.addURLs) != 2 ||
		service.addURLs[0] != "https://www.youtube.com/@invented/videos" ||
		service.addURLs[1] != "https://www.youtube.com/@invented/streams" {
		t.Fatalf("URLs = %v", service.addURLs)
	}
	if service.addOpts.Collection != "preservation" ||
		service.addOpts.Fetch.Proxy != "socks5://203.0.113.2:1080" {
		t.Fatalf("options = %+v", service.addOpts)
	}
}

func jobsDeps(lang string, service *fakeJobService) Deps {
	return Deps{
		Lang: lang,
		NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
			return service, nil
		},
	}
}

func TestJobsAddTellsWhatHappenedToEveryLink(t *testing.T) {
	t.Parallel()

	due := time.Date(2026, time.December, 24, 18, 0, 0, 0, time.UTC)
	service := &fakeJobService{added: []domain.Job{
		{ID: "new", URL: "https://example.test/new", State: domain.JobQueued, Kind: domain.JobVideo},
		{ID: "live", URL: "https://example.test/live", State: domain.JobQueued, Kind: domain.JobLive},
		{ID: "later", URL: "https://example.test/later", State: domain.JobQueued, Kind: domain.JobLive, NotBefore: due},
		{ID: "waiting", URL: "https://example.test/waiting", State: domain.JobQueued, NotBefore: due, Existing: true},
		{ID: "active", URL: "https://example.test/active", State: domain.JobUploading, Existing: true},
		{ID: "stuck", URL: "https://example.test/stuck", State: domain.JobBlocked, Existing: true,
			ErrorKind: "needs_space", ErrorMessage: "not enough free disk space\x1b[31m"},
	}}
	for lang, want := range map[string][]string{
		"en": {
			"Queued 3 job(s).",
			"Live stream: job live records https://example.test/live",
			"Scheduled stream: job later records https://example.test/later from 2026-12-24T18:00:00Z",
			"Already queued as job waiting (next run: 2026-12-24T18:00:00Z): https://example.test/waiting",
			"Already running as job active (uploading): https://example.test/active",
			"Not queued: https://example.test/stuck already has job stuck, which is blocked",
			"Reason: not enough free disk space",
			"yt2aorg jobs retry stuck",
		},
		"hu": {
			"3 feladat sorba állítva.",
			"Már sorban áll, waiting feladat",
			"Már fut, active feladat (uploading)",
			"Nem került sorba: a(z) https://example.test/stuck",
			"yt2aorg jobs retry stuck",
		},
	} {
		code, out, errOut := runWith(t, jobsDeps(lang, service), "jobs", "add", "https://example.test/list", "--collection", "c")
		if code != ExitOK || errOut != "" {
			t.Fatalf("%s: code=%d stderr=%q", lang, code, errOut)
		}
		for _, line := range want {
			if !strings.Contains(out, line) {
				t.Errorf("%s: output lacks %q:\n%s", lang, line, out)
			}
		}
		if strings.Contains(out, "\x1b") {
			t.Errorf("%s: output contains terminal controls: %q", lang, out)
		}
	}
}

func TestJobsExplainBlockedJobsInTheUsersLanguage(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		lang, kind, message string
		state               domain.JobState
		// showOnly is set where `jobs add` has nothing to say about the reason.
		showOnly       bool
		want, unwanted string
	}{
		{lang: "en", kind: "stream_not_started", message: "raw", want: "retry the job if it still takes place", unwanted: "raw"},
		{lang: "hu", kind: "stream_not_started", message: "raw", want: "24 órán belül sem kezdődött el", unwanted: "raw"},
		{lang: "en", kind: "live_not_finished", message: "raw", want: "when the video can be watched", unwanted: "raw"},
		{lang: "hu", kind: "live_not_finished", message: "raw", want: "48 órán belül nem tette közzé", unwanted: "raw"},
		{lang: "en", kind: "data_cap", want: "more than the whole data cap of 5.0 GB per period (about 6.0 GB)",
			message: "data cap reached: the video needs about 6000000000 bytes for its download and upload, the whole cap is 5000000000 bytes per period"},
		{lang: "hu", kind: "data_cap", want: "emelje meg a data_cap.limit értékét", unwanted: "whole cap",
			message: "data cap reached: the video needs about 6000000000 bytes for its download and upload, the whole cap is 5000000000 bytes per period"},
		{lang: "hu", kind: "data_cap", message: "data cap reached: need 9 bytes, 1 left", want: "need 9 bytes"},
		{lang: "hu", kind: "needs_space", message: "disk is full", want: "disk is full"},
		{lang: "hu", kind: "live_not_finished", state: domain.JobQueued, showOnly: true,
			message: "network unreachable", want: "network unreachable"},
		{lang: "en", kind: "item_ownership_unverified", message: "raw", unwanted: "raw",
			want: "look at the item on archive.org, then run: yt2aorg jobs retry job-1"},
		{lang: "en", kind: "item_ownership_unverified", want: "https://archive.org/details/youtube-x"},
		{lang: "hu", kind: "item_ownership_unverified", message: "raw", unwanted: "raw",
			want: "nézze meg az elemet az archive.org-on, majd futtassa: yt2aorg jobs retry job-1"},
		{lang: "en", kind: "archive_busy", state: domain.JobQueued, message: "raw", unwanted: "raw",
			want: "archive.org is too busy to take uploads right now; the job waits and tries again by itself"},
		{lang: "hu", kind: "archive_busy", state: domain.JobQueued, message: "raw", unwanted: "raw",
			want: "az archive.org most túl leterhelt a feltöltésekhez; a feladat vár, és magától újrapróbálja"},
		// The archive stopped an upload that had begun: the job cannot promise
		// to go on by itself, and it names the item and what the owner does then.
		{lang: "en", kind: "archive_busy_partial", state: domain.JobQueued, message: "raw", unwanted: "raw",
			want: "its item may be unfinished: https://archive.org/details/youtube-x; the job checks again by itself, " +
				"but the server never continues an upload into an existing item on its own"},
		{lang: "en", kind: "archive_busy_partial", state: domain.JobQueued, unwanted: "tries again by itself",
			want: "look at the item on archive.org, then run: yt2aorg jobs retry job-1"},
		{lang: "hu", kind: "archive_busy_partial", state: domain.JobQueued, message: "raw", unwanted: "raw",
			want: "az elem hiányos maradhatott: https://archive.org/details/youtube-x"},
		{lang: "hu", kind: "archive_busy_partial", state: domain.JobQueued, unwanted: "magától újrapróbálja",
			want: "nézze meg az elemet az archive.org-on, majd futtassa: yt2aorg jobs retry job-1"},
		// The archive's own words stay in the text: it wants them sent back.
		{lang: "en", kind: "archive_spam", message: "HTTP 503 (it appears to be spam)",
			want: "refused this upload: HTTP 503 (it appears to be spam); trying again does not help"},
		{lang: "hu", kind: "archive_spam", message: "HTTP 503 (it appears to be spam)",
			want: "elutasította ezt a feltöltést: HTTP 503 (it appears to be spam); az újrapróbálás nem segít"},
		{lang: "en", kind: "archive_refused", message: "HTTP 503 (why)",
			want: "although it has room for others: HTTP 503 (why); the job does not try again by itself"},
		{lang: "hu", kind: "archive_refused", message: "HTTP 503 (why)", want: "HTTP 503 (why); a feladat magától nem próbálja újra"},
		// A job that was cancelled while it waited does not try again.
		{lang: "en", kind: "archive_busy", state: domain.JobCancelled, showOnly: true,
			message: "upload: too busy", want: "upload: too busy"},
	} {
		t.Run(tt.lang+" "+tt.kind, func(t *testing.T) {
			t.Parallel()
			job := domain.Job{ID: "job-1", URL: "https://example.test/a", State: domain.JobBlocked, Existing: true,
				Identifier: "youtube-x", ErrorKind: tt.kind, ErrorMessage: tt.message}
			commands := [][]string{{"show", "job-1"}, {"add", job.URL}}
			if tt.state != "" {
				job.State = tt.state
			}
			if tt.showOnly {
				commands = commands[:1]
			}
			service := &fakeJobService{jobs: []domain.Job{job}, added: []domain.Job{job}}
			for _, command := range commands {
				code, out, errOut := runWith(t, jobsDeps(tt.lang, service), append([]string{"jobs"}, command...)...)
				if code != ExitOK || !strings.Contains(out, tt.want) || (tt.unwanted != "" && strings.Contains(out, tt.unwanted)) {
					t.Errorf("%v: code=%d stderr=%q, output must contain %q and not %q:\n%s",
						command, code, errOut, tt.want, tt.unwanted, out)
				}
			}
		})
	}
}

// The list is where the owner looks first, so it names why a job waits or
// stopped; the words are in `jobs show`.
func TestJobsListNamesTheKindOfEveryProblem(t *testing.T) {
	t.Parallel()

	due := time.Date(2026, time.December, 25, 10, 0, 0, 0, time.UTC)
	service := &fakeJobService{jobs: []domain.Job{
		{ID: "busy", URL: "https://example.test/a", State: domain.JobQueued, NotBefore: due, ErrorKind: "archive_busy"},
		{ID: "stuck", URL: "https://example.test/b", State: domain.JobBlocked, ErrorKind: "item_ownership_unverified\x1b[31m"},
		{ID: "fine", URL: "https://example.test/c", State: domain.JobDone},
		{ID: "again", URL: "https://example.test/d", State: domain.JobUploading, ErrorKind: "archive_busy"},
	}}
	for lang, header := range map[string]string{"en": "URL\tReason", "hu": "URL\tIndok"} {
		code, out, errOut := runWith(t, jobsDeps(lang, service), "jobs", "list")
		if code != ExitOK || errOut != "" {
			t.Fatalf("%s: code=%d stderr=%q", lang, code, errOut)
		}
		for _, want := range []string{
			header + "\n",
			"busy\tqueued\t0\t2026-12-25T10:00:00Z\thttps://example.test/a\tarchive_busy\n",
			"stuck\tblocked\t0\t-\thttps://example.test/b\titem_ownership_unverified[31m\n",
			"fine\tdone\t0\t-\thttps://example.test/c\t-\n",
			"again\tuploading\t0\t-\thttps://example.test/d\t-\n",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: list lacks %q:\n%s", lang, want, out)
			}
		}
	}
}

func TestJobsAddSaysThatAccessFlagsStayLocal(t *testing.T) {
	t.Parallel()

	cookies := filepath.Join(t.TempDir(), "cookies.txt")
	if err := os.WriteFile(cookies, []byte("# Netscape HTTP Cookie File\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		lang string
		args []string
		want string
	}{
		"proxy":     {lang: "en", args: []string{"--proxy", "socks5://203.0.113.2:1080"}, want: "its own config.yaml"},
		"cookies":   {lang: "hu", args: []string{"--cookies", cookies}, want: "a saját config.yaml"},
		"not given": {lang: "en"},
	} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"jobs", "add", "https://example.test/video"}, tt.args...)
			code, _, errOut := runWith(t, jobsDeps(tt.lang, &fakeJobService{}), args...)
			if code != ExitOK || !strings.Contains(errOut, tt.want) || (tt.want == "" && errOut != "") {
				t.Fatalf("code=%d stderr=%q, want %q", code, errOut, tt.want)
			}
		})
	}
	_, help, _ := runWith(t, Deps{Lang: "en"}, "jobs", "add", "--help")
	if strings.Count(help, "only to look up the links") != 2 {
		t.Errorf("help does not explain --cookies and --proxy:\n%s", help)
	}
}

func TestJobsRetryAndCancelNameTheStateThatRefusesThem(t *testing.T) {
	t.Parallel()

	refused := fmt.Errorf("update job: %w", domain.ErrJobNotFound)
	for _, tt := range []struct {
		command, id string
		state       domain.JobState
		want        string
	}{
		{command: "retry", id: "job-1", state: domain.JobQueued, want: "Job job-1 is queued."},
		{command: "cancel", id: "job-1", state: domain.JobDone, want: "Job job-1 is already done"},
		{command: "retry", id: "unknown", want: "job not found"},
	} {
		service := &fakeJobService{jobs: []domain.Job{{ID: "job-1", State: tt.state}}, errRetry: refused, errCancel: refused}
		code, _, errOut := runWith(t, jobsDeps("en", service), "jobs", tt.command, tt.id)
		if code != ExitError || !strings.Contains(errOut, tt.want) {
			t.Errorf("%s %s: code=%d stderr=%q, want %q", tt.command, tt.id, code, errOut, tt.want)
		}
	}
}

func TestJobsShow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	service := blockedJobService(now)
	deps := Deps{
		Lang: "en",
		NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
			return service, nil
		},
	}
	code, out, errOut := runWith(t, deps, "jobs", "show", "job-1")
	if code != ExitOK || errOut != "" {
		t.Fatalf("show: code=%d stderr=%s", code, errOut)
	}
	for _, want := range []string{"job-1", "blocked", "bot_check", "needs attention", "example-video"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output %q lacks %q", out, want)
		}
	}
	if service.shown != "job-1" {
		t.Fatalf("shown ID = %q", service.shown)
	}
}

func TestJobsRetryAndCancel(t *testing.T) {
	t.Parallel()

	service := blockedJobService(time.Now())
	var gotCfg config.Config
	deps := Deps{
		Lang: "en",
		NewJobs: func(_ context.Context, cfg config.Config, _ config.Paths) (JobService, error) {
			gotCfg = cfg
			return service, nil
		},
	}
	code, out, errOut := runWith(t, deps, "jobs", "retry", "job-1")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "queued") {
		t.Fatalf("retry: code=%d out=%q stderr=%q", code, out, errOut)
	}
	if service.retried != "job-1" || service.retryAt.IsZero() {
		t.Fatalf("retry = %q at %s", service.retried, service.retryAt)
	}

	code, out, errOut = runWith(t, deps, "jobs", "cancel", "job-1")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "cancelled") {
		t.Fatalf("cancel: code=%d out=%q stderr=%q", code, out, errOut)
	}
	if service.cancelled != "job-1" || gotCfg.Server.MaxAttempts == 0 {
		t.Fatalf("cancel=%q cfg=%+v", service.cancelled, gotCfg.Server)
	}
}

func blockedJobService(now time.Time) *fakeJobService {
	return &fakeJobService{jobs: []domain.Job{{
		ID: "job-1", URL: "https://example.test/video", State: domain.JobBlocked,
		Attempts: 3, Identifier: "example-video",
		ErrorKind: "bot_check", ErrorMessage: "needs attention",
		CreatedAt: now, UpdatedAt: now, FinishedAt: now,
	}}}
}

func TestJobsEmptyListHungarianAndExplicitConfig(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "custom.yaml")
	write := "server:\n  database: custom.sqlite\n"
	if err := os.WriteFile(path, []byte(write), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	service := &fakeJobService{}
	var database string
	deps := Deps{
		Lang: "hu",
		NewJobs: func(_ context.Context, cfg config.Config, _ config.Paths) (JobService, error) {
			database = cfg.Server.Database
			return service, nil
		},
	}
	code, out, errOut := runWith(t, deps, "jobs", "--config", path, "list")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "Nincs feladat") {
		t.Fatalf("code=%d out=%q stderr=%q", code, out, errOut)
	}
	if database != "custom.sqlite" {
		t.Fatalf("database = %q", database)
	}
}

func TestJobsSurfaceErrors(t *testing.T) {
	t.Parallel()

	factoryErr := errors.New("database unavailable")
	code, _, errOut := runWith(t, Deps{
		Lang: "en",
		NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
			return nil, factoryErr
		},
	}, "jobs", "list")
	if code != ExitError || !strings.Contains(errOut, factoryErr.Error()) {
		t.Fatalf("factory: code=%d stderr=%q", code, errOut)
	}

	service := &fakeJobService{errList: errors.New("list failed")}
	code, _, errOut = runWith(t, Deps{
		Lang: "en",
		NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) {
			return service, nil
		},
	}, "jobs", "list")
	if code != ExitError || !strings.Contains(errOut, "list failed") {
		t.Fatalf("list: code=%d stderr=%q", code, errOut)
	}

	code, _, errOut = runWith(t, Deps{Lang: "en"}, "jobs", "list")
	if code != ExitError || !strings.Contains(errOut, errNotWired.Error()) {
		t.Fatalf("unwired: code=%d stderr=%q", code, errOut)
	}
}
