package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

// QueueRunner works through the job queue in the foreground.
type QueueRunner interface {
	// Plan tells what a run would do with urls and changes nothing.
	Plan(ctx context.Context, urls []string, opts app.Options) (app.QueuePlan, error)
	// Fill queues the next videos behind urls. replace drops what still waits
	// from an earlier list.
	Fill(ctx context.Context, urls []string, opts app.Options, replace bool) (app.Filled, error)
	// Run archives the videos of the queue one after another and ends when
	// nothing is left that can run soon.
	Run(ctx context.Context) (app.QueueReport, error)
	Close() error
}

// QueueRunOptions are the settings of a QueueRunner.
type QueueRunOptions struct {
	// Backup is the directory that gets a copy of the queue whenever something
	// important has changed; "" means none.
	Backup string
	// MaxWait is the longest pause between two videos that is waited for.
	MaxWait time.Duration
	// The functions tell how it goes.
	OnStep    func(app.QueueStep)
	OnOutcome func(app.QueueOutcome)
	OnWait    func(next domain.Job, pause time.Duration)
	// OnProblem reports a copy that could not be written.
	OnProblem func(error)
}

// defaultMaxWait covers every pause of a job that goes on by itself: retries,
// and the wait until archive.org lists an upload, are at most half an hour
// apart. After a bot check the pause is an hour or more.
const defaultMaxWait = 35 * time.Minute

type jobsRunFlags struct {
	archiveFlags
	replace bool
	backup  string
	maxWait time.Duration
}

func newJobsRunCmd(deps Deps, u *ui, parent *jobsFlags) *cobra.Command {
	var f jobsRunFlags
	cmd := &cobra.Command{
		Use:   "run [url]...",
		Short: "Archive what waits in the queue, then end",
		Long: "Add the videos behind the given links to the queue, archive everything that waits\n" +
			"there, one complete video after another, and end. No server, bot or web interface\n" +
			"is started. Without links it works on what is already in the queue.\n\n" +
			"Unlike `yt2aorg archive`, an interrupted run loses nothing: the same command goes on\n" +
			"and finishes an upload that was cut off. With --backup that even works on another\n" +
			"computer, see `yt2aorg jobs restore`. After a bot check the site is left alone, also\n" +
			"by --dry-run and by the next run. Live streams are left to `yt2aorg serve`.\n\n" +
			"An upload that archive.org has refused is never sent again here. Only `yt2aorg jobs retry`\n" +
			"does that. While its spam check has refused one, no video starts.\n\n" +
			"Your saved login sessions are used where a video needs one; without one it waits, see\n" +
			"`yt2aorg sessions add`. Videos for members only are left out unless you chose otherwise.\n\n" +
			"Exit codes: 0 everything archived or skipped, 1 error, 3 some videos are left.",
		RunE: func(cmd *cobra.Command, args []string) error {
			f.configPath = parent.configPath
			return runQueue(cmd, deps, u, f, args)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.collection, "collection", "", "Internet Archive collection, required for more than one video: your own, opensource_movies or test_collection")
	fl.StringVar(&f.cookies, "cookies", "", "Netscape cookies.txt of your own logged-in session")
	fl.StringVar(&f.proxy, "proxy", "", "proxy URL (http, https, socks5, socks5h); takes the place of the proxy and the routes in config.yaml")
	addRouteFlag(cmd, &f.route)
	fl.StringVar(&f.streams, "streams", "", "mux (join best video and audio losslessly) or separate")
	fl.StringVar(&f.batchFile, "batch-file", "", "file with one URL per line (# starts a comment)")
	fl.StringArrayVar(&f.meta, "meta", nil, "custom metadata key=value (repeatable)")
	fl.StringVar(&f.sections, "sections", "", "channel sections for channel links: "+sectionNames()+" or all (default videos,shorts,streams); "+twitchSectionHelp)
	f.addLimit(cmd)
	f.extras.add(cmd, "config.yaml")
	fl.BoolVar(&f.dryRun, "dry-run", false, "show what would be done, without downloading or queueing anything (needs no access keys); of a channel or a long list only the first video is looked at")
	fl.BoolVar(&f.planDetails, "plan-details", false, "with --dry-run: look at every video, which takes as many requests to the site as archiving")
	fl.BoolVar(&f.replace, "replace-waiting", false,
		"drop videos of earlier links that wait and have not begun, so that the queue holds only the links of now")
	fl.StringVar(&f.backup, "backup", "", "directory for a copy of the queue without your logins, updated after every important change (a mounted cloud drive is fine); one computer at a time can use it")
	fl.DurationVar(&f.maxWait, "max-wait", defaultMaxWait, "end when the next video may only run after a longer pause than this")
	return cmd
}

func runQueue(cmd *cobra.Command, deps Deps, u *ui, f jobsRunFlags, args []string) (err error) {
	if deps.NewQueueRun == nil || deps.ServerStatus == nil || deps.Paths == nil {
		return errNotWired
	}
	if f.planDetails && !f.dryRun {
		return errPlanDetails
	}
	list, err := f.list(args)
	if err != nil {
		return err
	}
	cfg, opts, err := resolveSettings(cmd, deps, f.archiveFlags)
	if err != nil {
		return err
	}
	paths, err := deps.Paths()
	if err != nil {
		return err
	}
	u.noteMembersFlag(cmd, cfg.IncludeMembersOnly)
	out := runOutput{u: u, out: cmd.OutOrStdout(), json: f.json}
	if !f.dryRun {
		if err := out.ready(cmd, deps, cfg, paths); err != nil {
			return out.refused(err)
		}
	}
	runner, err := deps.NewQueueRun(cmd.Context(), cfg, paths, out.queueOptions(f))
	if err != nil {
		return out.refused(err)
	}
	defer func() { err = errors.Join(err, runner.Close()) }()
	for _, broken := range list.broken {
		out.result(broken, nil)
	}
	if app.NobodyKeeps(opts.Collection, list.urls...) {
		out.print(outputLine{Type: lineNote, Text: u.t("cli.twitch.test_collection")})
	}
	if f.dryRun {
		return out.refused(out.plan(cmd.Context(), runner, list, opts))
	}
	return out.refused(out.workOff(cmd.Context(), runner, list, opts, f.replace))
}

// linkList holds the links of a run, and those that cannot be links to a video.
type linkList struct {
	urls   []string
	broken []app.Result
}

// usable returns why the links cannot be archived with these options.
func (l linkList) usable(opts app.Options) error {
	switch {
	case len(l.urls) == 0:
		return l.broken[0].Err // none of them is a link
	case len(l.urls) > 1 && opts.Collection == "" && !opts.DryRun:
		return app.ErrCollectionRequired
	}
	return nil
}

// list is linkList for a run that needs no links.
func (f jobsRunFlags) list(args []string) (linkList, error) {
	if len(args) == 0 && f.batchFile == "" {
		return linkList{}, nil
	}
	return f.linkList(args)
}

// linkList returns the links of the arguments and of the batch file, one for each section
// of a channel. One mistake in a long list must not keep the others from being archived.
func (f archiveFlags) linkList(args []string) (linkList, error) {
	inputs, err := collectURLs(args, f.batchFile)
	if err != nil {
		return linkList{}, err
	}
	var (
		list   linkList
		usable []string
	)
	for _, input := range inputs {
		if _, err := links.Parse(input); err != nil {
			list.broken = append(list.broken, app.ResultFor(input, fmt.Errorf("%s: %w", input, err)))
			continue
		}
		usable = append(usable, input)
	}
	if len(usable) > 0 {
		list.urls, err = chosenLinks(usable, f.sections)
	}
	return list, err
}

// queueOptions shows on out how a run goes.
func (o runOutput) queueOptions(f jobsRunFlags) QueueRunOptions {
	return QueueRunOptions{
		Backup:    f.backup,
		MaxWait:   f.maxWait,
		OnStep:    func(step app.QueueStep) { o.step(step.Event, step.Number, step.Total) },
		OnOutcome: func(outcome app.QueueOutcome) { o.result(outcome.Result, &outcome.Job) },
		OnWait:    o.waiting,
		OnProblem: o.backupFailed,
	}
}

// plan shows what a run would do.
func (o runOutput) plan(ctx context.Context, runner QueueRunner, list linkList, opts app.Options) error {
	plan, err := runner.Plan(ctx, list.urls, opts)
	if err != nil {
		return err
	}
	for _, r := range plan.Results {
		o.result(r, nil)
	}
	refused := o.refusedJobs(plan.Refused)
	o.notes(o.u.planNotes(opts, plan.Report, max(len(list.urls), len(plan.Results))))
	o.unseen(plan.Unseen)
	o.closed(plan.Closed)
	plan.Results = append(append(plan.Results, list.broken...), refused...)
	o.planned(plan)
	if plan.HasFailures() || plan.Held.ID != "" || !plan.Closed.Until.IsZero() {
		return errIncomplete
	}
	return nil
}

// workOff adds the videos of the list to the queue and archives what waits.
func (o runOutput) workOff(ctx context.Context, runner QueueRunner, list linkList, opts app.Options, replace bool) error {
	failed := len(list.broken) > 0
	settled := slices.Clone(list.broken) // what needed no job counts as well
	if len(list.urls) > 0 {
		filled, err := runner.Fill(ctx, list.urls, opts, replace)
		if err != nil {
			return err
		}
		settled = append(settled, o.refusedJobs(filled.Refused)...)
		o.filled(filled)
		failed = failed || filled.Report.HasFailures() || len(filled.Refused) > 0
		for _, r := range filled.Report.Results {
			if !errors.Is(r.Err, domain.ErrSectionMissing) { // that is no video
				settled = append(settled, r)
			}
		}
	}
	report, err := runner.Run(ctx)
	if err != nil {
		return err
	}
	report.Results = append(settled, report.Results...)
	o.ended(report, time.Now())
	if failed || report.HasFailures() || report.End != app.QueueFinished {
		return errIncomplete
	}
	return nil
}

// ready fails when something is missing that every video needs.
func (o runOutput) ready(cmd *cobra.Command, deps Deps, cfg config.Config, paths config.Paths) error {
	status, err := deps.ServerStatus(cmd.Context(), cfg, paths)
	if err != nil {
		return err
	}
	if status.Ready {
		return nil
	}
	missing := ""
	for _, check := range status.Checks {
		if check.OK || check.Optional {
			continue
		}
		missing = cmp.Or(missing, check.Name)
		detail, hint := o.u.checkText(check)
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s\n", check.Name, detail)
		if hint != "" {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "  "+o.u.t("cli.check.fix", "hint", hint))
		}
	}
	return &runRefusal{status: "not_ready", reason: missing, text: o.u.t("cli.run.not_ready")}
}

// runRefusal is why a run did not begin or could not go on, in the language of
// the user.
type runRefusal struct {
	status, reason, text string
}

func (e *runRefusal) Error() string { return e.text }

// refused explains problems that concern the whole run. With --json the
// explanation is also the last line, so that another program can tell them apart.
func (o runOutput) refused(err error) error {
	for _, known := range []struct {
		err    error
		status string
	}{
		{domain.ErrQueueCopyInUse, "copy_in_use"},
		{domain.ErrQueueCopyTakenOver, "copy_taken_over"},
		{domain.ErrQueueCopyTooNew, "copy_too_new"},
		{domain.ErrQueueCopyDamaged, "copy_damaged"},
		{domain.ErrQueueCopyUnreachable, "copy_unreachable"},
	} {
		if errors.Is(err, known.err) {
			err = &runRefusal{status: known.status, text: o.u.t("cli.run."+known.status, "error", sanitize(err.Error()))}
			break
		}
	}
	if errors.Is(err, app.ErrCollectionRequired) {
		err = &runRefusal{status: "no_collection", text: o.u.errorText(err)}
	}
	var refusal *runRefusal
	switch {
	case err == nil:
	case !errors.As(err, &refusal):
		return o.failed(err)
	case o.json:
		o.print(outputLine{Type: lineEnd, Status: refusal.status, Reason: refusal.reason, Text: refusal.text, Next: o.u.t("stop.when.command")})
	}
	return err
}

// filled prints what the links lead to.
func (o runOutput) filled(filled app.Filled) {
	for _, r := range filled.Report.Results {
		o.result(r, nil)
	}
	o.unseen(filled.Report.Unseen)
	o.closed(filled.Closed)
	o.print(outputLine{Type: lineNote, Text: o.u.t("cli.run.filled", "count", strconv.Itoa(filled.Queued))})
}

// RestoreOptions are the settings of `yt2aorg jobs restore`.
type RestoreOptions struct {
	Dir string
	// OnWait is told how long it takes to find out whether another computer still
	// works with the copy.
	OnWait func(time.Duration)
}

// RestoreHow tells what a computer did with the copy of a queue.
type RestoreHow string

// Ways to go on with a copy.
const (
	// RestoredAll means that this computer now has the queue of the copy.
	RestoredAll RestoreHow = "restored"
	// RestoredUploads means that it kept its own queue and took over the uploads
	// that were cut off.
	RestoredUploads RestoreHow = "taken_over"
	// RestoredOwn means that the copy was its own.
	RestoredOwn RestoreHow = "own"
	// RestoredNothing means that there was no copy yet.
	RestoredNothing RestoreHow = "nothing"
)

// Restored is the result of `yt2aorg jobs restore`.
type Restored struct {
	How RestoreHow
	// SavedAt is when the copy was made.
	SavedAt time.Time
	// Stats counts the jobs of a restored queue.
	Stats domain.JobStats
	// Uploads is how many uploads were taken over.
	Uploads int
}

func newJobsRestoreCmd(deps Deps, u *ui, parent *jobsFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "restore <directory>",
		Short: "Continue with the queue that `jobs run --backup` copied to a directory",
		Long: "Go on with the newest complete copy that `yt2aorg jobs run --backup <directory>` made\n" +
			"on another computer. A computer without jobs gets the whole queue. One that has jobs\n" +
			"keeps them and takes over the uploads that were cut off, with the record that proves\n" +
			"whose items they are.\n\n" +
			"While the other computer may still work, this command waits some minutes to find out,\n" +
			"and refuses when it does. Afterwards the copy belongs to this computer.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if deps.RestoreQueue == nil {
				return errNotWired
			}
			cfg, paths, err := commandConfig(cmd, deps, parent.configPath)
			if err != nil {
				return err
			}
			out := runOutput{u: u, out: cmd.OutOrStdout(), json: asJSON}
			restored, err := deps.RestoreQueue(cmd.Context(), cfg, paths, RestoreOptions{Dir: args[0], OnWait: func(left time.Duration) {
				out.print(outputLine{Type: lineWait, WaitSeconds: int64(left / time.Second),
					Text: u.t("cli.run.wait.session", "time", out.lengthText(left))})
			}})
			if err != nil {
				return out.refused(err)
			}
			out.restored(restored)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print one JSON object per line, for other programs")
	return cmd
}

func (o runOutput) restored(r Restored) {
	count := func(states ...domain.JobState) string {
		var sum int64
		for _, state := range states {
			sum += r.Stats.ByState[state]
		}
		return strconv.FormatInt(sum, 10)
	}
	o.print(outputLine{Type: lineEnd, Status: string(r.How), Text: o.u.t("cli.run.restore."+string(r.How),
		"time", formatJobTime(r.SavedAt), "uploads", strconv.Itoa(r.Uploads),
		"waiting", count(domain.JobQueued, domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying),
		"done", count(domain.JobDone, domain.JobSkipped), "blocked", count(domain.JobBlocked, domain.JobFailed)),
		NeedLogin: int(r.Stats.ByState[domain.JobNeedsSession])})
	if waiting := r.Stats.ByState[domain.JobNeedsSession]; waiting > 0 && !o.json {
		o.print(outputLine{Type: lineNote, Text: o.u.t("cli.run.logins_left", "count", strconv.FormatInt(waiting, 10))})
	}
}
