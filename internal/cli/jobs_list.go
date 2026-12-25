package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type jobsListFlags struct {
	state  string
	userID int64
	query  string
	limit  int
	offset int
}

func newJobsListCmd(deps Deps, u *ui, parent *jobsFlags) *cobra.Command {
	var flags jobsListFlags
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List jobs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runJobs(cmd, deps, parent.configPath, func(service JobService) error {
				return listJobs(cmd, deps, service, u, flags)
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&flags.state, "state", "", "comma-separated job states: queued, leased, downloading, uploading, verifying, done, failed, skipped, blocked, needs_session, cancelled")
	fl.Int64Var(&flags.userID, "user", 0, "Telegram user ID")
	fl.StringVar(&flags.query, "query", "", "job ID or URL contains")
	fl.IntVar(&flags.limit, "limit", 50, "maximum rows (1-200)")
	fl.IntVar(&flags.offset, "offset", 0, "rows to skip")
	return cmd
}

func listJobs(cmd *cobra.Command, deps Deps, service JobService, u *ui, flags jobsListFlags) error {
	states, err := u.parseJobStates(flags.state)
	if err != nil {
		return err
	}
	if flags.limit < 1 || flags.limit > 200 {
		return errors.New("--limit must be 1-200")
	}
	if flags.offset < 0 {
		return errors.New("--offset must be zero or greater")
	}
	filter := domain.JobFilter{States: states, UserID: flags.userID, Query: flags.query}
	jobs, err := service.List(cmd.Context(), filter, domain.JobPage{Limit: flags.limit, Offset: flags.offset, NextFirst: true})
	if err != nil {
		return err
	}
	if err := u.printUploadHold(cmd, service); err != nil {
		return err
	}
	if len(jobs) == 0 {
		u.noteOwnQueue(cmd, deps, "jobs", "list")
		_, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.jobs.empty"))
		return err
	}
	left, err := u.printQueueState(cmd, service, filter, flags.offset, jobs)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.jobs.header")); err != nil {
		return err
	}
	for _, job := range jobs {
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%d\t%s\t%s\t%s\n",
			sanitize(job.ID), u.state(job.State), job.Attempts,
			u.jobStart(job), sanitize(job.URL), sanitize(jobReasonKind(job)))
		if err != nil {
			return err
		}
	}
	if left > 0 {
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.jobs.more", "count", strconv.Itoa(left),
			"offset", strconv.Itoa(flags.offset+len(jobs)))); err != nil {
			return err
		}
	}
	if err := u.printListedReasons(cmd.OutOrStdout(), jobs, time.Now()); err != nil {
		return err
	}
	return u.printPauses(cmd, service, func(string) bool { return true })
}

// jobReasonKind is the last column of the job list: the kind of the problem
// that makes a job wait or that stopped it, so that such a job stands out
// among the others. `jobs show` explains it in words.
func jobReasonKind(job domain.Job) string {
	if _, waits := app.ArchiveWait(job, time.Now()); waits {
		return app.ArchiveBusyKind
	}
	if job.ErrorKind == "" || slices.Contains(app.ActiveStates(), job.State) {
		return "-" // while a job runs, the kind is still that of the run before
	}
	return job.ErrorKind
}

// printQueueState prints what holds all videos up and the totals of the jobs that
// filter selects, and returns how many of them come after the shown ones.
func (u *ui) printQueueState(
	cmd *cobra.Command, service JobService, filter domain.JobFilter, offset int, shown []domain.Job,
) (left int, err error) {
	// The job that met the problem of the server keeps its place, so it is among the
	// first ones that wait.
	if refused := u.spamHold(cmd.Context(), service); refused != "" {
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), sanitize(u.stops().SpamHold(refused))+"\n"); err != nil {
			return 0, err
		}
	} else if held := slices.IndexFunc(shown, func(job domain.Job) bool {
		return app.OnHold(job) && job.ErrorKind != app.UploadsHeldKind && job.ErrorKind != app.ArchiveSpamKind // see printUploadHold
	}); held >= 0 {
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.jobs.hold", "hint", u.jobHint(shown[held]))+"\n"); err != nil {
			return 0, err
		}
	}
	if err := u.printRefusedCollections(cmd, shown); err != nil {
		return 0, err
	}
	counter, ok := service.(interface {
		CountJobs(ctx context.Context, filter domain.JobFilter) (domain.JobStats, error)
	})
	if !ok {
		return 0, nil
	}
	stats, err := counter.CountJobs(cmd.Context(), filter)
	if err != nil {
		return 0, err
	}
	count := func(states ...domain.JobState) string {
		var total int64
		for _, state := range states {
			total += stats.ByState[state]
		}
		return strconv.FormatInt(total, 10)
	}
	totals := u.t("cli.jobs.totals",
		"active", count(domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying),
		"queued", count(domain.JobQueued), "blocked", count(domain.JobBlocked),
		"done", count(domain.JobDone), "failed", count(domain.JobFailed))
	if stats.ByState[domain.JobNeedsSession] > 0 {
		totals += "\n" + u.t("cli.jobs.totals_login", "count", count(domain.JobNeedsSession))
		needed, err := u.neededLogins(cmd.Context(), service, filter)
		if err != nil {
			return 0, err
		}
		totals += needed
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), totals+"\n")
	return int(stats.Total) - offset - len(shown), err
}

// printUploadHold says that nothing is sent to archive.org until the owner decides about a
// refused upload, what waits for that, and how much room is left for recordings.
func (u *ui) printUploadHold(cmd *cobra.Command, service JobService) error {
	desk, ok := service.(interface {
		HoldState(ctx context.Context) (app.UploadHoldState, error)
	})
	if !ok {
		return nil
	}
	state, err := desk.HoldState(cmd.Context())
	if err != nil || state.Open() {
		return err
	}
	lines := app.HoldLines(func(key string, args map[string]string) string {
		for name, value := range args {
			args[name] = sanitize(value)
		}
		return u.bundle.T(u.lang, key, args)
	}, func(size int64) string { return config.ByteSize(max(size, 0)).String() }, state) // #nosec G115 -- not negative
	return printLines(cmd.OutOrStdout(), append(lines, ""))
}

// printRefusedCollections says which videos wait because archive.org refuses their
// collection, and what helps.
func (u *ui) printRefusedCollections(cmd *cobra.Command, shown []domain.Job) error {
	told := map[string]bool{}
	for _, job := range shown {
		if job.State != domain.JobQueued || job.ErrorKind != "archive_access" || told[job.Options.Collection] {
			continue
		}
		told[job.Options.Collection] = true
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), u.t("cli.jobs.collection_waits", "collection", sanitize(cmp.Or(job.Options.Collection, communityCollection)),
			"hint", u.jobHint(job))+"\n"); err != nil {
			return err
		}
	}
	return nil
}

// neededLogins lists the commands that save the logins for which jobs wait, each of them
// once.
func (u *ui) neededLogins(ctx context.Context, service JobService, filter domain.JobFilter) (string, error) {
	filter.States = []domain.JobState{domain.JobNeedsSession}
	jobs, err := service.List(ctx, filter, domain.JobPage{Limit: 200})
	if err != nil {
		return "", err
	}
	var hints []string
	for _, job := range jobs {
		if hint := u.jobHint(job); hint != "" && !slices.Contains(hints, hint) {
			hints = append(hints, hint)
		}
	}
	const shown = 5
	text := ""
	for _, hint := range hints[:min(len(hints), shown)] {
		text += "\n  " + hint
	}
	return text, nil
}

// jobStateError reports a name that is no state of a job.
type jobStateError struct{ state string }

func (e *jobStateError) Error() string { return fmt.Sprintf("invalid job state %q", e.state) }

func allJobStates() []domain.JobState {
	return []domain.JobState{
		domain.JobQueued, domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying, domain.JobDone,
		domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobNeedsSession, domain.JobCancelled,
	}
}

// stateNames lists the states as --state takes them, with the names that the list shows.
func (u *ui) stateNames() []string {
	var names []string
	for _, state := range allJobStates() {
		name := string(state)
		if shown := u.state(state); shown != name {
			name += " (" + shown + ")"
		}
		names = append(names, name)
	}
	return names
}

// parseJobStates reads a list of states. It takes the names in the language of the user
// as well, because these are what the list shows.
func (u *ui) parseJobStates(raw string) ([]domain.JobState, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	states := make([]domain.JobState, 0, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(part)
		at := slices.IndexFunc(allJobStates(), func(state domain.JobState) bool {
			return strings.EqualFold(name, string(state)) || strings.EqualFold(name, u.state(state))
		})
		if at < 0 {
			return nil, &jobStateError{state: name}
		}
		states = append(states, allJobStates()[at])
	}
	return states, nil
}
