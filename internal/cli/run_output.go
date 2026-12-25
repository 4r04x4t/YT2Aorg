package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/stops"
)

// Types of an outputLine.
const (
	// lineStep is about the video that is worked on. The next step replaces it.
	lineStep = "step"
	// lineResult is what became of one video or link.
	lineResult = "result"
	// lineWait says that and why nothing happens for a while.
	lineWait = "wait"
	// lineNote is any other news.
	lineNote = "note"
	// lineCheck is one check of `yt2aorg check`. Its status is ok, warn or fail.
	lineCheck = "check"
	// lineEnd is the last line of a run.
	lineEnd = "end"
)

// outputLine is one line of what a run prints. With --json it is written as one
// JSON object, so that another program, such as the Google Colab notebook, can
// show it in its own way. Text is what a person would read, in the language of
// the messages.
type outputLine struct {
	Type string `json:"type"`
	Text string `json:"text"`
	// Hint tells what to do.
	Hint string `json:"hint,omitempty"`
	// Step is an app.EventKind.
	Step string `json:"step,omitempty"`
	// Status is an app.Status, or "later" for a video that is tried again. For
	// the end it is an app.QueueEnd, "planned", a RestoreHow or the status of a
	// runRefusal.
	Status string `json:"status,omitempty"`
	// Reason is the error kind.
	Reason string `json:"reason,omitempty"`
	// Cause, Action and Next say in whole sentences why something stands still, what the
	// user can do, and when it goes on by itself or that it does not.
	Cause  string `json:"cause,omitempty"`
	Action string `json:"action,omitempty"`
	Next   string `json:"goes_on,omitempty"`
	// Detail is the technical message behind the reason, in English.
	Detail     string `json:"detail,omitempty"`
	Job        string `json:"job,omitempty"`
	Title      string `json:"title,omitempty"`
	Identifier string `json:"identifier,omitempty"`
	URL        string `json:"url,omitempty"`
	ItemURL    string `json:"item_url,omitempty"`
	// Collections are those of an item that existed before, also when the upload goes on.
	Collections []string `json:"collections,omitempty"`
	// LeftOut says that the user has cancelled this refused upload.
	LeftOut bool `json:"left_out,omitempty"`
	// Number and Total place the video in the run.
	Number int `json:"number,omitempty"`
	Total  int `json:"total,omitempty"`
	// Left is how many videos still wait at the end, and NeedLogin how many more wait
	// until the user adds a login.
	Left      int `json:"left,omitempty"`
	NeedLogin int `json:"need_login,omitempty"`
	// WaitSeconds is how long it takes until the next video can run.
	WaitSeconds int64 `json:"wait_seconds,omitempty"`
	// Counts holds the number of results by status.
	Counts map[string]int `json:"counts,omitempty"`
	// Plan sums up a dry run.
	Plan *planTotals `json:"plan,omitempty"`
	// Held is the refused upload that keeps every other one from starting.
	Held *heldUpload `json:"held,omitempty"`
}

// planTotals is the size of a plan. The unknown counts are videos whose length or
// size nobody has told, so that the sums are too low.
type planTotals struct {
	Videos        int   `json:"videos"`
	Seconds       int64 `json:"seconds"`
	Bytes         int64 `json:"bytes"`
	UnknownLength int   `json:"unknown_length,omitempty"`
	UnknownSize   int   `json:"unknown_size,omitempty"`
	// FromListing counts the videos whose pages were not looked at. For GuessedSize of
	// them the size is worked out from their length and the videos that were looked at.
	FromListing int `json:"from_listing,omitempty"`
	GuessedSize int `json:"guessed_size,omitempty"`
	// Unfinished counts uploads that were cut off and go on, and TooLarge videos
	// that do not fit on the disk. Neither is in the numbers above.
	Unfinished int `json:"unfinished,omitempty"`
	TooLarge   int `json:"too_large,omitempty"`
	// Lists counts the links to channels, playlists and other lists.
	Lists int `json:"lists,omitempty"`
	// Taken is how many videos count for the limit. The same limit takes the same
	// videos again.
	Taken int `json:"taken,omitempty"`
}

func planOf(rep app.Report) planTotals {
	total := planTotals{
		Unfinished: rep.Count(app.StatusUnfinished), Lists: rep.Lists, Taken: rep.Taken, FromListing: rep.FromListing,
	}
	var length time.Duration
	perSecond := bytesPerSecond(rep)
	for _, r := range rep.Results {
		if r.Listed && r.Size == 0 && perSecond > 0 && r.Duration > 0 {
			r.Size = int64(perSecond * r.Duration.Seconds())
			total.GuessedSize++
		}
		if r.Status != app.StatusPlanned {
			if errors.Is(r.Err, domain.ErrNeedsSpace) {
				total.TooLarge++
			}
			continue
		}
		total.Videos++
		length += r.Duration
		total.Bytes += r.Size
		if r.Duration == 0 {
			total.UnknownLength++
		}
		if r.Size == 0 {
			total.UnknownSize++
		}
	}
	total.Seconds = int64(length / time.Second)
	return total
}

// bytesPerSecond is how large the videos are whose pages were looked at, or 0 when
// their sites do not tell. The other videos of a channel are mostly of the same kind.
func bytesPerSecond(rep app.Report) float64 {
	var bytes, seconds float64
	for _, r := range rep.Results {
		if r.Status == app.StatusPlanned && !r.Listed && r.Size > 0 && r.Duration > 0 {
			bytes += float64(r.Size)
			seconds += r.Duration.Seconds()
		}
	}
	if seconds == 0 {
		return 0
	}
	return bytes / seconds
}

// runOutput prints the lines of a run.
type runOutput struct {
	u    *ui
	out  io.Writer
	json bool
}

func (o runOutput) print(line outputLine) {
	line.Title = sanitize(line.Title)
	if o.json {
		encoder := json.NewEncoder(o.out)
		encoder.SetEscapeHTML(false)
		_ = encoder.Encode(line)
		return
	}
	_, _ = fmt.Fprintln(o.out, line.Text)
	if line.Type == lineResult && line.ItemURL != "" && !strings.Contains(line.Text, line.ItemURL) {
		_, _ = fmt.Fprintln(o.out, "  "+sanitize(line.ItemURL))
	}
	if line.Hint != "" {
		_, _ = fmt.Fprintln(o.out, "  "+o.u.t("cli.hint", "text", line.Hint))
	}
	if line.Type != lineResult || line.Next == "" {
		return
	}
	if line.Hint == "" && line.Status != string(app.StatusSkipped) {
		_, _ = fmt.Fprintln(o.out, "  "+o.u.t("stop.line.do", "text", line.Action))
	}
	_, _ = fmt.Fprintln(o.out, "  "+o.u.t("stop.line.when", "text", line.Next))
}

// step prints a progress event; number and total are 0 when they are unknown.
func (o runOutput) step(ev app.Event, number, total int) {
	text := o.u.t("cli.run.step."+string(ev.Kind),
		"name", sanitize(cmp.Or(ev.Detail, ev.Title, ev.Identifier, ev.URL)),
		"count", strconv.Itoa(ev.Count), "total", strconv.Itoa(ev.Total), "time", o.lengthText(ev.Wait))
	if ev.Kind == app.EventArchiveBusy {
		text = o.u.t("stop.archive_waits", "name", sanitize(cmp.Or(ev.Title, ev.Identifier, ev.URL)), "time", o.lengthText(ev.Wait))
	}
	switch ev.Kind {
	case app.EventWarning, app.EventRemoved, app.EventLeftover:
		o.print(outputLine{Type: lineNote, Text: text})
		return
	case app.EventDone:
		return // the result says more
	}
	if number > 0 {
		text = fmt.Sprintf("%d/%d  %s", number, total, text)
	}
	o.print(outputLine{
		Type: lineStep, Text: text, Step: string(ev.Kind), Title: ev.Title, Identifier: ev.Identifier, URL: ev.URL,
		Number: number, Total: total,
	})
}

// result prints what became of a video. job is nil when it has none.
func (o runOutput) result(r app.Result, job *domain.Job) {
	line := outputLine{
		Type: lineResult, Status: string(r.Status), Title: r.Title, Identifier: r.Identifier, URL: r.URL, ItemURL: r.ItemURL,
		Collections: r.Collections,
	}
	name := sanitize(cmp.Or(r.Title, r.Identifier, r.URL))
	switch {
	case job != nil && job.State == domain.JobQueued:
		line.Status = "later"
		line.Text = o.u.t("cli.run.later", "name", name, "reason", o.reason(r, job))
	case r.Status == app.StatusPlanned:
		line.Text = o.u.t("cli.run.planned", "name", name, "length", o.lengthText(r.Duration), "size", o.sizeText(r.Size))
	case errors.Is(r.Err, domain.ErrAlreadyArchived) && slices.Contains(r.Collections, trialCollection):
		line.Text = o.u.t("cli.run.skipped_trial", "name", name)
	case r.Status == app.StatusDone, r.Status == app.StatusUnfinished, errors.Is(r.Err, domain.ErrAlreadyArchived):
		line.Text = o.u.t("cli.run."+string(r.Status), "name", name)
	default:
		line.Text = o.u.t("cli.run."+string(r.Status)+"_reason", "name", name, "reason", o.reason(r, job))
	}
	if r.Err != nil {
		line.Reason, line.Hint = app.ErrorKind(r.Err), o.hint(r, job)
		line.Detail = sanitize(r.Err.Error())
		if !errors.Is(r.Err, domain.ErrAlreadyArchived) {
			line.explain(o.resultText(r, job, time.Now()))
		}
	}
	if job != nil {
		line.Job, line.Identifier = job.ID, cmp.Or(line.Identifier, job.Identifier)
		line.LeftOut = job.State == domain.JobCancelled
		if unprovenItem(line.Reason) {
			line.ItemURL = itemPage(*job)
		}
	}
	o.print(line)
	for _, warning := range r.Warnings {
		o.print(outputLine{Type: lineNote, Text: "  " + sanitize(o.u.t("cli.extras.warning", "text", o.u.extras().Warning(warning)))})
	}
}

// trialCollection is the collection of archive.org for trying things out. Its
// items are removed after about 30 days.
const trialCollection = "test_collection"

// runReasons are the error kinds that have words of their own here. The others have those
// of the other commands, see ui.kindReason.
func runReasons() []string {
	return []string{
		"unsupported_url", "unavailable", "live_not_finished", "needs_space", "disk_full", "bot_check", "age_restricted",
		"members_only", "access_unverified", "archive_keys", "archive_access", "incomplete_download", "partial_item",
		"site_unreachable", "session_age", "session_login", "session_member", "session_rests", "session_unreadable",
		"kept_private", "private_content", "access_unclear", "login_exposed", "not_live",
	}
}

func (o runOutput) reason(r app.Result, job *domain.Job) string {
	if kind := app.ErrorKind(r.Err); slices.Contains(runReasons(), kind) {
		return o.u.t("cli.run.reason." + kind)
	}
	if job != nil && job.State == domain.JobBlocked {
		if text := o.u.jobProblem(*job); text != "" {
			return sanitize(text)
		}
	}
	if r.Err == nil {
		return ""
	}
	if text, known := o.u.kindReason(app.ErrorKind(r.Err), r.Err.Error()); known {
		return sanitize(text)
	}
	text := o.u.reasonText(r.Err)
	if text != r.Err.Error() {
		return text
	}
	if o.json {
		return o.u.t("cli.run.reason.unknown") // the detail has a field of its own
	}
	return sanitize(text)
}

func (o runOutput) hint(r app.Result, job *domain.Job) string {
	if job != nil && job.State == domain.JobBlocked && unprovenItem(job.ErrorKind) {
		return "" // the reason tells everything
	}
	if job != nil && (errors.As(r.Err, new(*app.SentEarlierError)) || errors.Is(r.Err, domain.ErrUploadUnanswered)) {
		return "" // the job waits, or its reason names the command
	}
	key := resultHint(r)
	switch {
	case key == "", job != nil && errors.Is(r.Err, app.ErrLiveNotFinished): // the job waits for the end of the stream
		return ""
	case job != nil && job.State == domain.JobQueued && !siteAsksForPause(r.Err) && !repairable(app.ErrorKind(r.Err)):
		return "" // the job tries again, so there is nothing to retry
	case job != nil && job.State == domain.JobNeedsSession:
		return o.u.loginHint(key, *job)
	}
	return o.u.hintText(key, r)
}

// waiting prints that the run pauses until next may run.
func (o runOutput) waiting(next domain.Job, pause time.Duration) {
	key := "cli.run.wait.retry"
	switch {
	case next.State != domain.JobQueued:
		key = "cli.run.wait.lease"
	case next.ErrorKind == "upload_pending":
		key = "cli.run.wait.upload_pending"
	case next.ErrorKind == "bot_check":
		key = "cli.run.wait.bot_check"
	}
	cause := ""
	if next.State == domain.JobQueued && next.ErrorKind != "upload_pending" { // that text says it itself
		cause = o.waitCause(next)
	}
	o.print(outputLine{
		Type: lineWait, Reason: next.ErrorKind, Job: next.ID, Identifier: next.Identifier, URL: next.URL,
		WaitSeconds: int64(pause / time.Second),
		Text:        cause + o.u.t(key, "time", o.lengthText(pause)),
	})
}

// unseen prints what a limit left out.
func (o runOutput) unseen(unseen app.Unseen) {
	if unseen == (app.Unseen{}) {
		return
	}
	o.print(outputLine{Type: lineNote, Reason: "limit", Text: o.u.t("cli.run.unseen",
		"videos", strconv.Itoa(unseen.Videos), "links", strconv.Itoa(unseen.Links))})
}

// closed prints what was not looked at because its site wants to be left alone.
func (o runOutput) closed(closed app.ClosedLinks) {
	if closed.Until.IsZero() {
		return
	}
	o.print(outputLine{Type: lineNote, Reason: "bot_check", Text: o.u.t("cli.run.closed",
		"count", strconv.Itoa(closed.Count), "time", o.lengthText(time.Until(closed.Until)))})
}

// planned prints the sums of a dry run.
func (o runOutput) planned(queue app.QueuePlan) {
	rep, closed := queue.Report, queue.Closed
	plan := planOf(rep)
	text := o.u.t("cli.run.plan", "videos", strconv.Itoa(plan.Videos),
		"length", o.lengthText(time.Duration(plan.Seconds)*time.Second), "size", o.sizeText(plan.Bytes))
	switch {
	case plan.Videos == 0:
		text = o.u.t("cli.run.plan_none")
	case plan.UnknownLength+plan.UnknownSize > 0:
		text += " " + o.u.t("cli.run.plan_unknown", "count", strconv.Itoa(max(plan.UnknownLength, plan.UnknownSize)))
	}
	if plan.GuessedSize > 0 {
		text += " " + o.u.t("cli.run.plan_guessed", "count", strconv.Itoa(plan.GuessedSize))
	}
	if plan.Unfinished > 0 {
		text += " " + o.u.t("cli.run.plan_unfinished", "count", strconv.Itoa(plan.Unfinished))
	}
	if queue.Held.ID != "" {
		text += " " + o.u.t("cli.run.plan_held", "id", sanitize(queue.Held.ID))
	}
	line := outputLine{Type: lineEnd, Status: string(app.StatusPlanned), Text: text, Plan: &plan, Counts: countResults(rep), Held: heldBy(queue.Held)}
	if !closed.Until.IsZero() {
		line.Reason, line.WaitSeconds = "bot_check", int64(time.Until(closed.Until)/time.Second)
	}
	o.print(line)
}

// archiveEvent prints a step of `yt2aorg archive`.
func (o runOutput) archiveEvent(ev app.Event) {
	if o.json {
		o.step(ev, ev.Position, ev.Of)
		return
	}
	o.u.printEvent(o.out, ev)
}

// archived prints the end of `yt2aorg archive`, and for programs also the results.
// notes are about a plan. After an error there is no end line, because the run did not
// come to its end.
func (o runOutput) archived(rep app.Report, dryRun bool, err error, notes []outputLine) {
	for _, r := range rep.Results {
		if o.json {
			o.result(r, nil)
		}
	}
	o.unseen(rep.Unseen)
	if err == nil {
		o.notes(notes)
	}
	switch {
	case err != nil:
	case dryRun && (o.json || rep.Count(app.StatusPlanned) > 0):
		o.planned(app.QueuePlan{Report: rep})
	case o.json:
		o.print(o.archiveEnd(rep))
	}
}

func (o runOutput) notes(notes []outputLine) {
	for _, note := range notes {
		note.Type = lineNote
		o.print(note)
	}
}

// ended prints why a run of the queue ended and what it did. now is the time of
// the end.
func (o runOutput) ended(rep app.QueueReport, now time.Time) {
	line := outputLine{
		Type: lineEnd, Status: string(rep.End), Reason: rep.Problem, Left: rep.Left.Videos, Counts: countResults(rep.Report),
		Held: heldBy(rep.HeldBy),
	}
	parts := []string{o.u.t("cli.summary",
		"done", strconv.Itoa(rep.Count(app.StatusDone)), "planned", strconv.Itoa(rep.Count(app.StatusPlanned)),
		"skipped", strconv.Itoa(rep.Count(app.StatusSkipped)), "blocked", strconv.Itoa(rep.Count(app.StatusBlocked)),
		"failed", strconv.Itoa(rep.Count(app.StatusFailed)))}
	key := "cli.run.end." + string(rep.End)
	pause := rep.Left.NextAt.Sub(now)
	cause := ""
	if rep.End == app.QueueWaits {
		cause = o.waitCause(rep.Left.Next)
		line.Reason, line.WaitSeconds = rep.Left.Next.ErrorKind, int64(pause/time.Second)
		switch line.Reason {
		case "bot_check":
			key += "_bot_check"
		case "live_not_finished", "stream_not_started":
			key += "_live_not_finished"
		}
	}
	if rep.Problem != "" {
		key += "_" + rep.Problem
	}
	parts = append(parts, cause+o.u.t(key, "time", o.lengthText(pause), "left", strconv.Itoa(rep.Left.Videos), "id", sanitize(rep.Held)))
	if rep.End == app.QueueRefused {
		line.Reason = "archive_access"
	}
	line.explain(o.endText(rep, line.Reason, now))
	if rep.End == app.QueueWaits && line.Reason != "" && rep.Left.Next.URL != "" {
		parts = append(parts, stops.Sentence(line.Action))
	}
	if rep.Left.Streams > 0 {
		parts = append(parts, o.u.t("cli.run.streams_left", "count", strconv.Itoa(rep.Left.Streams)))
	}
	if rep.Left.NeedSession > 0 {
		line.NeedLogin = rep.Left.NeedSession
		parts = append(parts, o.u.t("cli.run.logins_left", "count", strconv.Itoa(rep.Left.NeedSession)))
	}
	line.Text = strings.Join(parts, "\n")
	if o.json {
		line.Text = strings.Join(parts[1:], " ") // the counts have a field of their own
	}
	o.print(line)
}

func countResults(rep app.Report) map[string]int {
	counts := map[string]int{}
	for _, r := range rep.Results {
		counts[string(r.Status)]++
	}
	return counts
}

// lengthText writes a time span with units that every language uses.
func (o runOutput) lengthText(d time.Duration) string {
	switch {
	case d <= 0:
		return "?"
	case d < time.Minute:
		return strconv.Itoa(int(max(d.Round(time.Second), time.Second)/time.Second)) + " s"
	}
	minutes := int(d.Round(time.Minute) / time.Minute)
	if minutes < 60 {
		return strconv.Itoa(minutes) + " min"
	}
	return fmt.Sprintf("%d h %02d min", minutes/60, minutes%60)
}

func (o runOutput) sizeText(bytes int64) string {
	if bytes <= 0 {
		return "?"
	}
	return config.ByteSize(bytes).String()
}
