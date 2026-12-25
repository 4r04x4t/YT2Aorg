package app

import (
	"context"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Unseen counts what a run with a limit did not look at.
type Unseen struct {
	// Links were not opened. Each may lead to any number of videos.
	Links int
	// Videos are those behind links that were opened.
	Videos int
}

// Picked are the next videos of a list.
type Picked struct {
	Videos []ports.Entry
	// Report holds the videos that the archive has already, streams that nobody
	// can archive yet and the links that lead to no video.
	Report Report
}

// Pick returns the next videos behind urls, in order and at most opts.Limit of
// them, that the archive does not have yet. It asks a site only for the lists it
// needs: not for a link that names its video, and for nothing more once there are
// enough videos.
func (a *Archiver) Pick(ctx context.Context, urls []string, opts Options) (Picked, error) {
	opts.Visit = a.visit(opts)
	opts.Meta = normalizeMeta(opts.Meta)
	list, err := a.resolveAll(ctx, urls, opts)
	if err != nil {
		return Picked{}, err
	}
	picked := Picked{Report: Report{Unseen: list.unseen, Lists: list.lists, Taken: list.videos}}
	for _, job := range list.jobs {
		switch {
		case job.done != nil:
			picked.Report.Results = append(picked.Report.Results, *job.done)
		case job.entry.Kind == domain.JobLive:
			picked.Report.Results = append(picked.Report.Results, runningStream(job.entry))
		default:
			picked.Videos = append(picked.Videos, job.entry)
		}
	}
	return picked, nil
}

// runningStream is the result for a stream that would have to be recorded. The list
// that names it says that it still runs, so its page need not be read.
func runningStream(entry ports.Entry) Result {
	res := Result{URL: entry.URL, Title: entry.Title, StartedAt: entry.StartedAt}
	return res.fail(ErrLiveNotFinished)
}

// firstSearch is how many videos of a long list are searched for together at first,
// which is one request to the archive. Every further search is for twice as many, so
// that the many archived videos of a long channel are passed quickly.
const firstSearch = 100

// withoutArchived gives the jobs of videos that the archive has already their
// result, and leaves out everything after limit others. It returns how many
// others there are and how many videos were left out. A stream that has to be
// recorded does not count, because it cannot be archived now.
func (a *Archiver) withoutArchived(ctx context.Context, jobs []job, limit int, opts Options) (kept []job, videos, left int) {
	searched, step := 0, firstSearch
	for i := range jobs {
		if videos == limit {
			return kept, videos, len(jobs) - i
		}
		if i == searched {
			searched = min(i+step, len(jobs))
			step *= 2
			a.markArchived(ctx, jobs[i:searched])
		}
		next := jobs[i]
		if next.done == nil && next.entry.Kind != domain.JobLive {
			// The search does not settle every video. When the answer is not clear,
			// archiving the video looks closer and tells why.
			opts.link = next.link
			result := Result{URL: next.entry.URL, Title: next.entry.Title}
			a.emit(opts, EventChecking, &result)
			if result, archived := a.archived(ctx, next.entry, opts); archived {
				result.Title = first(result.Title, next.entry.Title)
				next.done = &result
			} else {
				videos++
			}
		}
		kept = append(kept, next)
	}
	return kept, videos, 0
}
