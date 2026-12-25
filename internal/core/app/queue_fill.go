package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// VideoPicker finds the next videos of a list. *Archiver implements it.
type VideoPicker interface {
	Pick(ctx context.Context, urls []string, opts Options) (Picked, error)
}

// QueueFiller puts the next videos of a list into the queue.
type QueueFiller struct {
	Store  ports.JobStore
	Picker VideoPicker
	// Replace cancels the videos that wait from an earlier list, so that the
	// queue holds the list of now. Jobs of bot users and jobs that may have sent
	// something to archive.org always stay, and so do videos of a site that is
	// left alone, because nobody knows whether the list of now has them.
	Replace bool
	// Downloaded, when set, returns the IDs of the jobs whose video is on the disk, see
	// KeptDownloads. Such a job goes on, because its site may not have the video any more.
	Downloaded func() []string
	// Gate keeps links closed whose site is left alone.
	Gate LinkGate
}

// Filled tells what became of a list.
type Filled struct {
	// Report is about videos that need no job, links that lead nowhere, and videos that
	// stay blocked because archive.org refused them.
	Report Report
	// Queued is the number of videos that now wait.
	Queued int
	Closed ClosedLinks
	// Refused are the jobs of the list that only their user may run again.
	Refused []domain.Job
}

// Fill queues the next opts.Limit videos behind urls that the archive does not
// have yet. A job that was interrupted during its upload goes on instead of a
// new one, because only that job can prove that the unfinished item is its own.
// Every other job for one of these videos is replaced, so that the settings of now
// apply, and one that is blocked or waits for a login runs again.
func (f QueueFiller) Fill(ctx context.Context, urls []string, opts Options) (Filled, error) {
	urls, closed, err := f.Gate.open(ctx, urls, asksSite)
	if err != nil {
		return Filled{}, err
	}
	var picked Picked
	if len(urls) > 0 {
		if picked, err = f.Picker.Pick(ctx, urls, opts); err != nil {
			return Filled{}, err
		}
	}
	if len(picked.Videos) > 1 && opts.Collection == "" {
		return Filled{}, ErrCollectionRequired
	}
	if err := f.Gate.note(ctx, &picked.Report, &closed); err != nil {
		return Filled{}, err
	}
	urls = nil
	for _, video := range picked.Videos {
		urls = append(urls, addressOf(video))
	}
	begun, err := f.clear(ctx, urls, closed)
	if err != nil {
		return Filled{}, err
	}
	filled := Filled{Report: picked.Report, Closed: closed}
	var refused []domain.Job
	for i, video := range picked.Videos {
		if job, known := begun[urls[i]]; known && refusedByArchive(job) {
			refused = append(refused, job)
		}
		if err := f.enqueue(ctx, urls[i], video, begun, JobOptions(opts)); err != nil {
			return Filled{}, fmt.Errorf("enqueue %s: %w", urls[i], err)
		}
		if job := begun[urls[i]]; refusedByArchive(job) {
			filled.Report.Results = append(filled.Report.Results, refusedEarlier(job))
			continue
		}
		filled.Queued++
	}
	filled.Refused = refused
	return filled, nil
}

// refusedEarlier is the result of a video that stays blocked, because only its user may
// send it again.
func refusedEarlier(job domain.Job) Result {
	result := ResultFor(job.URL, &earlierRefusal{kind: job.ErrorKind, message: job.ErrorMessage})
	result.Identifier = job.Identifier
	return result
}

// earlierRefusal is the stored reason of a job that refusedByArchive reports.
type earlierRefusal struct{ kind, message string }

func (e *earlierRefusal) Error() string { return e.message }

func (e *earlierRefusal) Unwrap() error {
	switch e.kind {
	case ArchiveSpamKind:
		return domain.ErrArchiveSpam
	case UploadUnlistedKind:
		return domain.ErrUploadUnlisted
	default:
		return domain.ErrArchiveRefused
	}
}

// enqueue adds one video as JobSubmitter does. The time at which its stream began is
// known when the site deletes the video after a while: the oldest one runs first.
func (f QueueFiller) enqueue(
	ctx context.Context, url string, video ports.Entry, begun map[string]domain.Job, options domain.JobOptions,
) error {
	job, known := begun[url]
	if !known {
		options.Title = video.Title
		_, err := f.Store.Enqueue(ctx, domain.Job{URL: url, NotBefore: video.StartedAt, Options: options})
		return err
	}
	if again, err := f.applyCollection(ctx, job, options.Collection); err != nil || again {
		return err
	}
	if refusedByArchive(job) {
		return nil // only its user may send it again
	}
	switch job.State {
	case domain.JobBlocked, domain.JobNeedsSession, domain.JobFailed, domain.JobCancelled:
		// With its old time it runs before the new jobs.
		err := f.Store.Retry(ctx, job.ID, job.CreatedAt)
		if !errors.Is(err, domain.ErrJobAlreadyQueued) {
			return err
		}
	}
	return nil
}

// applyCollection gives a job that goes on only because its video is on the disk the
// collection of now. again means that this has queued it: the old one was refused.
func (f QueueFiller) applyCollection(ctx context.Context, job domain.Job, collection string) (again bool, err error) {
	changer, ok := f.Store.(ports.CollectionChanger)
	if !ok || beganUpload(job) || collection == "" || collection == job.Options.Collection {
		return false, nil
	}
	changed, err := changer.ChangeCollection(ctx, domain.CollectionChange{From: job.Options.Collection, To: collection, Job: job.ID})
	return changed > 0 && job.ErrorKind == archiveAccessKind, err
}

// clear cancels the jobs that new ones for urls take the place of. It returns the
// jobs that began an upload and did not finish it, by address.
func (f QueueFiller) clear(ctx context.Context, urls []string, closed ClosedLinks) (map[string]domain.Job, error) {
	jobs, err := unfinishedJobs(ctx, f.Store)
	if err != nil {
		return nil, err
	}
	begun := map[string]domain.Job{}
	goesOn := f.goesOn()
	for _, job := range jobs {
		replace := f.Replace && !closed.of(job.URL) || slices.Contains(urls, job.URL)
		switch {
		case goesOn(job):
			if _, newer := begun[job.URL]; !newer {
				begun[job.URL] = job
			}
		case replace && replaceable(job):
			if err := f.Store.Cancel(ctx, job.ID); err != nil && !errors.Is(err, domain.ErrJobNotFound) {
				return nil, fmt.Errorf("replace job %s: %w", job.ID, err)
			}
		}
	}
	return begun, nil
}

// goesOn returns a function that reports the jobs which no new one may replace: archive.org
// may hold a part of the video already or has refused it, or the video is on the disk.
func (f QueueFiller) goesOn() func(domain.Job) bool {
	var downloaded []string
	if f.Downloaded != nil {
		downloaded = f.Downloaded()
	}
	return func(job domain.Job) bool {
		return beganUpload(job) || refusedByArchive(job) || slices.Contains(downloaded, job.ID)
	}
}

// replaceable reports a video of the local user that waits.
func replaceable(job domain.Job) bool {
	waits := job.State == domain.JobQueued || job.State == domain.JobBlocked || job.State == domain.JobNeedsSession
	return waits && job.UserID == 0 && job.Kind != domain.JobLive
}

// beganUpload reports whether archive.org may hold something of the job. It
// holds nothing when it turned down the first file, for example because the
// account may not use the collection.
func beganUpload(job domain.Job) bool {
	if !hasItem(job) || job.Options.OwnItem != "" {
		return hasItem(job)
	}
	turnedDown := job.ErrorKind == "archive_access" || job.ErrorKind == archiveKeysKind
	return !turnedDown || slices.ContainsFunc(job.Options.Upload.Files, func(f domain.SentFile) bool { return f.Accepted || f.Listed })
}

// unfinishedJobs lists the jobs of store without a good end, newest first.
func unfinishedJobs(ctx context.Context, store ports.JobStore) ([]domain.Job, error) {
	const page = 200
	filter := domain.JobFilter{States: []domain.JobState{
		domain.JobQueued, domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying,
		domain.JobBlocked, domain.JobNeedsSession, domain.JobFailed, domain.JobCancelled,
	}}
	var jobs []domain.Job
	for {
		more, err := store.List(ctx, filter, domain.JobPage{Limit: page, Offset: len(jobs)})
		if err != nil {
			return nil, fmt.Errorf("list unfinished jobs: %w", err)
		}
		jobs = append(jobs, more...)
		if len(more) < page {
			return jobs, nil
		}
	}
}
