package cli

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// twitchSectionHelp completes the help of --sections.
const twitchSectionHelp = "for Twitch: broadcasts, highlights, uploads, clips or all (default broadcasts)"

// chosenLinks turns the inputs of a command into the links that are looked up.
// sections is the value of --sections. Its names are those of the site that a
// channel link leads to: YouTube and Twitch have different ones.
func chosenLinks(inputs []string, sections string) ([]string, error) {
	onTwitch := func(input string) bool {
		target, _ := links.Twitch(input)
		return wholeTwitchChannel(target)
	}
	youtube, err := parseSections(sections)
	if err != nil && (!slices.ContainsFunc(inputs, onTwitch) || slices.ContainsFunc(inputs, youtubeChannel)) {
		return nil, err
	}
	var urls []string
	for _, input := range inputs {
		var found []string
		if target, _ := links.Twitch(input); wholeTwitchChannel(target) {
			found, err = twitchAddresses(target.Login, sections)
		} else {
			found, err = expandLinks([]string{input}, youtube)
		}
		if err != nil {
			return nil, err
		}
		urls = append(urls, found...)
	}
	return urls, nil
}

// wholeTwitchChannel reports a link to a Twitch channel that names no part of it.
func wholeTwitchChannel(target links.TwitchTarget) bool {
	return target.Kind == links.TwitchChannel &&
		target.Canonical == links.TwitchSectionURL(target.Login, links.TwitchBroadcasts)
}

func youtubeChannel(input string) bool {
	target, err := links.Parse(input)
	return err == nil && target.Kind == links.KindChannel && target.Section == ""
}

// twitchAddresses returns one address for each selected section of a channel.
// Without a selection that is the channel itself: its past broadcasts and the
// stream that runs now.
func twitchAddresses(login, sections string) ([]string, error) {
	if strings.TrimSpace(sections) == "" {
		return []string{links.TwitchSectionURL(login, links.TwitchBroadcasts)}, nil
	}
	var urls []string
	for _, name := range strings.Split(sections, ",") {
		chosen := links.TwitchSections()
		if name = strings.TrimSpace(name); name != "all" {
			section, ok := links.ParseTwitchSection(name)
			if !ok {
				return nil, fmt.Errorf("--sections: a Twitch channel has no section %q (use %s, live or all)",
					name, strings.Join(app.TwitchSectionNames(), ", "))
			}
			chosen = []links.TwitchSection{section}
		}
		for _, section := range chosen {
			if url := links.TwitchSectionURL(login, section); !slices.Contains(urls, url) {
				urls = append(urls, url)
			}
		}
	}
	return urls, nil
}

func fromTwitch(address string) bool {
	_, ok := links.Twitch(address)
	return ok
}

// warnTestCollection warns before a video goes to a place that does not keep it
// while Twitch deletes the original.
func (u *ui) warnTestCollection(w io.Writer, collection string, urls ...string) {
	if app.NobodyKeeps(collection, urls...) {
		_, _ = fmt.Fprintln(w, u.t("cli.twitch.test_collection"))
	}
}

// warnTwitchChannel tells what the settings of a watched channel can lose.
func (u *ui) warnTwitchChannel(w io.Writer, channel domain.Channel) {
	if slices.Contains(channel.Options.Sections, string(links.TwitchBroadcasts)) {
		u.warnTestCollection(w, channel.Collection, channel.URL)
	}
	if app.SkipsStreams(channel) {
		_, _ = fmt.Fprintln(w, u.t("cli.channels.skips_streams"))
	}
}

// resultHint returns the message key of a hint for the outcome of one video.
func resultHint(r app.Result) string {
	key := hintKey(r.Err)
	target, onTwitch := links.Twitch(r.URL)
	switch {
	case key == "cli.hint.members_choice" && onTwitch:
		return "cli.hint.subscribers_only"
	case key != "":
		return key
	case errors.Is(r.Err, app.ErrLiveKept):
		return "cli.hint.live_kept"
	case errors.Is(r.Err, app.ErrLiveNotFinished) && target.Kind == links.TwitchStream:
		return "cli.hint.live_record"
	case errors.Is(r.Err, app.ErrLiveNotFinished) && onTwitch:
		return "cli.hint.live_wait"
	case errors.Is(r.Err, domain.ErrNotLive):
		return "cli.hint.not_live"
	}
	return ""
}

// twitchPlan prints when Twitch deletes the planned past broadcasts.
type twitchPlan struct {
	now time.Time
	// oldest is the day of the oldest past broadcast that the channel shows, or
	// zero when the run does not know that.
	oldest time.Time
}

// newTwitchPlan looks for the oldest broadcast of the run. Only the list of a
// channel's broadcasts says how long the channel keeps them: a highlight among
// them would make a channel look as if it kept everything for 60 days.
func newTwitchPlan(urls []string, rep app.Report) twitchPlan {
	plan := twitchPlan{now: time.Now()}
	if len(urls) != 1 {
		return plan
	}
	target, _ := links.Twitch(urls[0])
	if !wholeTwitchChannel(target) && target.Section != links.TwitchBroadcasts {
		return plan
	}
	for _, r := range rep.Results {
		// What is archived already says as much about the channel as what is planned.
		day := r.StartedAt
		if day.IsZero() {
			day = plannedDay(r)
		}
		if !day.IsZero() && (plan.oldest.IsZero() || day.Before(plan.oldest)) {
			plan.oldest = day
		}
	}
	return plan
}

// plannedDay is the day of a planned Twitch video, or zero for everything else. Of a
// video that was only listed, the start of its stream is known.
func plannedDay(r app.Result) time.Time {
	target, _ := links.Twitch(r.URL)
	if r.Status != app.StatusPlanned || target.Kind != links.TwitchVideo {
		return time.Time{}
	}
	day, err := time.Parse(time.DateOnly, r.Metadata.Get("date"))
	if err != nil {
		return r.StartedAt.UTC().Truncate(24 * time.Hour)
	}
	return day
}

func (u *ui) printDeletion(w io.Writer, r app.Result, plan twitchPlan) {
	deletion := twitch.DeletionOf(plannedDay(r), plan.oldest, plan.now)
	if deletion.Latest.IsZero() {
		return
	}
	key := "cli.twitch.deletes_between"
	if deletion.Earliest.Equal(deletion.Latest) {
		key = "cli.twitch.deletes_on"
	}
	_, _ = fmt.Fprintln(w, "           "+u.t(key,
		"earliest", deletion.Earliest.Format(time.DateOnly), "latest", deletion.Latest.Format(time.DateOnly)))
}

// addedStream describes a new job for a Twitch stream that runs now; ok is false
// for every other job.
func (u *ui) addedStream(job domain.Job) (line string, ok bool) {
	key := ""
	target, _ := links.Twitch(job.URL)
	switch {
	case job.AwaitsEnd:
		key = "cli.jobs.added_kept"
	case job.Kind == domain.JobLive && target.Kind == links.TwitchStream:
		key = "cli.jobs.added_from_now"
	default:
		return "", false
	}
	return u.t(key, "id", sanitize(job.ID), "url", sanitize(job.URL)), true
}

// twitchProblem explains the outcome of a job in the words of Twitch, or is empty.
func (u *ui) twitchProblem(job domain.Job) string {
	switch {
	case job.ErrorKind == "members_only" && fromTwitch(job.URL):
		return u.t("cli.jobs.reason.subscribers_only")
	case job.ErrorKind == app.RecordingIncompleteKind:
		return u.t("cli.jobs.reason." + job.ErrorKind)
	case job.State == domain.JobSkipped && (job.ErrorKind == "not_live" || job.ErrorKind == "live_handed_over"):
		return u.t("cli.jobs.reason." + job.ErrorKind)
	}
	return ""
}

// addError adds in the user's language what to do about links that cannot be queued.
func (u *ui) addError(err error, urls []string) error {
	for _, url := range urls {
		if len(urls) > 1 && !strings.Contains(err.Error(), "resolve "+url+":") {
			continue
		}
		if key := resultHint(app.Result{URL: url, Err: err}); key != "" {
			return fmt.Errorf("%w (%s)", err, u.t(key, "site", sanitize(app.SiteOf(url))))
		}
	}
	return err
}

// nothingAdded is the error for links behind which no video was found.
func (u *ui) nothingAdded(urls []string) error {
	key := "cli.jobs.none"
	if slices.ContainsFunc(urls, fromTwitch) {
		key = "cli.jobs.none_twitch"
	}
	return errors.New(u.t(key))
}

// jobStart says when a job runs. The time of a past broadcast is the start of its
// stream, which only decides about the order.
func (u *ui) jobStart(job domain.Job) string {
	if until, waits := app.ArchiveWait(job, time.Now()); waits {
		return formatJobTime(until)
	}
	if job.State != domain.JobQueued {
		return "-" // it runs, or it does not run again by itself
	}
	if !job.NotBefore.After(time.Now()) {
		return u.t("cli.jobs.due")
	}
	return formatJobTime(job.NotBefore)
}

// twitchNotes describes the state of a watched Twitch channel.
func (u *ui) twitchNotes(videos app.ChannelVideoStates) []string {
	var notes []string
	if videos.OverLimit > 0 {
		notes = append(notes, u.t("cli.channels.over_limit", "count", strconv.Itoa(videos.OverLimit)))
	}
	if !videos.NextDeletion.IsZero() {
		key := "cli.channels.deletes_between"
		if videos.NextDeletionFrom.Equal(videos.NextDeletion) {
			key = "cli.channels.deletes_on"
		}
		notes = append(notes, u.t(key, "earliest", videos.NextDeletionFrom.UTC().Format(time.DateOnly), "latest", videos.NextDeletion.UTC().Format(time.DateOnly)))
	}
	if videos.Health.Trouble != "" {
		notes = append(notes, u.t("cli.channels.trouble_"+string(videos.Health.Trouble),
			"count", strconv.Itoa(videos.Health.Failures), "since", formatJobTime(videos.Health.Since)))
	}
	return notes
}

// addedUnchecked warns when Twitch did not say whether a new channel exists.
func (u *ui) addedUnchecked(cmd *cobra.Command, service ChannelService, id string) {
	if videos, err := service.VideoStates(cmd.Context(), id); err == nil && videos.Health.Trouble != "" {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), u.t("cli.channels.unchecked"))
	}
}
