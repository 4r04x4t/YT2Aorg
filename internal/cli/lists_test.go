package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// One dead link or one bad line must not throw away a whole list, and each of them is
// named in the language of the user.
func TestJobsAddNamesWhatItCannotQueue(t *testing.T) {
	const gone, channel = "https://www.youtube.com/watch?v=ddddddddddd", "https://www.youtube.com/@example/videos"
	batch := filepath.Join(t.TempDir(), "links.txt")
	if err := os.WriteFile(batch, []byte(vURL+"\n"+gone+"\nnot a link\n"+channel+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(50 * time.Minute)
	for lang, want := range map[string][]string{
		"en": {"Queued 1 job(s).", "Not queued: " + gone + "\n  Reason: ", "Not queued: not a link\n",
			"Not queued: " + channel + "\n  Reason: youtube.com asked for a bot check or for fewer requests, so nobody asks it before " + formatJobTime(until)},
		"hu": {"1 feladat sorba állítva.", "Nem került sorba: " + gone + "\n  Oka: eltávolították, privát, vagy innen nem érhető el", "Nem került sorba: not a link\n",
			"youtube.com webhely robotellenőrzést kért, vagy kevesebb kérést szeretne, ezért eddig senki sem kérdezi: " + formatJobTime(until)},
	} {
		service := &fakeJobService{added: []domain.Job{{ID: "new", URL: vURL, State: domain.JobQueued}}, left: &app.UnqueuedLinksError{Links: []app.UnqueuedLink{
			{URL: gone, Err: fmt.Errorf("yt-dlp: %w", domain.ErrUnavailable)},
			{URL: channel, Err: &app.SitePausedError{Site: "youtube.com", Until: until}},
		}}}
		code, out, errOut := runWith(t, jobsDeps(lang, service), "jobs", "add", "--collection", "c", "--batch-file", batch)
		if code != ExitIncomplete {
			t.Errorf("%s: code = %d, %s", lang, code, errOut)
		}
		requireLines(t, lang, out, want, "yt-dlp: blocked")
		if !slices.Equal(service.addURLs, []string{vURL, gone, channel}) {
			t.Errorf("%s: asked for %q", lang, service.addURLs)
		}
	}

	// Alone, the reason is the error of the command.
	service := &fakeJobService{left: &app.UnqueuedLinksError{Links: []app.UnqueuedLink{{URL: gone, Err: domain.ErrUnavailable}}}}
	if code, _, errOut := runWith(t, jobsDeps("hu", service), "jobs", "add", gone); code != ExitError || !strings.Contains(errOut, "eltávolították") {
		t.Errorf("one link: %d, %s", code, errOut)
	}
	if code, _, errOut := runWith(t, jobsDeps("hu", service), "jobs", "add"); code != ExitError || !strings.Contains(errOut, "legalább egy hivatkozást") {
		t.Errorf("no link: %d, %s", code, errOut)
	}
}

func TestArchiveGoesOnAfterALineThatIsNoLink(t *testing.T) {
	h := newHarness(t)
	h.runner.reports[vURL] = app.Report{Results: []app.Result{{URL: vURL, Identifier: "youtube-x", Status: app.StatusDone}}}
	batch := filepath.Join(t.TempDir(), "links.txt")
	if err := os.WriteFile(batch, []byte("not a link\n"+vURL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.run("archive", "--batch-file", batch); code != ExitIncomplete {
		t.Errorf("code = %d, %s", code, h.stderr.String())
	}
	contains(t, h.stdout.String(), "not a link", "youtube-x", "1 done, 0 planned, 0 skipped, 0 blocked, 1 failed")
	if code := h.run("archive", "not a link"); code != ExitError {
		t.Errorf("nothing else: code = %d", code)
	}
}

func TestJobsListTakesTheStatesThatItShows(t *testing.T) {
	service := &fakeJobService{}
	if code, _, errOut := runWith(t, jobsDeps("hu", service), "jobs", "list", "--state", "Elakadt, queued"); code != ExitOK ||
		!slices.Equal(service.filter.States, []domain.JobState{domain.JobBlocked, domain.JobQueued}) {
		t.Errorf("code = %d, %s, states %v", code, errOut, service.filter.States)
	}
	code, _, errOut := runWith(t, jobsDeps("hu", service), "jobs", "list", "--state", "nincs")
	if code != ExitError || !strings.Contains(errOut, `nincs "nincs" nevű állapot`) || !strings.Contains(errOut, "blocked (elakadt)") {
		t.Errorf("code = %d, %s", code, errOut)
	}
	// Only a job that waits has a next run.
	service.jobs = []domain.Job{{ID: "j", URL: vURL, State: domain.JobDone, NotBefore: time.Now().Add(time.Hour)}}
	if _, out, _ := runWith(t, jobsDeps("en", service), "jobs", "list"); !strings.Contains(out, "j\tdone\t0\t-\t") {
		t.Errorf("a finished job:\n%s", out)
	}
}

func TestJobsCancelTakesSeveral(t *testing.T) {
	service := &cancelledJobs{fakeJobService: fakeJobService{jobs: []domain.Job{{ID: "a", URL: vURL}, {ID: "b", URL: vURL, Kind: domain.JobLive}}}}
	prompt := &fakePrompt{lines: []string{"n", "i"}}
	deps := queueDeps("hu", service)
	deps.Prompt = prompt
	if code, out, errOut := runWith(t, deps, "jobs", "cancel", "a", "b"); code != ExitOK || !slices.Equal(service.ids, []string{"a", "b"}) ||
		!strings.Contains(out, "yt2aorg jobs retry b") || strings.Contains(out, "yt2aorg jobs retry a") {
		t.Errorf("code = %d, cancelled %q:\n%s%s", code, service.ids, out, errOut)
	}
	service.ids = nil
	if _, out, _ := runWith(t, deps, "jobs", "cancel", "--query", "youtube"); len(service.ids) != 0 || !strings.Contains(out, "Semmi sem") {
		t.Errorf("without a yes: cancelled %q, %s", service.ids, out)
	}
	if _, out, _ := runWith(t, deps, "jobs", "cancel", "--query", "youtube", "--state", "elakadt"); len(service.ids) != 2 ||
		!strings.Contains(out, "2 feladat megszakítva") || service.filter.Query != "youtube" || !slices.Equal(service.filter.States, []domain.JobState{domain.JobBlocked}) {
		t.Errorf("with a yes: cancelled %q with %+v, %s", service.ids, service.filter, out)
	}
	if len(prompt.asked) != 2 || !strings.Contains(prompt.asked[0], "2 feladatot") {
		t.Errorf("asked %q", prompt.asked)
	}
}

func TestJobsCancelNeedsAChoice(t *testing.T) {
	service := &cancelledJobs{fakeJobService: fakeJobService{jobs: []domain.Job{{ID: "a", URL: vURL}, {ID: "b", URL: vURL}}}}
	deps := queueDeps("hu", service)
	if code, _, _ := runWith(t, deps, "jobs", "cancel", "--state", "queued", "--yes"); code != ExitOK || len(service.ids) != 2 {
		t.Errorf("--yes: code %d, cancelled %q", code, service.ids)
	}
	for _, args := range [][]string{{"jobs", "cancel"}, {"jobs", "cancel", "a", "--state", "queued"}} {
		if code, _, errOut := runWith(t, deps, args...); code != ExitError || !strings.Contains(errOut, "nevezze meg a feladatokat") {
			t.Errorf("%v: %d, %s", args, code, errOut)
		}
	}
}

// cancelledJobs notes every job that is cancelled.
type cancelledJobs struct {
	fakeJobService
	ids []string
}

func (s *cancelledJobs) Cancel(_ context.Context, id string) error {
	s.ids = append(s.ids, id)
	return nil
}

// A mistyped collection must be repairable for all of its videos at once, and every
// place that names the problem names the command.
func TestJobsChangeCollection(t *testing.T) {
	refused := domain.Job{ID: "j", URL: vURL, State: domain.JobBlocked, ErrorKind: "archive_access", Existing: true,
		ErrorMessage: "internet archive refused access", Options: domain.JobOptions{Collection: "elirt"}}
	waits := refused
	waits.ID, waits.State = "k", domain.JobQueued
	const command = "yt2aorg jobs change-collection elirt opensource_movies"
	service := &fakeJobService{jobs: []domain.Job{refused, waits}, added: []domain.Job{refused}, changed: 2}
	for _, args := range [][]string{{"add", vURL}, {"show", "j"}, {"list"}} {
		_, out, _ := runWith(t, jobsDeps("en", service), append([]string{"jobs"}, args...)...)
		contains(t, out, command)
	}
	code, out, errOut := runWith(t, jobsDeps("en", service), "jobs", "change-collection", "elirt", "opensource_movies")
	if code != ExitOK || service.change != (domain.CollectionChange{From: "elirt", To: "opensource_movies"}) || !strings.Contains(out, "2 jobs now have the collection opensource_movies") {
		t.Errorf("code %d, %+v: %s%s", code, service.change, out, errOut)
	}
	service.changed = 0
	if _, out, _ := runWith(t, jobsDeps("en", service), "jobs", "change-collection", "elirt", "x_y"); !strings.Contains(out, "nothing was changed") {
		t.Error(out)
	}
	if code, _, errOut := runWith(t, jobsDeps("en", service), "jobs", "change-collection", "elirt", "a b"); code != ExitError || !strings.Contains(errOut, "cannot be the name of a collection") {
		t.Errorf("a bad name: %d, %s", code, errOut)
	}
}

// Somebody who follows the hint for one job and then that for another one must end up with
// a login that serves both.
func TestSessionsAddKeepsTheMarksOfTheOldLogin(t *testing.T) {
	b := newAccessBench(t)
	b.lang = "en"
	path := b.cookies(goodCookies)
	for _, flag := range []string{"--age-verified", "--member"} {
		if code, _, errOut := b.run("sessions", "add", path, "--site", "youtube.com", flag); code != ExitOK {
			t.Fatal(errOut)
		}
	}
	_, out, _ := b.run("sessions", "list")
	contains(t, out, "age-verified, member")
	_, out, _ = b.run("sessions", "add", path, "--site", "youtube.com")
	contains(t, out, "It keeps what you said about the login that it replaces: age-verified, member", "yt2aorg sessions remove ")
}

// A login or a choice that lands beside the service helps nobody.
func TestAccessCommandsTellAboutTheService(t *testing.T) {
	b := newAccessBench(t)
	b.lang, b.beside = "en", "sudo -u yt2aorg yt2aorg"
	for command, args := range map[string][]string{
		"sessions add":  {"sessions", "add", b.cookies(goodCookies), "--site", "youtube.com"},
		"channels set":  {"channels", "set", "all", "--members-only", "keep-private"},
		"private list":  {"private", "list"},
		"sessions list": {"sessions", "list", "--user", "42"},
	} {
		_, _, errOut := b.run(args...)
		contains(t, errOut, "also installed as a service", "sudo -u yt2aorg yt2aorg "+command)
	}
}

func TestOrdinaryMistakesAreExplainedInHungarian(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("streams: both\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	deps := jobsDeps("hu", &fakeJobService{errGet: domain.ErrJobNotFound})
	deps.Checker, deps.Setup, deps.Prompt = fakeChecker{}, &fakeSetup{}, &fakePrompt{lines: []string{""}, secrets: []string{""}}
	for want, args := range map[string][]string{
		"nincs ilyen azonosítójú feladat":    {"jobs", "show", "nincs"},
		"a hozzáférési kulcs és a titkos":    {"setup", "--skip-tools"},
		"a config.yaml fájl beállításai nem": {"jobs", "list", "--config", filepath.Join(dir, "config.yaml")},
	} {
		if code, _, errOut := runWith(t, deps, args...); code != ExitError || !strings.Contains(errOut, want) {
			t.Errorf("%v: %d, %s", args, code, errOut)
		}
	}
	cause := errors.New("x")
	var err error = &configError{cause}
	if !errors.Is(err, cause) {
		t.Error("the mistake is lost")
	}
}
