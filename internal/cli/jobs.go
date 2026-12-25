package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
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

type jobsListFlags struct {
	state  string
	userID int64
	query  string
	limit  int
	offset int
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
		newJobsListCmd(deps, u, &flags),
		newJobsShowCmd(deps, u, &flags),
		newJobsRetryCmd(deps, u, &flags),
		newJobsCancelCmd(deps, u, &flags),
	)
	return cmd
}

func newJobsAddCmd(deps Deps, u *ui, parent *jobsFlags) *cobra.Command {
	var flags archiveFlags
	cmd := &cobra.Command{
		Use:   "add <url>...",
		Short: "Resolve and enqueue videos without Telegram",
		RunE: func(cmd *cobra.Command, args []string) error {
			inputs, err := collectURLs(args, flags.batchFile)
			if err != nil {
				return err
			}
			sections, err := parseSections(flags.sections)
			if err != nil {
				return err
			}
			urls, err := expandLinks(inputs, sections)
			if err != nil {
				return err
			}
			flags.configPath = parent.configPath
			_, options, err := resolveSettings(cmd, deps, flags)
			if err != nil {
				return err
			}
			return runJobs(cmd, deps, parent.configPath, func(service JobService) error {
				jobs, err := service.Add(cmd.Context(), urls, options)
				if err != nil {
					return err
				}
				if cmd.Flags().Changed("cookies") || cmd.Flags().Changed("proxy") {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), u.t("cli.jobs.local_access"))
				}
				return u.printAddedJobs(cmd.OutOrStdout(), jobs)
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&flags.collection, "collection", "", "Internet Archive collection")
	fl.StringVar(&flags.cookies, "cookies", "", "Netscape cookies.txt used only to look up the links; the server downloads with the cookies of its own config.yaml")
	fl.StringVar(&flags.proxy, "proxy", "", "proxy URL used only to look up the links; the server downloads with the proxy of its own config.yaml")
	fl.StringVar(&flags.streams, "streams", "", "mux or separate")
	fl.StringVar(&flags.batchFile, "batch-file", "", "file with one URL per line")
	fl.StringArrayVar(&flags.meta, "meta", nil, "custom metadata key=value (repeatable)")
	fl.StringVar(&flags.sections, "sections", "", "channel sections: "+sectionNames()+" or all")
	flags.extras.add(cmd, "config.yaml")
	return cmd
}

// printAddedJobs tells what happened to every link: how many jobs are new,
// which of them record a stream, and which links already had a job.
func (u *ui) printAddedJobs(out io.Writer, jobs []domain.Job) error {
	var added int
	var lines []string
	for _, job := range jobs {
		if job.Existing {
			lines = append(lines, u.existingJob(job))
			continue
		}
		added++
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
	_, err := fmt.Fprintln(out, strings.Join(lines, "\n"))
	return err
}

// existingJob says in which state the earlier job of a link is and what the
// user has to do. A blocked job does not run again by itself, and a job that
// waits for the Internet Archive says so.
func (u *ui) existingJob(job domain.Job) string {
	key := "cli.jobs.exists_running"
	switch job.State {
	case domain.JobQueued:
		key = "cli.jobs.exists_queued"
		if _, waits := u.waitingReason(job); waits {
			key = "cli.jobs.exists_waiting"
		}
	case domain.JobBlocked:
		key = "cli.jobs.exists_blocked"
	}
	reason := u.jobProblem(job)
	if reason == "" {
		reason = job.ErrorKind
	}
	return u.t(key, "id", sanitize(job.ID), "url", sanitize(job.URL), "state", sanitize(string(job.State)),
		"time", formatJobTime(job.NotBefore), "reason", sanitize(reason))
}

// jobProblem says in the user's language why a blocked job stopped and what to
// do, and why a job waits for the Internet Archive. For every other job, and
// for reasons without a text, it is the stored message.
func (u *ui) jobProblem(job domain.Job) string {
	if job.State == domain.JobDone && job.ErrorKind == app.ExtrasIncompleteKind {
		return u.t("cli.jobs.reason."+app.ExtrasIncompleteKind, "error", job.ErrorMessage)
	}
	if reason, waits := u.waitingReason(job); waits {
		return reason
	}
	if job.State != domain.JobBlocked {
		return job.ErrorMessage
	}
	switch job.ErrorKind {
	case "stream_not_started", "live_not_finished":
		return u.t("cli.jobs.reason." + job.ErrorKind)
	case "item_ownership_unverified":
		return u.t("cli.jobs.reason.item_ownership_unverified", "id", job.ID, "url", jobItemPage(job))
	case app.ArchiveSpamKind, app.ArchiveRefusedKind:
		return u.t("cli.jobs.reason."+job.ErrorKind, "id", job.ID, "error", job.ErrorMessage)
	case "data_cap":
		if need, dataCap, ok := app.DataCapNeed(job.ErrorMessage); ok {
			return u.t("cli.jobs.reason.data_cap",
				"need", config.ByteSize(max(need, 0)).String(), "cap", config.ByteSize(max(dataCap, 0)).String())
		}
	}
	return job.ErrorMessage
}

// waitingReason says in the user's language why a job waits for the Internet
// Archive; ok is false for every other job. Only a queued job still waits: the
// kind stays with a job that was cancelled in the meantime.
func (u *ui) waitingReason(job domain.Job) (reason string, ok bool) {
	if job.State != domain.JobQueued {
		return "", false
	}
	switch job.ErrorKind {
	case app.ArchiveBusyKind:
		return u.t("cli.jobs.reason." + app.ArchiveBusyKind), true
	case app.ArchiveBusyPartialKind:
		return u.t("cli.jobs.reason."+app.ArchiveBusyPartialKind, "id", job.ID, "url", jobItemPage(job)), true
	}
	return "", false
}

// jobItemPage is the archive.org page of a job's item, also when the job only
// knows the identifier, as it does before an upload is verified.
func jobItemPage(job domain.Job) string {
	if job.ItemURL != "" || job.Identifier == "" {
		return job.ItemURL
	}
	return "https://archive.org/details/" + url.PathEscape(job.Identifier)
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
	return errors.New(u.t(key, "id", sanitize(id), "state", sanitize(string(job.State))))
}

func newJobsListCmd(deps Deps, u *ui, parent *jobsFlags) *cobra.Command {
	var flags jobsListFlags
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List jobs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runJobs(cmd, deps, parent.configPath, func(service JobService) error {
				return listJobs(cmd, service, u, flags)
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&flags.state, "state", "", "comma-separated job states")
	fl.Int64Var(&flags.userID, "user", 0, "Telegram user ID")
	fl.StringVar(&flags.query, "query", "", "job ID or URL contains")
	fl.IntVar(&flags.limit, "limit", 50, "maximum rows (1-200)")
	fl.IntVar(&flags.offset, "offset", 0, "rows to skip")
	return cmd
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
				_, err = fmt.Fprintln(cmd.OutOrStdout(), formatJobDetail(u, job))
				return err
			})
		},
	}
}

func newJobsRetryCmd(deps Deps, u *ui, parent *jobsFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "retry <job-id>",
		Short: "Queue a blocked, failed or cancelled job again",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runJobs(cmd, deps, parent.configPath, func(service JobService) error {
				if err := service.Retry(cmd.Context(), args[0], time.Now().UTC()); err != nil {
					return u.refusedJob(cmd.Context(), service, args[0], "cli.jobs.not_retryable", err)
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.jobs.retried", "id", sanitize(args[0])))
				return err
			})
		},
	}
}

func newJobsCancelCmd(deps Deps, u *ui, parent *jobsFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <job-id>",
		Short: "Cancel one job",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runJobs(cmd, deps, parent.configPath, func(service JobService) error {
				if err := service.Cancel(cmd.Context(), args[0]); err != nil {
					return u.refusedJob(cmd.Context(), service, args[0], "cli.jobs.not_cancellable", err)
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.jobs.cancelled", "id", sanitize(args[0])))
				return err
			})
		},
	}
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

func listJobs(cmd *cobra.Command, service JobService, u *ui, flags jobsListFlags) error {
	states, err := parseJobStates(flags.state)
	if err != nil {
		return err
	}
	if flags.limit < 1 || flags.limit > 200 {
		return errors.New("--limit must be 1-200")
	}
	if flags.offset < 0 {
		return errors.New("--offset must be zero or greater")
	}
	jobs, err := service.List(cmd.Context(), domain.JobFilter{
		States: states,
		UserID: flags.userID,
		Query:  flags.query,
	}, domain.JobPage{Limit: flags.limit, Offset: flags.offset})
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.jobs.empty"))
		return err
	}
	if _, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.jobs.header")); err != nil {
		return err
	}
	for _, job := range jobs {
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%d\t%s\t%s\t%s\n",
			sanitize(job.ID), sanitize(string(job.State)), job.Attempts,
			formatJobTime(job.NotBefore), sanitize(job.URL), sanitize(jobReasonKind(job)))
		if err != nil {
			return err
		}
	}
	return nil
}

// jobReasonKind is the last column of the job list: the kind of the problem
// that makes a job wait or that stopped it, so that such a job stands out
// among the others. `jobs show` explains it in words.
func jobReasonKind(job domain.Job) string {
	switch job.State {
	case domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying:
		return "-" // the kind is still that of the run before
	}
	if job.ErrorKind == "" {
		return "-"
	}
	return job.ErrorKind
}

func parseJobStates(raw string) ([]domain.JobState, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	allowed := map[domain.JobState]bool{
		domain.JobQueued: true, domain.JobLeased: true, domain.JobDownloading: true,
		domain.JobUploading: true, domain.JobVerifying: true, domain.JobDone: true,
		domain.JobFailed: true, domain.JobSkipped: true, domain.JobBlocked: true,
		domain.JobCancelled: true,
	}
	parts := strings.Split(raw, ",")
	states := make([]domain.JobState, 0, len(parts))
	for _, part := range parts {
		state := domain.JobState(strings.TrimSpace(part))
		if !allowed[state] {
			return nil, fmt.Errorf("invalid job state %q", state)
		}
		states = append(states, state)
	}
	return states, nil
}

func formatJobDetail(u *ui, job domain.Job) string {
	detail := formatJobState(u, job)
	if extras := u.extras().Settings(job.Kind, job.Options.Comments, job.Options.Chat); extras != "" {
		detail += "\n" + sanitize(u.t("cli.jobs.detail_extras", "extras", extras))
	}
	return detail
}

func formatJobState(u *ui, job domain.Job) string {
	return u.t("cli.jobs.detail",
		"id", sanitize(job.ID),
		"url", sanitize(job.URL),
		"state", sanitize(string(job.State)),
		"attempts", strconv.Itoa(job.Attempts),
		"not_before", formatJobTime(job.NotBefore),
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

func formatJobTime(value time.Time) string {
	if value.IsZero() {
		return "-"
	}
	return value.UTC().Format(time.RFC3339)
}
