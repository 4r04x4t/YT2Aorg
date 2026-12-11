package cli

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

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
				_, err = fmt.Fprintln(cmd.OutOrStdout(),
					u.t("cli.jobs.added", "count", strconv.Itoa(len(jobs))))
				return err
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&flags.collection, "collection", "", "Internet Archive collection")
	fl.StringVar(&flags.cookies, "cookies", "", "Netscape cookies.txt of your own logged-in session")
	fl.StringVar(&flags.proxy, "proxy", "", "proxy URL")
	fl.StringVar(&flags.streams, "streams", "", "mux or separate")
	fl.StringVar(&flags.batchFile, "batch-file", "", "file with one URL per line")
	fl.StringArrayVar(&flags.meta, "meta", nil, "custom metadata key=value (repeatable)")
	fl.StringVar(&flags.sections, "sections", "", "channel sections: "+sectionNames()+" or all")
	return cmd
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
					return err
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
					return err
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
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%d\t%s\t%s\n",
			sanitize(job.ID), sanitize(string(job.State)), job.Attempts,
			formatJobTime(job.NotBefore), sanitize(job.URL))
		if err != nil {
			return err
		}
	}
	return nil
}

func parseJobStates(raw string) ([]domain.JobState, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	allowed := map[domain.JobState]bool{
		domain.JobQueued: true, domain.JobLeased: true, domain.JobDownloading: true,
		domain.JobUploading: true, domain.JobVerifying: true, domain.JobDone: true,
		domain.JobFailed: true, domain.JobSkipped: true, domain.JobBlocked: true,
		domain.JobNeedsSession: true, domain.JobCancelled: true,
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
	return u.t("cli.jobs.detail",
		"id", sanitize(job.ID),
		"url", sanitize(job.URL),
		"state", sanitize(string(job.State)),
		"attempts", strconv.Itoa(job.Attempts),
		"not_before", formatJobTime(job.NotBefore),
		"identifier", sanitize(job.Identifier),
		"item_url", sanitize(job.ItemURL),
		"error_kind", sanitize(job.ErrorKind),
		"error", sanitize(job.ErrorMessage),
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
