package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// jobsCancelFlags choose the jobs to cancel when they are not named.
type jobsCancelFlags struct {
	state, query string
	yes          bool
}

func newJobsCancelCmd(deps Deps, u *ui, parent *jobsFlags) *cobra.Command {
	var flags jobsCancelFlags
	cmd := &cobra.Command{
		Use:   "cancel [job-id]...",
		Short: "Cancel jobs, for example all of a channel that was queued by mistake",
		Long: "Cancel the named jobs, or with --state and --query all that match. The number is shown\n" +
			"and has to be confirmed first; --yes skips the question. What is on archive.org stays there.\n\n" +
			"  yt2aorg jobs cancel --state queued\n" +
			"  yt2aorg jobs cancel --query youtube.com",
		RunE: func(cmd *cobra.Command, args []string) error {
			chosen := flags.state != "" || flags.query != ""
			if chosen == (len(args) > 0) {
				return errors.New(u.t("cli.jobs.cancel_what"))
			}
			return runJobs(cmd, deps, parent.configPath, func(service JobService) error {
				if chosen {
					return u.cancelMatching(cmd, deps, service, flags)
				}
				return u.cancelJobs(cmd, service, args)
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&flags.state, "state", "", "cancel the jobs in these states, for example queued or blocked (comma-separated)")
	fl.StringVar(&flags.query, "query", "", "cancel the jobs whose ID or URL contains this")
	fl.BoolVar(&flags.yes, "yes", false, "do not ask before several jobs are cancelled")
	return cmd
}

// cancelJobs cancels the named jobs. One that cannot be cancelled does not keep the
// others.
func (u *ui) cancelJobs(cmd *cobra.Command, service JobService, ids []string) error {
	var failed error
	for _, id := range ids {
		job, getErr := service.Get(cmd.Context(), id)
		if err := service.Cancel(cmd.Context(), id); err != nil {
			err = u.refusedJob(cmd.Context(), service, id, "cli.jobs.not_cancellable", err)
			if len(ids) == 1 {
				return err
			}
			failed = errIncomplete
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s\n", sanitize(id), u.errorText(err))
			continue
		}
		key := "cli.jobs.cancelled"
		if errors.Is(getErr, domain.ErrJobNotFound) {
			key = "cli.jobs.hold_lifted"
		}
		lines := []string{u.t(key, "id", sanitize(id))}
		if getErr == nil && job.Kind == domain.JobLive {
			lines = append(lines, u.t("cli.jobs.cancelled_live", "id", sanitize(id)))
		}
		if err := printLines(cmd.OutOrStdout(), lines); err != nil {
			return err
		}
	}
	return failed
}

// cancelMatching cancels the unfinished jobs that the flags choose, after a question that
// names their number.
func (u *ui) cancelMatching(cmd *cobra.Command, deps Deps, service JobService, flags jobsCancelFlags) error {
	states, err := u.parseJobStates(flags.state)
	if err != nil {
		return err
	}
	if len(states) == 0 {
		states = append(app.UnfinishedStates(), domain.JobFailed)
	}
	ids, err := matchingJobs(cmd, service, domain.JobFilter{States: states, Query: flags.query})
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return printLines(cmd.OutOrStdout(), []string{u.t("cli.jobs.cancel_none")})
	}
	if !flags.yes {
		if confirmed, err := u.confirmed(cmd, deps, "cli.jobs.cancel_ask", len(ids)); err != nil || !confirmed {
			return errors.Join(err, printLines(cmd.OutOrStdout(), []string{u.t("cli.jobs.cancel_kept")}))
		}
	}
	cancelled := 0
	for _, id := range ids {
		err := service.Cancel(cmd.Context(), id)
		if errors.Is(err, domain.ErrJobNotFound) {
			continue // it has ended in the meantime
		}
		if err != nil {
			return err
		}
		cancelled++
	}
	return printLines(cmd.OutOrStdout(), []string{u.bundle.N(u.lang, "cli.jobs.cancelled_many", cancelled, nil)})
}

// matchingJobs returns the IDs of all jobs that filter selects.
func matchingJobs(cmd *cobra.Command, service JobService, filter domain.JobFilter) ([]string, error) {
	const page = 200
	var ids []string
	for {
		jobs, err := service.List(cmd.Context(), filter, domain.JobPage{Limit: page, Offset: len(ids)})
		if err != nil {
			return nil, err
		}
		for _, job := range jobs {
			ids = append(ids, job.ID)
		}
		if len(jobs) < page {
			return ids, nil
		}
	}
}

// confirmed asks a question that names a number, and reports whether the answer is yes.
func (u *ui) confirmed(cmd *cobra.Command, deps Deps, question string, count int) (bool, error) {
	if deps.Prompt == nil {
		return false, errNotWired
	}
	answer, err := deps.Prompt.Line(cmd.Context(), u.bundle.N(u.lang, question, count, nil))
	if err != nil {
		return false, err
	}
	answer = strings.TrimSpace(answer)
	return strings.EqualFold(answer, "y") || strings.EqualFold(answer, u.t("prompt.yes")), nil
}

func newJobsCollectionCmd(deps Deps, u *ui, parent *jobsFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "change-collection <old> <new>",
		Short: "Give all waiting and blocked jobs of one collection another one",
		Long: "Give every waiting or blocked job of one collection another one, for example because its\n" +
			"name was mistyped or archive.org refuses it. Jobs that were blocked for that reason run\n" +
			"again. A job of which archive.org already holds a part keeps its collection.\n" +
			"For the new videos of a watched channel, use: yt2aorg channels set <channel-id> --collection <new>",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !app.ValidCollection(args[1]) {
				return errors.New(u.t("cli.error.collection", "name", sanitize(args[1])))
			}
			return runJobs(cmd, deps, parent.configPath, func(service JobService) error {
				changed, err := service.ChangeCollection(cmd.Context(), domain.CollectionChange{From: args[0], To: args[1]})
				if err != nil {
					return err
				}
				u.noteOwnQueue(cmd, deps, "jobs", "change-collection")
				if changed == 0 {
					return printLines(cmd.OutOrStdout(), []string{u.t("cli.jobs.collection_unchanged", "from", sanitize(args[0]))})
				}
				return printLines(cmd.OutOrStdout(), []string{u.bundle.N(u.lang, "cli.jobs.collection_changed", changed,
					map[string]string{"to": sanitize(args[1])})})
			})
		},
	}
}
