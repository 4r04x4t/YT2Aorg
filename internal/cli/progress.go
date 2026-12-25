package cli

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// printEvent prints one progress line, with the place of the video in a longer run.
func (u *ui) printEvent(w io.Writer, ev app.Event) {
	name := ev.Identifier
	if name == "" {
		name = ev.URL
	}
	if ev.Title != "" {
		name += " (" + ev.Title + ")"
	}
	if ev.Detail != "" {
		name = ev.Detail
	}
	line := u.t("cli.event."+string(ev.Kind), "name", sanitize(name),
		"count", strconv.Itoa(ev.Count), "total", strconv.Itoa(ev.Total), "time", u.waitText(ev.Wait))
	if ev.Kind == app.EventArchiveBusy {
		line = u.t("stop.archive_waits", "name", sanitize(name), "time", u.waitText(ev.Wait))
	}
	if ev.Of > 1 && ev.Position > 0 {
		line = fmt.Sprintf("[%d/%d] %s", ev.Position, ev.Of, line)
	}
	_, _ = fmt.Fprintln(w, line)
}

// waitText is a pause in minutes and seconds.
func (u *ui) waitText(wait time.Duration) string {
	seconds := int(wait.Round(time.Second).Seconds())
	if seconds < 60 {
		return u.t("cli.wait_seconds", "seconds", strconv.Itoa(seconds))
	}
	return u.t("cli.wait_minutes", "minutes", strconv.Itoa(seconds/60), "seconds", strconv.Itoa(seconds%60))
}

// printReport prints one line per video and the totals. A channel section that
// is not there gets a line, but it is no video and does not count. Nor does the
// video that was in work when the user stopped the run. Videos that were not started
// after a block share one line: there can be thousands. plan tells when Twitch deletes the
// planned ones.
func (u *ui) printReport(w io.Writer, rep app.Report, plan twitchPlan, stopped bool) {
	var videos app.Report
	var left []app.Result
	for _, r := range rep.Results {
		if stopped && interrupted(r) {
			u.printInterrupted(w, r)
			continue
		}
		if errors.Is(r.Err, app.ErrNotAttempted) {
			left = append(left, r)
		} else {
			u.printResult(w, r)
			u.printDeletion(w, r, plan)
		}
		if r.Status != app.StatusSkipped || !errors.Is(r.Err, domain.ErrSectionMissing) {
			videos.Results = append(videos.Results, r)
		}
	}
	u.printNotStarted(w, left)
	n := func(s app.Status) string { return strconv.Itoa(videos.Count(s)) }
	_, _ = fmt.Fprintln(w, "\n"+u.t("cli.summary", "done", n(app.StatusDone), "planned", n(app.StatusPlanned),
		"skipped", n(app.StatusSkipped), "blocked", n(app.StatusBlocked), "failed", n(app.StatusFailed)))
	switch {
	case stopped:
		u.printHowToGoOn(w, rep)
	case len(left) > 0 && errors.Is(left[0].Err, domain.ErrBotCheck):
		_, _ = fmt.Fprintln(w, "\n"+u.t("cli.go_on.bot_check"))
	case len(left) > 0 && errors.Is(left[0].Err, domain.ErrArchiveSpam):
		u.printLeft(w, rep)
	case len(left) > 0:
		_, _ = fmt.Fprintln(w, "\n"+u.t("cli.go_on.repaired"))
		if _, known := app.EarliestTry(left[0].Err); known {
			_, _ = fmt.Fprintln(w, u.stops().WithoutJob(left[0]).Next)
		}
	default:
		u.printLeft(w, rep)
	}
}

// printNotStarted counts the videos that a run left out after a block. The video that
// met it has a line of its own, with the reason and the hint, unless the run began with
// the block.
func (u *ui) printNotStarted(w io.Writer, left []app.Result) {
	if len(left) == 0 {
		return
	}
	cause := strings.TrimPrefix(left[0].Err.Error(), app.ErrNotAttempted.Error()+": ")
	text, known := u.kindReason(app.ErrorKind(left[0].Err), cause)
	if !known {
		text = cause
	}
	_, _ = fmt.Fprintf(w, "%-10s %s\n", u.t("cli.status."+string(app.StatusBlocked)),
		sanitize(u.bundle.N(u.lang, "cli.not_started", len(left), map[string]string{"reason": text})))
}

// planNotes says after a dry run what it did not look at, and that the real run needs a
// collection.
func (u *ui) planNotes(opts app.Options, rep app.Report, videos int) []outputLine {
	var notes []outputLine
	if rep.FromListing > 0 {
		notes = append(notes, outputLine{Reason: "listing", Text: u.bundle.N(u.lang, "cli.plan_from_listing", rep.FromListing, nil)})
	}
	if opts.DryRun && opts.Collection == "" && videos > 1 {
		notes = append(notes, outputLine{Reason: "no_collection", Text: u.t("cli.collection_plan", "choices", u.t("cli.collection_choices"))})
	}
	return notes
}
