package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type fakeJobService struct {
	change    domain.CollectionChange
	changed   int
	left      error
	jobs      []domain.Job
	filter    domain.JobFilter
	page      domain.JobPage
	shown     string
	retried   string
	retryAt   time.Time
	ownItem   string
	errOwn    error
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
	addErr    error
	pauses    []domain.SitePause
	errPauses error
	events    []app.Event
}

func (f *fakeJobService) SitePauses(context.Context) ([]domain.SitePause, error) {
	return f.pauses, f.errPauses
}

func (f *fakeJobService) Add(_ context.Context, urls []string, options app.Options) ([]domain.Job, error) {
	f.addURLs = append([]string(nil), urls...)
	f.addOpts = options
	for _, event := range f.events {
		options.OnEvent(event)
	}
	if f.addErr != nil {
		return nil, f.addErr
	}
	if f.added != nil || f.left != nil {
		return append([]domain.Job(nil), f.added...), f.left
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

func (f *fakeJobService) RetryOwnItem(_ context.Context, id, identifier string, _ time.Time) error {
	f.ownItem = id + " " + identifier
	return f.errOwn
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

// A queue that waits for a site looks like one that hangs, so the list says why
// and until when.
func TestJobsShowAPausedSite(t *testing.T) {
	t.Parallel()

	until := time.Now().Add(118*time.Minute + 10*time.Second).UTC()
	at := formatJobTime(until)
	job := domain.Job{ID: "job-1", URL: "https://www.youtube.com/watch?v=aaaaaaaaaaa", State: domain.JobQueued,
		NotBefore: until, ErrorKind: "bot_check", ErrorMessage: "site requests are paused"}
	service := &fakeJobService{jobs: []domain.Job{job}, added: []domain.Job{{ID: "job-2", URL: job.URL}},
		pauses: []domain.SitePause{{Site: "vimeo.com", Until: until}, {Site: "youtube.com", Until: until}}}
	for _, tt := range []struct {
		lang     string
		args     []string
		want     []string
		unwanted string
	}{
		{"en", []string{"list"}, []string{"job-1\tqueued", at + " (in 1 h 58 min): all jobs of youtube.com",
			"all jobs of vimeo.com", "asked for a bot check", "continue by themselves", "yt2aorg sessions add cookies.txt --site youtube.com"}, "{"},
		{"hu", []string{"list"}, []string{at + " (1 óra 58 perc múlva)", "youtube.com összes feladatára", "robotellenőrzést", "maguktól"}, "{"},
		{"en", []string{"show", "job-1"}, []string{"does not contact it before " + at, "continues by itself"}, "site requests are paused"},
		{"en", []string{"add", job.URL}, []string{"Queued 1 job(s).", "all jobs of youtube.com"}, "vimeo.com"},
	} {
		code, out, errOut := runWith(t, jobsDeps(tt.lang, service), append([]string{"jobs"}, tt.args...)...)
		if code != ExitOK {
			t.Errorf("%v: code = %d, stderr = %q", tt.args, code, errOut)
		}
		for _, want := range tt.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s %v: output lacks %q:\n%s", tt.lang, tt.args, want, out)
			}
		}
		if strings.Contains(out, tt.unwanted) {
			t.Errorf("%s %v: output contains %q:\n%s", tt.lang, tt.args, tt.unwanted, out)
		}
	}
	// A video that archive.org has does not wait for its site.
	service.added = []domain.Job{{URL: job.URL, State: domain.JobSkipped, ItemURL: "https://archive.org/details/youtube-aaaaaaaaaaa"}}
	if code, out, _ := runWith(t, jobsDeps("en", service), "jobs", "add", job.URL); code != ExitOK ||
		!strings.Contains(out, "Already on archive.org") || strings.Contains(out, "Paused") {
		t.Errorf("an archived video during a pause: code = %d\n%s", code, out)
	}
	service.errPauses = errors.New("database is locked")
	if code, _, errOut := runWith(t, jobsDeps("en", service), "jobs", "list"); code != ExitError || !strings.Contains(errOut, "locked") {
		t.Errorf("code = %d, stderr = %q", code, errOut)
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

	due := time.Date(2099, time.December, 24, 18, 0, 0, 0, time.UTC)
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
			"Scheduled stream: job later records https://example.test/later from 2099-12-24 18:00 UTC",
			"Already queued as job waiting (next run: 2099-12-24 18:00 UTC): https://example.test/waiting",
			"Already running as job active (uploading): https://example.test/active",
			"Not queued: https://example.test/stuck already has job stuck, which is blocked",
			"Reason: not enough free disk space",
			"yt2aorg jobs retry stuck",
		},
		"hu": {
			"3 feladat sorba állítva.",
			"Már sorban áll, waiting feladat",
			"Már fut, active feladat (feltöltés)",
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

func TestJobsAddNamesArchivedVideos(t *testing.T) {
	t.Parallel()

	archived := func(n int) (jobs []domain.Job) {
		for i := range n {
			id := strconv.Itoa(i)
			jobs = append(jobs, domain.Job{URL: "https://example.test/" + id, State: domain.JobSkipped,
				ErrorKind: "already_archived", ItemURL: "https://archive.org/details/item-" + id})
		}
		return jobs
	}
	for _, test := range []struct {
		lang     string
		count    int
		want     []string
		unwanted string
	}{
		{"en", 1, []string{"Queued 0 job(s).", "Already on archive.org, so it needs no job: one video",
			"https://example.test/0 -> https://archive.org/details/item-0"}, "more"},
		{"en", 1465, []string{"Already on archive.org, so they need no job: 1465 videos", "item-9", "and 1455 more"}, "item-10"},
		{"hu", 2, []string{"0 feladat sorba állítva.", "Már fent vannak az archive.org oldalon", "2 videó", "item-1"}, "és még"},
	} {
		service := &fakeJobService{added: archived(test.count)}
		code, out, errOut := runWith(t, jobsDeps(test.lang, service), "jobs", "add", "https://example.test/list", "--collection", "c")
		if code != ExitOK || errOut != "" {
			t.Fatalf("%s: code=%d stderr=%q", test.lang, code, errOut)
		}
		for _, line := range test.want {
			if !strings.Contains(out, line) {
				t.Errorf("%s %d: output lacks %q:\n%s", test.lang, test.count, line, out)
			}
		}
		if strings.Contains(out, test.unwanted) {
			t.Errorf("%s %d: output holds %q:\n%s", test.lang, test.count, test.unwanted, out)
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
		{lang: "hu", kind: "live_not_finished", message: "raw", want: "72 órán belül nem tette közzé", unwanted: "raw"},
		{lang: "en", kind: "data_cap", want: "more than the whole data cap of 5.0 GB per period (about 6.0 GB)",
			message: "data cap reached: the video needs about 6000000000 bytes for its download and upload, the whole cap is 5000000000 bytes per period"},
		{lang: "hu", kind: "data_cap", want: "emelje meg a data_cap.limit értékét", unwanted: "whole cap",
			message: "data cap reached: the video needs about 6000000000 bytes for its download and upload, the whole cap is 5000000000 bytes per period"},
		{lang: "hu", kind: "data_cap", message: "data cap reached: need 9 bytes, 1 left", want: "9 B kell, 1 B maradt"},
		{lang: "en", kind: "data_cap", state: domain.JobQueued, showOnly: true, message: "data cap reached: need 9 bytes, 1 left",
			want: "runs at 2027-01-01 00:00 UTC. To run it earlier, raise data_cap.limit in config.yaml and restart the server", unwanted: "9 bytes"},
		{lang: "hu", kind: "data_cap", state: domain.JobQueued, showOnly: true, message: "data cap reached: need 9 bytes, 1 left",
			want: "indítsa újra a kiszolgálót", unwanted: "9 bytes"},
		{lang: "hu", kind: "needs_space", message: "disk is full", want: "disk is full"},
		{lang: "hu", kind: "live_not_finished", state: domain.JobQueued, showOnly: true,
			message: "network unreachable", want: "network unreachable"},
		{lang: "en", kind: "item_ownership_unverified", message: "raw", unwanted: "raw",
			want: "yt2aorg jobs retry --item-is-mine job-1"},
		{lang: "en", kind: "item_ownership_unverified", want: "https://archive.org/details/youtube-x"},
		{lang: "hu", kind: "item_ownership_unverified", message: "raw", unwanted: "raw",
			want: "yt2aorg jobs retry --item-is-mine job-1"},
		{lang: "en", kind: "archive_busy", state: domain.JobQueued, message: "raw", unwanted: "raw",
			want: "archive.org is too busy to take uploads right now; the job waits and tries again by itself"},
		{lang: "hu", kind: "archive_busy", state: domain.JobQueued, message: "raw", unwanted: "raw",
			want: "az archive.org most túl leterhelt a feltöltésekhez; a feladat vár, és magától újrapróbálja"},
		// What an old item lacks is named, with the way to add it.
		{lang: "en", kind: "side_files_missing", message: domain.ErrSideFilesMissing.Error() + ": description, thumbnail",
			want: "but not these files: description, thumbnail (https://archive.org/details/youtube-x)"},
		{lang: "hu", kind: "side_files_missing", message: domain.ErrSideFilesMissing.Error() + ": thumbnail",
			want: "hiányoznak: bélyegkép ("},
		{lang: "en", kind: "side_files_missing", message: domain.ErrSideFilesMissing.Error() + ": description",
			want: "yt2aorg jobs retry --item-is-mine job-1"},
		// An outage: a job that waits says so, and one that gave up names the retry.
		{lang: "en", kind: "archive_down", state: domain.JobQueued, message: "raw", want: "the job waits and tries again by itself, and ends as failed after a day"},
		{lang: "hu", kind: "archive_down", state: domain.JobQueued, message: "raw", want: "a feladat vár, és magától újrapróbálja"},
		{lang: "en", kind: "archive_down", state: domain.JobFailed, message: "raw", want: "yt2aorg jobs retry job-1"},
		// The archive stopped an upload that had begun: the job names the item and
		// says when it adds to it.
		{lang: "en", kind: "archive_busy_partial", state: domain.JobQueued, message: "raw", unwanted: "raw",
			want: "its item may be unfinished: https://archive.org/details/youtube-x; the job checks again by itself " +
				"and adds to the item only if it can prove that its own upload began it"},
		{lang: "hu", kind: "archive_busy_partial", state: domain.JobQueued, message: "raw", unwanted: "raw",
			want: "az elem hiányos maradhatott: https://archive.org/details/youtube-x"},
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
				Identifier: "youtube-x", ErrorKind: tt.kind, ErrorMessage: tt.message,
				NotBefore: time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)}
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
			"\thttps://example.test/a\tarchive_busy\n",
			"\thttps://example.test/b\titem_ownership_unverified[31m\n",
			"\thttps://example.test/c\t-\n",
			"\thttps://example.test/d\t-\n",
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
		{command: "retry", id: "job-1", state: domain.JobQueued, want: "or one that waits for the data cap"},
		{command: "cancel", id: "job-1", state: domain.JobDone, want: "Job job-1 is already done"},
		{command: "retry", id: "unknown", want: "there is no job with this ID"},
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

// The stored message is English and names the details; the hint says in the
// user's language what to do.
func TestJobsShowTellsWhatToDo(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		lang, kind string
		state      domain.JobState
		want       string
	}{
		{"en", "archive_keys", domain.JobQueued, "hint: archive.org rejected the access keys"},
		{"hu", "archive_keys", domain.JobQueued, "tipp: az archive.org elutasította a hozzáférési kulcsokat"},
		{"hu", "cookies_file", domain.JobQueued, "exportálja újra a fájlt"},
		{"en", "archive_access", domain.JobBlocked, "choose another one"},
		{"hu", "identifier_taken", domain.JobBlocked, "egy másik videó már használja"},
		{"en", "item_uncertain", domain.JobBlocked, "may hold this video or another one"},
		{"hu", "item_uncertain", domain.JobBlocked, "ez a videó vagy egy másik"},
		{"en", "remote_file_differs", domain.JobBlocked, "nothing was overwritten"},
		{"en", "item_pending", domain.JobFailed, "try again later"},
		{"en", "private_link", domain.JobBlocked, "the page that shows the video"},
		{"en", "access_unverified", domain.JobBlocked, "in a browser without signing in"},
		{"hu", "access_unverified", domain.JobBlocked, "bejelentkezés nélkül"},
		{"en", "age_restricted", domain.JobBlocked, "yt2aorg sessions add"},
		{"hu", "age_restricted", domain.JobBlocked, "majd próbálja újra a feladatot"},
		{"en", "live_interrupted", domain.JobFailed, "while the stream still runs"},
		{"hu", "live_interrupted", domain.JobFailed, "amíg az adás tart"},
	} {
		job := domain.Job{ID: "job-1", URL: "https://example.test/a", State: tt.state, ErrorKind: tt.kind,
			ErrorMessage: "item x holds https://a.example"}
		code, out, errOut := runWith(t, jobsDeps(tt.lang, &fakeJobService{jobs: []domain.Job{job}}), "jobs", "show", "job-1")
		if code != ExitOK || !strings.Contains(out, tt.want) || !strings.Contains(out, job.ErrorMessage) {
			t.Errorf("%s %s: code=%d stderr=%q, output lacks %q or the message:\n%s", tt.lang, tt.kind, code, errOut, tt.want, out)
		}
		if tt.state != domain.JobBlocked {
			continue
		}
		job.Existing = true
		_, out, _ = runWith(t, jobsDeps(tt.lang, &fakeJobService{added: []domain.Job{job}}), "jobs", "add", job.URL)
		if !strings.Contains(out, tt.want) {
			t.Errorf("%s %s: jobs add does not say what to do:\n%s", tt.lang, tt.kind, out)
		}
	}
	for _, job := range []domain.Job{
		{ID: "job-1", State: domain.JobDone, ErrorKind: "archive_keys"},
		// The server continues this recording by itself.
		{ID: "job-1", State: domain.JobQueued, ErrorKind: "live_interrupted"},
	} {
		if _, out, _ := runWith(t, jobsDeps("en", &fakeJobService{jobs: []domain.Job{job}}), "jobs", "show", "job-1"); strings.Contains(out, "hint:") {
			t.Errorf("%s job with %s shows a hint:\n%s", job.State, job.ErrorKind, out)
		}
	}
}

func (s *fakeJobService) ChangeCollection(_ context.Context, change domain.CollectionChange) (int, error) {
	s.change = change
	return s.changed, nil
}
