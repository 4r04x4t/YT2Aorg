// Package stops puts into words why a job, the queue or a run stands still: the
// cause, what the user can do, and when it goes on by itself or that it does not.
//
// It is the one source of these texts for the command line, the log and the Google
// Colab notebook. The causes are those of the web interface, web.problem.<key>.reason;
// everything else is in the catalogs <language>.stops.json. The keys are those of
// app.ProblemKeys.
package stops

import (
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// Texts explains in one language.
type Texts struct {
	Bundle *i18n.Bundle
	Lang   string
	// Clock writes a time for the reader; nil writes it in UTC.
	Clock func(time.Time) string
}

// NotInNotebook lists the problem keys that cannot happen in the notebook: it has no
// cookies file, no data cap and no private folder, and it records no streams.
func NotInNotebook() []string {
	return []string{
		app.ProblemKeptPrivate, app.ProblemCookiesFile, "data_cap", "live_interrupted", "live_handed_over", app.ProblemNoEnd,
	}
}

// Cause says what the problem key means.
func (t Texts) Cause(key string) string { return t.text("web.problem."+key+".reason", nil) }

// Action says what somebody can do about the problem of job on the computer that runs
// YT2Aorg.
func (t Texts) Action(key string, job domain.Job) string {
	return t.text("stop."+key+".do", map[string]string{"site": app.SiteOf(job.URL)})
}

// NotebookAction is Action for the notebook, which has no command line. It is empty for
// a key of NotInNotebook.
func (t Texts) NotebookAction(key string) string {
	if slices.Contains(NotInNotebook(), key) {
		return ""
	}
	return t.text("stop."+key+".notebook", nil)
}

// Job explains why job stands still. A job that runs has something to explain only while
// its upload waits for the archive.
func (t Texts) Job(job domain.Job, now time.Time) app.StopText {
	key := app.ProblemOf(job)
	if _, waits := app.ArchiveWait(job, now); waits {
		key = app.ArchiveBusyKind
	}
	return app.StopText{Cause: t.Cause(key), Action: t.Action(key, job), Next: t.Next(job, now)}
}

// Next says when job goes on by itself, or that it does not.
func (t Texts) Next(job domain.Job, now time.Time) string {
	until, waits := app.ArchiveWait(job, now)
	switch job.State {
	case domain.JobQueued:
		switch {
		case app.OnHold(job):
			return t.when("repaired", nil)
		case job.ErrorKind == "archive_access":
			return t.when("collection", nil)
		case !job.NotBefore.After(now):
			return t.when("turn", nil)
		}
		until = job.NotBefore
	case domain.JobNeedsSession:
		return t.when("login", nil)
	case domain.JobBlocked, domain.JobFailed:
		if job.ErrorKind == app.ArchiveSpamKind {
			return t.when("spam", map[string]string{"id": job.ID})
		}
		return t.when("retry", map[string]string{"id": job.ID})
	default:
		if !waits {
			return t.when("over", nil)
		}
	}
	return t.when("at", map[string]string{"time": t.clock(until)})
}

// SpamHold explains why no job starts while the refusal of name, a job or an item, is
// not settled.
func (t Texts) SpamHold(name string) string {
	job := domain.Job{ID: name, State: domain.JobBlocked, ErrorKind: app.ArchiveSpamKind}
	return t.text("stop.hold.spam", map[string]string{
		"name": name, "do": t.Action(app.ArchiveSpamKind, job), "when": t.Next(job, time.Time{}),
	})
}

func (t Texts) when(name string, args map[string]string) string {
	return t.text("stop.when."+name, args)
}

func (t Texts) text(key string, args map[string]string) string { return t.Bundle.T(t.Lang, key, args) }

func (t Texts) clock(at time.Time) string {
	if t.Clock != nil {
		return t.Clock(at)
	}
	return at.UTC().Format(time.RFC3339)
}
