package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type jobsFlags struct {
	configPath string
}

func newJobsCmd(deps Deps, u *ui) *cobra.Command {
	var flags jobsFlags
	cmd := &cobra.Command{
		Use:   "jobs",
		Short: "Inspect and control the durable job queue",
		Args:  cobra.NoArgs,
	}
	cmd.PersistentFlags().StringVar(&flags.configPath, "config", "", "configuration file (default: <config dir>/config.yaml)")
	cmd.AddCommand(
		newJobsAddCmd(deps, u, &flags),
		newJobsRunCmd(deps, u, &flags),
		newJobsRestoreCmd(deps, u, &flags),
		newJobsListCmd(deps, u, &flags),
		newJobsShowCmd(deps, u, &flags),
		newJobsRetryCmd(deps, u, &flags),
		newJobsCancelCmd(deps, u, &flags),
		newJobsCollectionCmd(deps, u, &flags),
	)
	return cmd
}

func newJobsAddCmd(deps Deps, u *ui, parent *jobsFlags) *cobra.Command {
	var flags archiveFlags
	cmd := &cobra.Command{
		Use:   "add <url>...",
		Short: "Resolve and enqueue videos without Telegram",
		RunE: func(cmd *cobra.Command, args []string) error {
			list, err := flags.linkList(args)
			if err != nil {
				return err
			}
			if len(list.urls) == 0 {
				return list.broken[0].Err // none of them is a link
			}
			flags.configPath = parent.configPath
			_, options, err := resolveSettings(cmd, deps, flags)
			if err != nil {
				return err
			}
			// The result is printed at the end, and a large channel takes minutes.
			options.OnEvent = func(event app.Event) { u.printEvent(cmd.ErrOrStderr(), event) }
			u.warnTestCollection(cmd.ErrOrStderr(), options.Collection, list.urls...)
			return runJobs(cmd, deps, parent.configPath, func(service JobService) error {
				return u.addJobs(cmd, deps, service, list, options)
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&flags.collection, "collection", "", "Internet Archive collection, required for more than one video: your own, opensource_movies or test_collection")
	fl.StringVar(&flags.cookies, "cookies", "", "Netscape cookies.txt used only to look up the links; the server downloads with the cookies of its own config.yaml")
	fl.StringVar(&flags.proxy, "proxy", "", "proxy URL used only to look up the links; the server downloads with the proxy of its own config.yaml")
	addRouteFlag(cmd, &flags.route)
	fl.StringVar(&flags.streams, "streams", "", "mux or separate")
	fl.StringVar(&flags.batchFile, "batch-file", "", "file with one URL per line")
	fl.StringArrayVar(&flags.meta, "meta", nil, "custom metadata key=value (repeatable)")
	fl.StringVar(&flags.sections, "sections", "", "channel sections: "+sectionNames()+" or all; "+twitchSectionHelp)
	flags.extras.add(cmd, "config.yaml")
	return cmd
}

// addJobs queues the links of list. A link that cannot be queued is named, and the others
// are queued all the same.
func (u *ui) addJobs(cmd *cobra.Command, deps Deps, service JobService, list linkList, options app.Options) error {
	jobs, err := service.Add(cmd.Context(), list.urls, options)
	var left *app.UnqueuedLinksError
	switch {
	case errors.As(err, &left):
	case err != nil:
		return u.addError(err, list.urls)
	}
	refused := list.broken
	if left != nil {
		for _, link := range left.Links {
			refused = append(refused, app.ResultFor(link.URL, link.Err))
		}
	}
	switch {
	case len(jobs) == 0 && len(refused) == 1:
		return errors.New(u.refusal(refused[0]))
	case len(jobs) == 0 && len(refused) == 0:
		return u.nothingAdded(list.urls)
	}
	if slices.ContainsFunc([]string{"cookies", "proxy", "route"}, cmd.Flags().Changed) {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), u.t("cli.jobs.local_access"))
	}
	u.noteOwnQueue(cmd, deps, "jobs", "add")
	if err := u.printAddedJobs(cmd.OutOrStdout(), jobs, refused); err != nil {
		return err
	}
	err = u.printPauses(cmd, service, func(site string) bool {
		return slices.ContainsFunc(jobs, func(job domain.Job) bool {
			return job.ID != "" && app.SiteOf(job.URL) == site // an archived video does not wait
		})
	})
	if err == nil && len(refused) > 0 {
		return errIncomplete
	}
	return err
}

// refusal says why a link cannot be queued, and what helps.
func (u *ui) refusal(link app.Result) string {
	text := u.reasonText(link.Err)
	if key := resultHint(link); key != "" && !errors.As(link.Err, new(*app.SitePausedError)) {
		text += " (" + u.hintText(key, link) + ")"
	}
	return sanitize(text)
}

// printAddedJobs tells what happened to every link: how many jobs are new,
// which of them record a stream, which links already had a job and which videos
// need none.
func (u *ui) printAddedJobs(out io.Writer, jobs []domain.Job, refused []app.Result) error {
	var added int
	var lines []string
	var archived []domain.Job
	for _, job := range jobs {
		if job.ID == "" && job.State == domain.JobSkipped {
			archived = append(archived, job)
			continue
		}
		if job.Existing {
			lines = append(lines, u.existingJob(job))
			continue
		}
		added++
		if line, ok := u.addedStream(job); ok {
			lines = append(lines, line)
			continue
		}
		if job.Kind != domain.JobLive {
			continue
		}
		key := "cli.jobs.added_live"
		if !job.NotBefore.IsZero() {
			key = "cli.jobs.added_scheduled"
		}
		lines = append(lines, u.t(key, "id", sanitize(job.ID), "url", sanitize(job.URL),
			"time", formatJobTime(job.NotBefore)))
	}
	lines = append([]string{u.t("cli.jobs.added", "count", strconv.Itoa(added))}, lines...)
	lines = append(lines, u.archivedJobs(archived)...)
	for _, link := range refused {
		lines = append(lines, u.t("cli.jobs.refused", "url", sanitize(link.URL), "reason", u.refusal(link)))
	}
	_, err := fmt.Fprintln(out, strings.Join(lines, "\n"))
	return err
}

// namedArchived is how many archived videos are named; a channel can have thousands.
const namedArchived = 10

// archivedJobs lists the videos that archive.org has already.
func (u *ui) archivedJobs(videos []domain.Job) []string {
	if len(videos) == 0 {
		return nil
	}
	lines := []string{u.bundle.N(u.lang, "cli.jobs.archived", len(videos), nil)}
	for _, video := range videos[:min(len(videos), namedArchived)] {
		lines = append(lines, u.t("cli.jobs.archived_item", "url", sanitize(video.URL), "item", sanitize(video.ItemURL)))
	}
	if more := len(videos) - namedArchived; more > 0 {
		lines = append(lines, u.t("cli.jobs.archived_more", "count", strconv.Itoa(more)))
	}
	return lines
}

// sitePauser knows the sites that rest after a bot check.
type sitePauser interface {
	SitePauses(ctx context.Context) ([]domain.SitePause, error)
}

// printPauses says which of the wanted sites are paused after a bot check, until
// when, and what helps.
func (u *ui) printPauses(cmd *cobra.Command, service sitePauser, wanted func(site string) bool) error {
	pauses, err := service.SitePauses(cmd.Context())
	if err != nil {
		return err
	}
	for _, pause := range pauses {
		if !wanted(pause.Site) {
			continue
		}
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), "\n"+u.t("cli.jobs.paused",
			"site", sanitize(pause.Site), "time", u.timeLeft(pause.Until))); err != nil {
			return err
		}
	}
	return nil
}

// timeLeft formats a time together with how long it is until then.
func (u *ui) timeLeft(at time.Time) string {
	minutes := max(int(time.Until(at).Round(time.Minute).Minutes()), 0)
	if minutes < 60 {
		return u.t("pause.time_minutes", "time", formatJobTime(at), "minutes", strconv.Itoa(minutes))
	}
	return u.t("pause.time_hours", "time", formatJobTime(at),
		"hours", strconv.Itoa(minutes/60), "minutes", strconv.Itoa(minutes%60))
}

// existingJob says in which state the earlier job of a link is and what the
// user has to do. A blocked job does not run again by itself, and a job that
// waits for the Internet Archive says so.
func (u *ui) existingJob(job domain.Job) string {
	key := "cli.jobs.exists_running"
	switch job.State {
	case domain.JobQueued:
		key = "cli.jobs.exists_queued"
		if job.ErrorKind == app.ArchiveBusyKind || job.ErrorKind == app.ArchiveBusyPartialKind || job.ErrorKind == app.ArchiveDownKind {
			key = "cli.jobs.exists_waiting"
		}
	case domain.JobNeedsSession:
		key = "cli.jobs.exists_needs_session"
	case domain.JobBlocked:
		key = "cli.jobs.exists_blocked"
		switch {
		case unprovenItem(job.ErrorKind):
			key = "cli.jobs.exists_unproven_item"
		case refusedCollection(job):
			return u.t("cli.jobs.exists_refused", "id", sanitize(job.ID), "url", sanitize(job.URL), "collection", sanitize(job.Options.Collection))
		}
	case domain.JobFailed, domain.JobCancelled:
		// The submitter returns such a job only when it has archived a part.
		key = "cli.jobs.exists_part"
	}
	reason := cmp.Or(u.jobHint(job), u.jobProblem(job), job.ErrorKind)
	if job.ErrorKind == "needs_space" { // the hint does not say how much
		reason = u.jobProblem(job) + "; " + u.jobHint(job)
	}
	return u.t(key, "id", sanitize(job.ID), "url", sanitize(job.URL), "state", u.state(job.State),
		"time", u.jobStart(job), "reason", sanitize(reason))
}

// refusedCollection reports a job whose own collection archive.org refused, so that
// another one can help. Everybody may use the community's collection, which is also what a
// job without a collection gets: that refusal is about the account.
func refusedCollection(job domain.Job) bool {
	return job.ErrorKind == "archive_access" && job.Options.Collection != "" && job.Options.Collection != communityCollection
}

const communityCollection = "opensource_movies"

// unprovenItem reports whether kind is that of a job which stopped at an
// existing item because nothing proves that the job created it. An item without
// a video that was there before the job began is the same question: it may be
// left over from an upload whose job database is gone. So is one that lacks only
// smaller files.
func unprovenItem(kind string) bool {
	return kind == "item_ownership_unverified" || kind == "incomplete_item" || kind == app.ProblemSideFiles
}

// sideFiles names the files that an item lacks.
func (u *ui) sideFiles(names []string) string {
	words := make([]string, len(names))
	for i, name := range names {
		words[i] = u.t("cli.side_file." + name)
	}
	return strings.Join(words, ", ")
}

// itemPage is the public page of a job's item, or "" while it has none.
func itemPage(job domain.Job) string {
	if job.ItemURL != "" || job.Identifier == "" {
		return job.ItemURL
	}
	return "https://archive.org/details/" + url.PathEscape(job.Identifier)
}

// jobProblem says in the user's language why a blocked job stopped and what to
// do, what a queued job waits for, or why nothing was left to do for a stream. For
// every other job, and for reasons without a text, it is the stored message.
func (u *ui) jobProblem(job domain.Job) string {
	if reason := u.waitingReason(job); reason != "" {
		return reason
	}
	if job.State == domain.JobDone && job.ErrorKind == app.ExtrasIncompleteKind {
		reason, ok := u.extras().Stored(job.ErrorMessage)
		if !ok {
			reason = job.ErrorMessage
		}
		return u.t("cli.jobs.reason."+app.ExtrasIncompleteKind, "error", reason)
	}
	if problem := u.twitchProblem(job); problem != "" {
		return problem
	}
	if job.State != domain.JobBlocked {
		return u.knownReason(job.ErrorKind, job.ErrorMessage)
	}
	if missing := app.MissingSideFiles(job.ErrorMessage); len(missing) > 0 {
		return u.t("cli.jobs.reason."+app.ProblemSideFiles, "id", job.ID, "url", itemPage(job), "files", u.sideFiles(missing))
	}
	if unprovenItem(job.ErrorKind) {
		return u.t("cli.jobs.reason.item_ownership_unverified", "id", job.ID, "url", itemPage(job))
	}
	switch job.ErrorKind {
	case "other_streams":
		if file, ok := app.UnwantedStream(job.ErrorMessage); ok {
			return u.t("cli.jobs.reason."+job.ErrorKind, "id", job.ID, "url", itemPage(job), "file", file)
		}
	case "stream_not_started", "live_not_finished":
		return u.t("cli.jobs.reason." + job.ErrorKind)
	case app.ArchiveSpamKind, app.ArchiveRefusedKind, app.UploadUnlistedKind:
		return u.t("cli.jobs.reason."+job.ErrorKind, "id", job.ID, "error", job.ErrorMessage)
	case "data_cap":
		if need, dataCap, ok := app.DataCapNeed(job.ErrorMessage); ok {
			return u.t("cli.jobs.reason.data_cap",
				"need", config.ByteSize(max(need, 0)).String(), "cap", config.ByteSize(max(dataCap, 0)).String())
		}
	}
	return u.knownReason(job.ErrorKind, job.ErrorMessage)
}

// waitingReason says what a queued job waits for, or is empty.
func (u *ui) waitingReason(job domain.Job) string {
	if job.State != domain.JobQueued {
		return ""
	}
	switch job.ErrorKind {
	case "upload_pending":
		return u.t("cli.jobs.reason.upload_pending")
	case "data_cap":
		return u.t("cli.jobs.reason.data_cap_wait", "time", formatJobTime(job.NotBefore))
	case "bot_check", "rate_limited":
		return u.t("cli.jobs.reason."+job.ErrorKind, "time", formatJobTime(job.NotBefore))
	case app.ArchiveBusyKind, app.ArchiveDownKind:
		return u.t("cli.jobs.reason." + job.ErrorKind)
	case app.ArchiveBusyPartialKind:
		return u.t("cli.jobs.reason."+job.ErrorKind, "id", job.ID, "url", itemPage(job))
	}
	return ""
}

// jobHint says in the user's language what to do about the problem of an
// unfinished or failed job, or is empty when there is nothing to add to the
// stored message.
func (u *ui) jobHint(job domain.Job) string {
	switch job.State {
	case domain.JobQueued, domain.JobBlocked, domain.JobFailed, domain.JobNeedsSession:
	default:
		return ""
	}
	if job.State == domain.JobQueued && !repairable(job.ErrorKind) {
		return "" // the hint would ask for a retry, which a waiting job does not need
	}
	switch job.ErrorKind {
	case "archive_access":
		if !refusedCollection(job) {
			return u.t("cli.hint.archive_access")
		}
		if job.State == domain.JobQueued {
			return u.t("cli.hint.archive_access_waits", "collection", sanitize(job.Options.Collection))
		}
		return u.t("cli.hint.archive_access_job", "id", sanitize(job.ID), "collection", sanitize(job.Options.Collection))
	case "archive_keys", "identifier_taken", "item_uncertain", "remote_file_differs",
		"item_pending", "cookies_file", "private_link", "access_unverified", "needs_space", "partial_item", "site_unreachable",
		"session_rests", "session_unreadable", "access_unclear", "login_exposed",
		"route_down", "route_not_allowed", "routes_forbidden":
		return u.t("cli.hint." + job.ErrorKind)
	case "disk_full":
		return u.t("cli.hint.needs_space")
	case app.ArchiveDownKind:
		if job.State == domain.JobFailed {
			return u.t("cli.hint.archive_down_job", "id", sanitize(job.ID))
		}
	case "session_age", "session_login", "session_member":
		return u.loginHint("cli.hint."+job.ErrorKind, job)
	case "age_restricted":
		return u.loginHint("cli.hint.server_login", job)
	case "live_interrupted":
		return u.t("cli.hint." + job.ErrorKind)
	}
	return ""
}

// repairable reports a problem that somebody can solve while a job waits.
func repairable(kind string) bool {
	return slices.Contains([]string{"archive_access", "archive_keys", "cookies_file", "disk_full", "needs_space"}, kind)
}

// refusedJob names the state of a job that cannot be retried or cancelled now;
// the store reports such a job like an unknown one.
func (u *ui) refusedJob(ctx context.Context, service JobService, id, key string, err error) error {
	if !errors.Is(err, domain.ErrJobNotFound) {
		return err
	}
	job, getErr := service.Get(ctx, id)
	if getErr != nil || job.ID == "" {
		return err
	}
	return errors.New(u.t(key, "id", sanitize(id), "state", u.state(job.State)))
}

func newJobsShowCmd(deps Deps, u *ui, parent *jobsFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "show <job-id>",
		Short: "Show one job",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runJobs(cmd, deps, parent.configPath, func(service JobService) error {
				job, err := service.Get(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(cmd.OutOrStdout(), u.formatJobDetail(cmd.Context(), service, job))
				return err
			})
		},
	}
}

func newJobsRetryCmd(deps Deps, u *ui, parent *jobsFlags) *cobra.Command {
	var itemIsMine bool
	cmd := &cobra.Command{
		Use:   "retry <job-id>",
		Short: "Queue a blocked, failed or cancelled job again, or run one that waits for the data cap now",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runJobs(cmd, deps, parent.configPath, func(service JobService) error {
				if itemIsMine {
					return u.retryOwnItem(cmd, service, args[0])
				}
				// No job has this name when it is the item of a refusal.
				_, getErr := service.Get(cmd.Context(), args[0])
				if err := service.Retry(cmd.Context(), args[0], time.Now().UTC()); err != nil {
					return u.refusedJob(cmd.Context(), service, args[0], "cli.jobs.not_retryable", err)
				}
				key := "cli.jobs.retried"
				if errors.Is(getErr, domain.ErrJobNotFound) {
					key = "cli.jobs.refusal_forgotten"
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t(key, "id", sanitize(args[0])))
				return err
			})
		},
	}
	cmd.Flags().BoolVar(&itemIsMine, "item-is-mine", false,
		"the job is blocked by an existing archive.org item; you have opened it and it is yours, so this job may complete it")
	return cmd
}

// retryOwnItem shows the item that blocks the job and lets this one job
// complete it. The flag is the user's word that the item is theirs, because
// nothing stored with the job proves it.
func (u *ui) retryOwnItem(cmd *cobra.Command, service JobService, id string) error {
	job, err := service.Get(cmd.Context(), id)
	if err != nil {
		return err
	}
	if job.State != domain.JobBlocked || !unprovenItem(job.ErrorKind) {
		return u.noItemQuestion(job)
	}
	if _, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.jobs.own_item", "url", sanitize(itemPage(job)))); err != nil {
		return err
	}
	err = service.RetryOwnItem(cmd.Context(), job.ID, job.Identifier, time.Now().UTC())
	if errors.Is(err, domain.ErrNoOwnershipQuestion) {
		return u.noItemQuestion(job)
	}
	if err != nil {
		return u.refusedJob(cmd.Context(), service, id, "cli.jobs.not_retryable", err)
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.jobs.own_item_queued", "id", sanitize(job.ID)))
	return err
}

func (u *ui) noItemQuestion(job domain.Job) error {
	return errors.New(u.t("cli.jobs.no_item_question", "id", sanitize(job.ID), "state", u.state(job.State)))
}

func runJobs(cmd *cobra.Command, deps Deps, configPath string, run func(JobService) error) (err error) {
	if deps.NewJobs == nil {
		return errNotWired
	}
	cfg, paths, err := commandConfig(cmd, deps, configPath)
	if err != nil {
		return err
	}
	service, err := deps.NewJobs(cmd.Context(), cfg, paths)
	if err != nil {
		return err
	}
	if service == nil {
		return errors.New("job service dependency returned nil")
	}
	defer func() { err = errors.Join(err, service.Close()) }()
	return run(service)
}

func (u *ui) formatJobDetail(ctx context.Context, service JobService, job domain.Job) string {
	detail := formatJobState(u, job)
	if extras := u.savedExtras(job); extras != "" {
		detail += "\n" + sanitize(extras)
	}
	if u.shortened(job) {
		detail += "\n" + u.t("cli.jobs.detail_original", "error", sanitize(job.ErrorMessage))
	}
	hint := u.jobHint(job)
	if hint != "" {
		detail += "\n" + u.t("cli.hint", "text", hint)
	}
	detail += u.stopDetail(job, hint, u.holdOf(ctx, service, job), time.Now())
	if job.State == domain.JobCancelled && job.Kind == domain.JobLive {
		detail += "\n" + u.t("cli.jobs.cancelled_live", "id", sanitize(job.ID))
	}
	if keeper, ok := service.(interface {
		Downloaded(jobID string) (app.KeptDownload, bool)
	}); ok {
		if kept, found := keeper.Downloaded(job.ID); found {
			key := "cli.jobs.detail_kept"
			if job.State == domain.JobQueued || slices.Contains(app.ActiveStates(), job.State) {
				key = "cli.jobs.detail_kept_waits"
			}
			detail += "\n" + u.t(key, "id", sanitize(job.ID), "path", kept.Path, "size", config.ByteSize(max(kept.Size, 0)).String())
		}
	}
	return detail
}

// savedExtras says what was archived next to the video of a job that is done, and what
// will be for one that is not.
func (u *ui) savedExtras(job domain.Job) string {
	wanted := u.extras().Job(job)
	switch job.State {
	case domain.JobDone:
		if saved := u.extras().Archived(job.Extras); saved != "" {
			return u.t("cli.jobs.detail_saved", "extras", saved)
		}
		if wanted == "" || !job.ExtrasNoted {
			return ""
		}
		return u.t("cli.jobs.detail_saved_none")
	case domain.JobSkipped, domain.JobCancelled:
		return ""
	}
	if wanted == "" {
		return ""
	}
	return u.t("cli.jobs.detail_extras", "extras", wanted)
}

func formatJobState(u *ui, job domain.Job) string {
	return u.t("cli.jobs.detail",
		"id", sanitize(job.ID),
		"url", sanitize(job.URL),
		"state", u.state(job.State),
		"attempts", strconv.Itoa(job.Attempts),
		"not_before", u.jobStart(job),
		"identifier", sanitize(job.Identifier),
		"item_url", sanitize(job.ItemURL),
		"error_kind", sanitize(job.ErrorKind),
		"error", sanitize(u.jobProblem(job)),
		"user_id", strconv.FormatInt(job.UserID, 10),
		"chat_id", strconv.FormatInt(job.ChatID, 10),
		"created_at", formatJobTime(job.CreatedAt),
		"updated_at", formatJobTime(job.UpdatedAt),
		"finished_at", formatJobTime(job.FinishedAt),
	)
}

// formatJobTime writes a time as the clock of this computer shows it.
func formatJobTime(value time.Time) string {
	if value.IsZero() {
		return "-"
	}
	return inZone(value, time.Local)
}

func inZone(value time.Time, zone *time.Location) string {
	return value.In(zone).Format("2006-01-02 15:04 MST")
}
