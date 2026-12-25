package stops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// catalog returns the texts of one language alone: a Bundle shows English for a text
// that is missing.
func catalog(t *testing.T, lang string) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "i18n", "locales", lang+"*.json"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	all := map[string]string{}
	for _, file := range files {
		raw, err := os.ReadFile(file) // #nosec G304 -- a file of the project
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &all); err != nil {
			t.Fatal(file, err)
		}
	}
	return all
}

// kindOf is the name under which a job stores the problem key.
func kindOf(key string) string {
	kinds := map[string]string{
		"age": "age_restricted", "space": "needs_space", app.ProblemUnprovenItem: "item_ownership_unverified",
		app.ProblemSubscribersOnly: "members_only", app.ProblemGeneric: "unknown",
	}
	if kind, other := kinds[key]; other {
		return kind
	}
	return key
}

// place is somewhere the owner can look. Its three parts name the texts there; the
// time comes from the state of the job, see TestEveryStateSaysWhenItGoesOn.
type place struct {
	name string
	// cause and action return the key of the text about a problem.
	cause, action func(key string) string
	// not lists the problems that cannot appear there.
	not []string
}

func named(start, end string) func(string) string {
	return func(key string) string { return start + key + end }
}

// places are all places where a stopped or waiting video is explained. Whoever adds one
// adds it here.
func places() []place {
	cause, action := named("web.problem.", ".reason"), named("stop.", ".do")
	archived := []string{app.ProblemExtras, app.ProblemNoEnd} // the video itself is done
	return []place{
		{"jobs list, jobs show, archive", cause, action, nil},
		{"JSON output", cause, action, nil},
		{"log", cause, action, nil},
		{"web interface, stopped", cause, named("web.problem.", ".step"), nil},
		{"Telegram bot", named("bot.reason_", ""), named("bot.step_", ""), archived},
		{"Colab screen and report.txt", cause, named("stop.", ".notebook"), NotInNotebook()},
	}
}

// TestEveryReasonIsCompleteInEveryPlace fails for a new reason without a cause and an
// action in both languages in one of the places. app.ProblemKeys has every reason:
// TestEveryErrorKindIsExplained and TestEveryDomainErrorHasAKind of the package app fail
// for one that is not in it.
func TestEveryReasonIsCompleteInEveryPlace(t *testing.T) {
	t.Parallel()
	english := catalog(t, "en")
	for _, lang := range i18n.Supported() {
		texts := catalog(t, lang)
		for _, place := range places() {
			for _, key := range app.ProblemKeys() {
				if slices.Contains(place.not, key) {
					continue
				}
				for _, name := range []string{place.cause(key), place.action(key)} {
					switch text := strings.TrimSpace(texts[name]); {
					case text == "":
						t.Errorf("%s, %s, reason %s: the text %s is missing", lang, place.name, key, name)
					case lang != "en" && text == english[name]:
						t.Errorf("%s, %s, reason %s: %s is not translated", lang, place.name, key, name)
					}
				}
			}
		}
	}
}

// TestEveryReasonOfTheProgramHasShortWords covers the lines of `archive` and `jobs run`.
func TestEveryReasonOfTheProgramHasShortWords(t *testing.T) {
	t.Parallel()
	// The first three have whole sentences instead, and the last one the message itself.
	own := []string{app.ProblemSubscribersOnly, app.ProblemExtras, app.ProblemNoEnd, app.ProblemGeneric}
	for _, lang := range i18n.Supported() {
		texts := catalog(t, lang)
		for _, key := range app.ProblemKeys() {
			if !slices.Contains(own, key) && texts["cli.reason."+kindOf(key)] == "" {
				t.Errorf("%s: cli.reason.%s is missing", lang, kindOf(key))
			}
		}
	}
}

// ends are the holds of the whole queue and the ends of a run or of the server, with
// the texts that tell about them in each place.
func ends() map[string][]string {
	hold := func(kind string) []string {
		return []string{
			"web.notice." + kind + ".title", "web.notice." + kind + ".step", "cli.run.end.held_" + kind, "bot.repair_" + kind,
		}
	}
	return map[string][]string{
		"keys rejected":        hold(app.ProblemArchiveKeys),
		"disk full":            append(hold(app.ProblemDiskFull)[:3:3], "bot.step_disk_full"),
		"cookies file":         hold(app.ProblemCookiesFile),
		"spam hold":            {"web.notice.archive_spam.title", "web.notice.archive_spam.step", "cli.run.end.held_archive_spam", "bot.spam_hold", "bot.spam_hold_user", "stop.hold.spam", "stop.notebook.spam", "web.job.on_hold_spam"},
		"waits":                {"cli.run.end.waits", "web.notice.waiting.title.one", "web.notice.waiting.title.other", "web.notice.waiting.next", "bot.waiting_reason", "bot.wait_step", "bot.wait_turn"},
		"collection refused":   {"cli.run.end.refused"},
		"run stopped":          {"cli.run.end.stopped", "cli.stopped.again"},
		"copy taken over":      {"cli.run.end.taken_over", "cli.run.copy_taken_over"},
		"copy in use":          {"cli.run.copy_in_use"},
		"copy damaged":         {"cli.run.copy_damaged"},
		"copy unreachable":     {"cli.run.copy_unreachable"},
		"backup copy failed":   {"stop.backup"},
		"part missing":         {"cli.run.not_ready", "web.notice.part_missing.title", "web.notice.part_missing.step"},
		"technical problem":    {"stop.run_failed", "stop.notebook.failed"},
		"busy during upload":   {"stop.archive_waits", "bot.wait_archive", "web.job.archive_busy"},
		"server stopped":       {"stop.server", "stop.server_failed"},
		"Colab session ended":  {"stop.notebook.limit", "stop.notebook.saved_off"},
		"videos without a run": {"stop.end.problems", "stop.end.left"},
		"end of a run":         {"stop.end.waits.cause", "stop.end.stopped.cause", "stop.end.taken_over.cause", "stop.end.taken_over.do", "stop.when.run_stopped"},
		"waits behind a hold":  {"stop.hold.queue"},
	}
}

func TestEveryEndHasItsTexts(t *testing.T) {
	t.Parallel()
	for _, lang := range i18n.Supported() {
		texts := catalog(t, lang)
		for end, names := range ends() {
			for _, name := range names {
				if strings.TrimSpace(texts[name]) == "" {
					t.Errorf("%s, %s: %s is missing", lang, end, name)
				}
			}
		}
	}
}

// TestEveryStateSaysWhenItGoesOn renders the explanation of every reason in every state
// that stands still.
func TestEveryStateSaysWhenItGoesOn(t *testing.T) {
	t.Parallel()
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	at := now.Add(2 * time.Hour)
	for _, lang := range i18n.Supported() {
		texts := Texts{Bundle: bundle, Lang: lang}
		for _, key := range app.ProblemKeys() {
			for _, job := range []domain.Job{
				{State: domain.JobQueued, NotBefore: at}, {State: domain.JobQueued}, {State: domain.JobNeedsSession},
				{State: domain.JobBlocked}, {State: domain.JobFailed}, {State: domain.JobSkipped}, {State: domain.JobDone},
				{State: domain.JobUploading, Options: domain.JobOptions{ArchiveBusyUntil: at}},
			} {
				job.ID, job.URL, job.ErrorKind = "job-1", "https://www.youtube.com/watch?v=aaaaaaaaaaa", kindOf(key)
				if key == app.ProblemSubscribersOnly {
					job.URL = "https://www.twitch.tv/videos/1"
				}
				got := texts.Job(job, now)
				for part, text := range map[string]string{"cause": got.Cause, "action": got.Action, "next": got.Next} {
					if text == "" || strings.HasPrefix(text, "stop.") || strings.HasPrefix(text, "web.") || strings.Contains(text, "{") {
						t.Errorf("%s, %s, %s: the %s is %q", lang, key, job.State, part, text)
					}
				}
			}
		}
	}
}

func TestNext(t *testing.T) {
	t.Parallel()
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	later := now.Add(time.Hour)
	busy := domain.JobOptions{ArchiveBusyUntil: later}
	for name, tt := range map[string]struct {
		job  domain.Job
		want string
	}{
		"waits":           {domain.Job{State: domain.JobQueued, ErrorKind: "data_cap", NotBefore: later}, "by itself at 2026-12-25T13:00:00Z"},
		"its turn":        {domain.Job{State: domain.JobQueued, ErrorKind: "cancelled", NotBefore: now}, "as soon as it is its turn"},
		"on hold":         {domain.Job{State: domain.JobQueued, ErrorKind: "archive_keys", NotBefore: later}, "as soon as this is solved"},
		"collection":      {domain.Job{State: domain.JobQueued, ErrorKind: "archive_access", NotBefore: later}, "another collection"},
		"login":           {domain.Job{State: domain.JobNeedsSession, ErrorKind: "session_age"}, "as soon as a login"},
		"blocked":         {domain.Job{ID: "j", State: domain.JobBlocked, ErrorKind: "unavailable"}, "does not go on by itself. To try it again, run: `yt2aorg jobs retry j`"},
		"spam":            {domain.Job{ID: "j", State: domain.JobBlocked, ErrorKind: "archive_spam"}, "nor any other video goes on by itself"},
		"skipped":         {domain.Job{State: domain.JobSkipped, ErrorKind: "members_only"}, "Nothing more happens"},
		"upload waits":    {domain.Job{State: domain.JobUploading, Options: busy}, "by itself at 2026-12-25T13:00:00Z"},
		"upload goes on":  {domain.Job{State: domain.JobUploading, Options: domain.JobOptions{ArchiveBusyUntil: now}}, "Nothing more happens"},
		"blocked for now": {domain.Job{ID: "j", State: domain.JobBlocked, ErrorKind: "bot_check", Options: busy}, "does not go on by itself"},
	} {
		if got := (Texts{Bundle: bundle, Lang: "en"}).Next(tt.job, now); !strings.Contains(got, tt.want) {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
	hold := Texts{Bundle: bundle, Lang: "en"}.SpamHold("job-9")
	for _, want := range []string{"queue is on hold", "(job-9)", "info@archive.org", "yt2aorg jobs retry job-9", "yt2aorg jobs cancel job-9"} {
		if !strings.Contains(hold, want) {
			t.Errorf("%q lacks %q", hold, want)
		}
	}
}

// Colab forbids remote proxies, and nobody can enter a command in the notebook.
func TestNotebookTextsFitTheNotebook(t *testing.T) {
	t.Parallel()
	for _, lang := range i18n.Supported() {
		for name, text := range catalog(t, lang) {
			if !strings.HasPrefix(name, "stop.") || !strings.Contains(name, "notebook") && !strings.HasPrefix(name, "stop.when.step") {
				continue
			}
			for _, unfit := range []string{"proxy", "VPN", "`yt2aorg", "yt2aorg jobs", "yt2aorg setup", "config.yaml"} {
				if strings.Contains(strings.ToLower(text), strings.ToLower(unfit)) {
					t.Errorf("%s: %s names %q: %s", lang, name, unfit, text)
				}
			}
		}
	}
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	text := Texts{Bundle: bundle, Lang: "en"}.NotebookAction("bot_check")
	if !strings.Contains(text, "your own server or a computer at home") {
		t.Errorf("after a bot check: %q", text)
	}
}
