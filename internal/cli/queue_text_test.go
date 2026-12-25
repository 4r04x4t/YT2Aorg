package cli

import (
	"context"
	"fmt"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// countingJobs is a job service that knows its totals.
type countingJobs struct {
	*fakeJobService
	stats domain.JobStats
	asked domain.JobFilter
}

func (s *countingJobs) CountJobs(_ context.Context, filter domain.JobFilter) (domain.JobStats, error) {
	s.asked = filter
	return s.stats, nil
}

func queueDeps(lang string, service JobService) Deps {
	return Deps{Lang: lang, NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) { return service, nil }}
}

// The list of a large queue begins with what runs and says how much is left.
func TestJobsListShowsTheWholeQueue(t *testing.T) {
	t.Parallel()
	for lang, want := range map[string][]string{
		"en": {"Running: 1, waiting: 91, blocked: 2, done: 4, failed: 3", "", "and 98 more", "--offset 3"},
		"hu": {"Fut: 1, várakozik: 91, elakadt: 2, kész: 4, sikertelen: 3", "\tletöltés\t", "és még 98", "--offset 3"},
	} {
		service := &countingJobs{fakeJobService: &fakeJobService{}, stats: domain.JobStats{Total: 101, ByState: map[domain.JobState]int64{
			domain.JobDownloading: 1, domain.JobQueued: 91, domain.JobBlocked: 2, domain.JobDone: 4, domain.JobFailed: 3}}}
		for i, state := range []domain.JobState{domain.JobDownloading, domain.JobQueued, domain.JobQueued} {
			service.jobs = append(service.jobs, domain.Job{ID: fmt.Sprintf("job-%d", i), URL: "https://example.test/v", State: state})
		}
		if lang == "en" {
			want[1] = "\tdownloading\t"
		}
		code, out, errOut := runWith(t, queueDeps(lang, service), "jobs", "list", "--limit", "3", "--user", "7")
		if code != ExitOK || errOut != "" {
			t.Fatalf("code = %d, %s", code, errOut)
		}
		requireLines(t, lang, out, want)
		if !service.page.NextFirst || service.asked.UserID != 7 {
			t.Errorf("page = %+v, counted %+v", service.page, service.asked)
		}
		service.stats.Total = 3
		_, out, _ = runWith(t, queueDeps(lang, service), "jobs", "list", "--limit", "3")
		requireLines(t, lang, out, nil, "more", "és még")
	}
}

// Only one job of the queue knows that the server has a problem.
func TestJobsListShowsTheHold(t *testing.T) {
	t.Parallel()
	for kind, want := range map[string]map[string]string{
		"archive_keys": {"en": "yt2aorg setup", "hu": "yt2aorg setup"},
		"cookies_file": {"en": "config.yaml", "hu": "config.yaml"},
		"disk_full":    {"en": "free up disk space", "hu": "szabadítson fel lemezterületet"},
	} {
		service := &fakeJobService{jobs: []domain.Job{
			{ID: "held", URL: "https://example.test/1", State: domain.JobQueued, ErrorKind: kind},
			{ID: "next", URL: "https://example.test/2", State: domain.JobQueued},
		}}
		for lang, text := range want {
			_, out, _ := runWith(t, queueDeps(lang, service), "jobs", "list")
			requireLines(t, lang, out, []string{map[string]string{"en": "The video queue is on hold: ", "hu": "A videók sora várakozik: "}[lang], text})
			_, out, _ = runWith(t, queueDeps(lang, service), "jobs", "show", "held")
			requireLines(t, lang, out, []string{text})
		}
	}
	service := &fakeJobService{jobs: []domain.Job{{ID: "a", URL: "https://example.test/1", State: domain.JobQueued}}}
	_, out, _ := runWith(t, queueDeps("en", service), "jobs", "list")
	requireLines(t, "en", out, nil, "on hold")
}

func TestJobsAddNamesTheJobThatWasCutOff(t *testing.T) {
	t.Parallel()
	service := &fakeJobService{added: []domain.Job{{ID: "cut", URL: "https://example.test/v", State: domain.JobFailed, Existing: true, ErrorKind: "unknown"}}}
	for lang, want := range map[string][]string{
		"en": {"Queued 0 job(s).", "only a part of https://example.test/v", "job cut (failed)", "yt2aorg jobs retry cut"},
		"hu": {"csak egy része", "cut feladat (sikertelen)", "yt2aorg jobs retry cut"},
	} {
		_, out, _ := runWith(t, queueDeps(lang, service), "jobs", "add", "https://example.test/v")
		requireLines(t, lang, out, want)
	}
}

// What `jobs add` waits for goes to the error output; the result stays alone.
func TestJobsAddSaysWhatItDoes(t *testing.T) {
	t.Parallel()
	service := &fakeJobService{added: []domain.Job{{ID: "new", URL: "https://example.test/v", State: domain.JobQueued}},
		events: []app.Event{{Kind: app.EventListing, URL: "https://example.test/list"}, {Kind: app.EventFound, Total: 12}}}
	_, out, errOut := runWith(t, queueDeps("en", service), "jobs", "add", "https://example.test/list")
	requireLines(t, "en", errOut, []string{"reading      https://example.test/list", "found        12 videos"})
	requireLines(t, "en", out, []string{"Queued 1 job(s)."}, "reading")
}

func TestJobShowTellsTheReasonInHungarian(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		state          domain.JobState
		kind, message  string
		want, unwanted string
	}{
		{domain.JobBlocked, "needs_space", "not enough free disk space: need 1000254012 bytes, 897806336 free", "1.0 GB kell, 897.8 MB szabad", "897806336"},
		{domain.JobQueued, "archive_keys", "upload: archive.org rejected the access keys", "Hiba: az archive.org elutasította a hozzáférési kulcsokat", ""},
		{domain.JobDone, app.ExtrasIncompleteKind, "comments not archived: the page announces comments, but the site sent none",
			"az oldal hozzászólásokat jelez, de egyet sem küldött el", "the page announces"},
		{domain.JobDone, app.ExtrasIncompleteKind, "something new", "something new", ""},
		{domain.JobQueued, "archive_keys", "upload: archive.org rejected the access keys", "Eredeti üzenet: upload: archive.org rejected", ""},
		{domain.JobFailed, "unknown", "exit status 7", "Hiba: exit status 7", "Eredeti"},
	} {
		service := &fakeJobService{jobs: []domain.Job{{ID: "j", URL: "https://example.test/v", State: tc.state, ErrorKind: tc.kind, ErrorMessage: tc.message}}}
		_, out, _ := runWith(t, queueDeps("hu", service), "jobs", "show", "j")
		var unwanted []string
		if tc.unwanted != "" {
			unwanted = []string{tc.unwanted}
		}
		requireLines(t, "hu", out, []string{tc.want}, unwanted...)
	}
}
