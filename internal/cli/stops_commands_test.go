package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// runOnce returns what `jobs run` prints, and its error output.
func runOnce(t *testing.T, lang string, q *fakeQueue, args ...string) (out, errOut string) {
	t.Helper()
	deps := q.deps(t)
	deps.Lang = lang
	_, out, errOut = runWith(t, deps, append([]string{"jobs", "run"}, args...)...)
	return out, errOut
}

func lastLine(t *testing.T, out string) outputLine {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var line outputLine
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &line); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	return line
}

// outcome is a queue whose run reports one job that ended with err.
func outcome(state domain.JobState, err error, at time.Time) *fakeQueue {
	job := domain.Job{ID: "J1", URL: vURL, State: state, NotBefore: at, ErrorKind: app.ErrorKind(err), ErrorMessage: err.Error()}
	return &fakeQueue{report: app.QueueReport{End: app.QueueFinished}, talk: func(o QueueRunOptions) {
		o.OnOutcome(app.QueueOutcome{Job: job, Result: app.Result{URL: vURL, Title: "T", Status: app.StatusBlocked, Err: err}})
	}}
}

// The run may end before the time of the next try, and nobody works after it.
func TestJobsRunPromisesNothingAfterItsEnd(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(2 * time.Hour)
	for _, tt := range []struct {
		lang  string
		state domain.JobState
		err   error
		want  string
	}{
		{"en", domain.JobQueued, domain.ErrBotCheck, "otherwise run the same command again after that"},
		{"hu", domain.JobQueued, domain.ErrBotCheck, "különben utána futtassa újra ugyanezt a parancsot"},
		{"en", domain.JobQueued, domain.ErrArchiveKeys, "Run the same command again after that"},
		{"en", domain.JobQueued, domain.ErrArchiveAccess, "Run the same command again after that"},
		{"en", domain.JobNeedsSession, &domain.SessionNeededError{}, "Run the same command again as soon as a login that works is saved"},
		{"en", domain.JobBlocked, domain.ErrUnavailable, "`yt2aorg jobs retry J1`. After that, run the same command again."},
	} {
		for _, args := range [][]string{nil, {"--json"}} {
			out, _ := runOnce(t, tt.lang, outcome(tt.state, tt.err, at), args...)
			requireLines(t, tt.lang, out, []string{tt.want}, "It goes on by itself", "go on by themselves", "Magától folytatódik")
		}
	}
	out, _ := runOnce(t, "en", outcome(domain.JobQueued, domain.ErrSiteUnreachable, time.Now().Add(-time.Second)))
	requireLines(t, "en", out, []string{"as soon as it is its turn. If the run ends before that"})
}

// The program refuses `jobs retry` for a job that waits, so nothing may ask for it, and
// a run that ends must not say both "run it again" and "you do not have to do anything".
func TestWaitingJobsAreNotToBeTriedAgain(t *testing.T) {
	t.Parallel()
	again := regexp.MustCompile("(?i)try (the video|it|that one) again|then try again|try again later|then retry the job; |próbálja újra|próbálja meg később")
	idle := regexp.MustCompile("(?i)You do not have to do anything|Nincs teendője")
	at := time.Now().Add(time.Hour)
	for _, lang := range i18n.Supported() {
		for _, key := range storedKinds(t) {
			if key == "archive_access" { // names the other job that was refused
				continue
			}
			job := domain.Job{ID: "J1", URL: vURL, State: domain.JobQueued, ErrorKind: key, ErrorMessage: "RAW", NotBefore: at}
			for _, args := range [][]string{{"jobs", "list"}, {"jobs", "show", "J1"}} {
				_, out, _ := runWith(t, queueDeps(lang, &fakeJobService{jobs: []domain.Job{job}}), args...)
				if found := again.FindString(out); found != "" {
					t.Errorf("%s, %s, %v says %q:\n%s", lang, key, args, found, out)
				}
			}
			q := &fakeQueue{report: app.QueueReport{End: app.QueueWaits, Left: domain.QueueOutlook{Videos: 3, Next: job, NextAt: at}}}
			out, _ := runOnce(t, lang, q)
			if found := again.FindString(out) + idle.FindString(out); found != "" {
				t.Errorf("%s, %s: the end says %q:\n%s", lang, key, found, out)
			}
		}
	}
}

func TestJobsListNamesTheTimeOfAWaitingUpload(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(time.Hour)
	busy := domain.Job{ID: "w1", URL: vURL, State: domain.JobUploading, Options: domain.JobOptions{ArchiveBusyUntil: at}}
	for lang, want := range map[string]string{
		"en": "It goes on by itself at the time under Next run.",
		"hu": "Magától folytatódik a Következő futás oszlopban álló időpontban.",
	} {
		_, out, _ := runWith(t, queueDeps(lang, &fakeJobService{jobs: []domain.Job{busy}}), "jobs", "list")
		requireLines(t, lang, out, []string{"\t" + formatJobTime(at) + "\t", want})
	}
}

func TestJobsRunEndNamesTheCauseOfAPendingUpload(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(2 * time.Hour)
	left := domain.QueueOutlook{Videos: 3, NextAt: at, Next: domain.Job{URL: vURL, State: domain.JobQueued, NotBefore: at, ErrorKind: "upload_pending"}}
	for _, args := range [][]string{nil, {"--json"}} {
		out, _ := runOnce(t, "en", &fakeQueue{report: app.QueueReport{End: app.QueueWaits, Left: left}}, args...)
		requireLines(t, "en", out, []string{"archive.org is still processing an earlier upload of this video. The next video can only be tried in"})
	}
}

// Every end of a run with videos left has all three parts for other programs.
func TestJobsRunJSONEndIsComplete(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(2 * time.Hour)
	left := func(kind string) domain.QueueOutlook {
		return domain.QueueOutlook{Videos: 3, NextAt: at, Next: domain.Job{URL: vURL, State: domain.JobQueued, NotBefore: at, ErrorKind: kind}}
	}
	for _, lang := range i18n.Supported() {
		for name, tt := range map[string]struct {
			report app.QueueReport
			reason string
		}{
			"bot check":  {app.QueueReport{End: app.QueueWaits, Left: left("bot_check")}, "bot_check"},
			"stream":     {app.QueueReport{End: app.QueueWaits, Left: left("live_not_finished")}, "live_not_finished"},
			"busy":       {app.QueueReport{End: app.QueueWaits, Left: left("archive_busy")}, "archive_busy"},
			"no reason":  {app.QueueReport{End: app.QueueWaits, Left: left("")}, ""},
			"collection": {app.QueueReport{End: app.QueueRefused, Left: left("archive_access")}, "archive_access"},
			"spam":       {app.QueueReport{End: app.QueueHeld, Problem: "archive_spam", Held: "J9", Left: left("")}, "archive_spam"},
			"disk full":  {app.QueueReport{End: app.QueueHeld, Problem: "disk_full", Left: left("")}, "disk_full"},
			"stopped":    {app.QueueReport{End: app.QueueStopped, Left: left("")}, ""},
			"taken over": {app.QueueReport{End: app.QueueTakenOver, Left: left("")}, ""},
		} {
			out, _ := runOnce(t, lang, &fakeQueue{report: tt.report}, "--json")
			end := lastLine(t, out)
			if end.Reason != tt.reason || end.Cause == "" || end.Action == "" || end.Next == "" {
				t.Errorf("%s, %s: %+v", lang, name, end)
			}
			if name == "spam" && (!strings.Contains(end.Next, "jobs retry J9") || !strings.Contains(end.Next, "jobs cancel J9")) {
				t.Errorf("%s: %q", lang, end.Next)
			}
		}
	}
}

func TestJobsRunExplainsATechnicalProblem(t *testing.T) {
	t.Parallel()
	for lang, want := range map[string][]string{
		"en": {"Error: The run has ended because of a technical problem: database is locked.", "It does not go on by itself", "yt2aorg check"},
		"hu": {"A futás technikai hiba miatt ért véget: database is locked.", "Magától nem folytatódik", "yt2aorg check"},
	} {
		_, errOut := runOnce(t, lang, &fakeQueue{runErr: errors.New("database is locked")})
		requireLines(t, lang, errOut, want)
		out, _ := runOnce(t, lang, &fakeQueue{runErr: errors.New("database is locked")}, "--json")
		if end := lastLine(t, out); end.Cause == "" || end.Action == "" || end.Next == "" {
			t.Errorf("%s: %+v", lang, end)
		}
	}
}

func failedWith(err error) app.Report {
	return app.Report{Results: []app.Result{{URL: vURL, Identifier: "youtube-a", Status: app.StatusBlocked, Err: err}}}
}

func TestArchiveNamesTheCauseInHungarian(t *testing.T) {
	t.Parallel()
	out := archiveOutput(t, "hu", nil, failedWith(domain.ErrNeedsSpace))
	requireLines(t, "hu", out, []string{"Ok: A kiszolgálón túl kevés a szabad lemezterület"})
}

// `archive` has no queue, so advice about jobs is wrong there, and a known time is named.
func TestArchiveAdviceFitsACommandWithoutAQueue(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(3 * time.Hour)
	stream := &domain.StreamNotStartedError{StartsAt: at}
	rests := &domain.SessionNeededError{Site: "youtube.com", RestsUntil: at}
	for _, lang := range i18n.Supported() {
		for name, tt := range map[string]struct {
			err            error
			want, unwanted []string
		}{
			"stream":     {stream, []string{formatJobTime(at)}, []string{"cancel the job", "szakítsa meg a feladatot"}},
			"login":      {rests, []string{formatJobTime(at)}, nil},
			"refused":    {domain.ErrArchiveRefused, []string{"`yt2aorg jobs retry youtube-a`"}, nil},
			"collection": {domain.ErrArchiveAccess, nil, []string{"change-collection"}},
			"no video":   {domain.ErrIncompleteItem, []string{"--fill-incomplete"}, []string{"--item-is-mine"}},
			"busy":       {domain.ErrArchiveBusy, nil, []string{"You do not have to do anything", "Nincs teendője"}},
		} {
			report := failedWith(tt.err)
			for _, args := range [][]string{nil, {"--json"}} {
				out := archiveRun(t, lang, report, args...)
				requireLines(t, lang, out, tt.want, tt.unwanted...)
			}
			result := strings.SplitN(archiveRun(t, lang, report, "--json"), "\n", 2)[0]
			if line := lastLine(t, result); len(tt.want) > 0 && !strings.Contains(line.Action+line.Next, tt.want[0]) {
				t.Errorf("%s, %s: the fields lack %q: %+v", lang, name, tt.want[0], line)
			}
		}
	}
	out := archiveRun(t, "en", failedWith(domain.ErrArchiveRefused))
	if strings.Contains(out, "Run the same command again after that") {
		t.Errorf("the last line forgets `jobs retry`:\n%s", out)
	}
	out = archiveRun(t, "en", failedWith(domain.ErrArchiveAccess), "--json")
	requireLines(t, "en", out, []string{"--collection opensource_movies"})
}

// archiveRun is archiveOutput for JSON as well.
func archiveRun(t *testing.T, lang string, report app.Report, args ...string) string {
	t.Helper()
	deps := Deps{Lang: lang, NewRunner: func(context.Context, config.Config, config.Paths, bool, func(app.Event)) (Runner, error) {
		return &fakeRunner{reports: map[string]app.Report{vURL: report}}, nil
	}}
	_, out, _ := runWith(t, deps, append([]string{"archive", vURL}, args...)...)
	return out
}

func blockedList(cause error) app.Report {
	return app.Report{Results: []app.Result{
		{URL: vURL, Identifier: "youtube-a", Status: app.StatusBlocked, Err: cause},
		{URL: "https://example.test/2", Status: app.StatusBlocked, Err: fmt.Errorf("%w: %w", app.ErrNotAttempted, cause)},
	}}
}

func TestArchiveEndNamesTheSiteOfTheBlock(t *testing.T) {
	t.Parallel()
	end := lastLine(t, archiveRun(t, "en", blockedList(domain.ErrBotCheck), "--json"))
	for _, text := range []string{end.Text, end.Action} {
		requireLines(t, "en", text, []string{"--site youtube.com`"})
	}
}

// After a refusal by the spam check the same command alone does nothing.
func TestArchiveEndAfterSpamNamesTheWayOut(t *testing.T) {
	t.Parallel()
	for lang, hold := range map[string]string{"en": "server", "hu": "kiszolgáló"} {
		want := []string{"`yt2aorg jobs retry youtube-a`", "`yt2aorg jobs cancel youtube-a`", hold}
		out := archiveRun(t, lang, blockedList(domain.ErrArchiveSpam))
		requireLines(t, lang, out[strings.LastIndex(strings.TrimSpace(out), "\n"):], want)
		requireLines(t, lang, lastLine(t, archiveRun(t, lang, blockedList(domain.ErrArchiveSpam), "--json")).Text, want)
	}
}

// Only the job that met the problem of the server is marked, but all of them wait.
func TestJobsShowNamesTheHoldOfTheQueue(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"disk_full", "archive_keys", "cookies_file"} {
		for lang, want := range map[string][]string{
			"en": {"Cause: The whole video queue is on hold because of video first: ", "What you can do: ", "When it goes on: It goes on by itself as soon as this is solved."},
			"hu": {"Ok: Az egész videólista áll e videó miatt: first. ", "Mit tehet: ", "Mikor folytatódik: Magától folytatódik, amint ez megoldódott."},
		} {
			jobs := []domain.Job{
				{ID: "first", URL: vURL, State: domain.JobQueued, ErrorKind: kind},
				{ID: "second", URL: vURL + "2", State: domain.JobQueued},
				{ID: "stream", URL: vURL + "3", State: domain.JobQueued, Kind: domain.JobLive},
				{ID: "done", URL: vURL + "4", State: domain.JobDone},
			}
			show := func(id string) string {
				_, out, _ := runWith(t, queueDeps(lang, &fakeJobService{jobs: jobs}), "jobs", "show", id)
				return out
			}
			requireLines(t, lang, show("second"), want)
			for _, id := range []string{"first", "stream", "done"} { // it has its own reason, or does not wait
				requireLines(t, lang, show(id), nil, "because of video", "e videó miatt")
			}
		}
	}
}

func TestJobsShowNamesTheJobInItsCommands(t *testing.T) {
	t.Parallel()
	for lang, placeholder := range map[string]string{"en": "<job ID>", "hu": "<feladatazonosító>"} {
		job := domain.Job{ID: "J1", URL: vURL, State: domain.JobBlocked, ErrorKind: "item_ownership_unverified", Identifier: "youtube-a"}
		_, out, _ := runWith(t, queueDeps(lang, &fakeJobService{jobs: []domain.Job{job}}), "jobs", "show", "J1")
		requireLines(t, lang, out, []string{"`yt2aorg jobs retry --item-is-mine J1`"}, placeholder, "`yt2aorg jobs retry J1`")
	}
}
