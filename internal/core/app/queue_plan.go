package app

import (
	"context"
	"slices"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// QueuePlanner tells what a run of the queue would do with a list. Nothing is
// downloaded, uploaded or queued.
type QueuePlanner struct {
	Store QueueStore
	// Archiver looks at the videos, see Options.DryRun.
	Archiver ArchiveJobRunner
	// Gate keeps links closed whose site is left alone. A plan is made for
	// somebody who looks at it, so it does not wait.
	Gate LinkGate
}

// QueuePlan is what a run would do. Its results are planned videos, uploads that
// were cut off and will be finished, and everything that is left out.
type QueuePlan struct {
	Report
	Closed ClosedLinks
	// Refused are the jobs of the list that only their user may run again.
	Refused []domain.Job
	// Held is the job whose spam verdict keeps every other one from starting. Its ID
	// is empty when there is none.
	Held domain.Job
}

// Plan looks at the next opts.Limit videos behind urls.
func (p QueuePlanner) Plan(ctx context.Context, urls []string, opts Options) (QueuePlan, error) {
	opts.DryRun = true
	p.Gate.MaxWait = 0
	urls, closed, err := p.Gate.open(ctx, urls, func(string) bool { return true })
	if err != nil {
		return QueuePlan{}, err
	}
	plan := QueuePlan{Closed: closed}
	if len(urls) > 0 {
		if plan.Report, err = p.Archiver.ArchiveMany(ctx, urls, opts); err != nil {
			return QueuePlan{}, err
		}
	}
	if err := p.Gate.note(ctx, &plan.Report, &plan.Closed); err != nil {
		return QueuePlan{}, err
	}
	jobs, err := unfinishedJobs(ctx, p.Store)
	if err != nil {
		return QueuePlan{}, err
	}
	p.markUnfinished(jobs, &plan.Report)
	return plan, p.markRefused(ctx, &plan, jobs)
}

// markUnfinished finds the uploads that the queue goes on with. In a plan their
// items look like those of somebody else. What was cut off runs first, also when
// the links of now do not name it.
func (p QueuePlanner) markUnfinished(jobs []domain.Job, report *Report) {
	for _, job := range slices.Backward(jobs) { // oldest first
		if !beganUpload(job) || job.State == domain.JobBlocked || job.Kind == domain.JobLive {
			continue // a blocked job says itself what is in its way
		}
		result := Result{URL: job.URL, Identifier: sentItem(job), Status: StatusUnfinished}
		result.ItemURL = itemURL(result.Identifier)
		if job.Options.Collection != "" {
			result.Collections = []string{job.Options.Collection}
		}
		at := slices.IndexFunc(report.Results, func(r Result) bool { return r.Identifier == result.Identifier })
		switch {
		case at >= 0:
			result.Title = report.Results[at].Title
			if known := report.Results[at].Collections; len(known) > 0 {
				result.Collections = known
			}
			report.Results[at] = result
		case job.State == domain.JobFailed, job.State == domain.JobCancelled, job.State == domain.JobNeedsSession:
			// These need their link.
		default:
			report.Results = append(report.Results, result)
		}
	}
}

// sentItem returns the identifier of the item that a begun upload belongs to.
func sentItem(job domain.Job) string {
	if job.Options.Upload != nil && job.Options.Upload.Identifier != "" {
		return job.Options.Upload.Identifier
	}
	return first(job.Options.OwnItem, job.Identifier)
}
