package app

import (
	"cmp"
	"context"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// jobPageSize is one page when a user's unfinished jobs are counted.
	jobPageSize = 100
	// StreamLeadTime is how long before its scheduled start a stream job runs.
	StreamLeadTime = 2 * time.Minute
)

// ArchiveChoice is what the user chose for all videos of a preview.
type ArchiveChoice struct {
	// Collection is empty for the public collection that fits the video.
	Collection string
	// Streams is empty to keep the mode of the preview.
	Streams domain.StreamMode
	// Comments and Chat are empty to keep the settings of the server.
	Comments domain.CommentMode
	Chat     domain.ChatMode
}

// ArchiveResult tells what happened with every video of a preview.
type ArchiveResult struct {
	// Queued are the jobs this call created.
	Queued []domain.Job
	// Existing are unfinished jobs, visible to the actor, that the links already
	// had. ExistingOther counts those of other users.
	Existing      []domain.Job
	ExistingOther int
	// NotRecorded counts streams whose link is being archived as an ordinary
	// video right now, so that no recording could be queued.
	NotRecorded int
	// Awaited counts the new jobs that wait for the end of a running stream.
	Awaited int
	// NoRoom counts videos that did not fit the user's queue limit.
	NoRoom int
	// Archived counts videos that archive.org has already.
	Archived int
}

// Archive queues the videos of a kept preview. Only one call per preview can
// succeed. After an error nothing is used up and the call may be repeated.
func (i *Intake) Archive(
	ctx context.Context,
	actor Actor,
	token string,
	choice ArchiveChoice,
	chatID int64,
) (ArchiveResult, error) {
	preview, err := i.Preview(actor, token)
	if err != nil {
		return ArchiveResult{}, err
	}
	if err := preview.accepts(choice); err != nil {
		return ArchiveResult{}, err
	}
	if preview, err = i.claim(actor, token); err != nil {
		return ArchiveResult{}, err
	}
	preview.Options.Collection = choice.Collection
	if choice.Streams != "" {
		preview.Options.Fetch.Streams = choice.Streams
	}
	if choice.Comments != "" {
		preview.Options.Comments.Mode = choice.Comments
	}
	if choice.Chat != "" {
		preview.Options.Chat = choice.Chat
	}
	result, err := i.enqueue(ctx, actor, preview, chatID)
	if err == nil && len(result.Queued)+len(result.Existing)+result.ExistingOther == 0 {
		err = ErrQueueLimit
	}
	if err != nil {
		i.unclaim(token)
		return ArchiveResult{}, err
	}
	i.finish(token)
	return result, nil
}

func (p *Preview) accepts(choice ArchiveChoice) error {
	switch {
	case choice.Collection == "" && len(p.Entries) > 1:
		return ErrCollectionRequired
	case choice.Collection != "" && !ValidCollection(choice.Collection):
		return ErrCollectionInvalid
	}
	return nil
}

func (i *Intake) enqueue(ctx context.Context, actor Actor, preview *Preview, chatID int64) (ArchiveResult, error) {
	i.queueMu.Lock()
	defer i.queueMu.Unlock()
	var result ArchiveResult
	active, err := i.activeURLs(ctx, actor.UserID())
	if err != nil {
		return result, err
	}
	room := i.Bounds().QueuedJobs - len(active)
	seen := make(map[string]bool, len(preview.Entries))
	for _, entry := range preview.Entries {
		if seen[entry.URL] {
			continue
		}
		seen[entry.URL] = true
		if preview.Archived.Has(entry.URL) {
			result.Archived++
			continue
		}
		if job, cut := preview.Archived.Parts[entry.URL]; cut && !active[entry.URL] {
			result.note(actor, job, job) // a new job could not add the rest
			continue
		}
		if !active[entry.URL] && room <= 0 {
			result.NoRoom++
			continue
		}
		wanted := i.entryJob(preview, entry)
		wanted.UserID, wanted.ChatID = actor.UserID(), chatID
		job, err := i.Store.Enqueue(ctx, wanted)
		if err != nil {
			return result, err
		}
		if !job.Existing {
			if preview.Videos[entry.URL].AwaitsEnd {
				result.Awaited++
			}
			result.Queued = append(result.Queued, job)
			room--
			continue
		}
		result.note(actor, wanted, job)
	}
	return result, nil
}

// note records a job that existed before.
func (r *ArchiveResult) note(actor Actor, wanted, existing domain.Job) {
	if actor.MayManage(existing.UserID) {
		r.Existing = append(r.Existing, existing)
	} else {
		r.ExistingOther++
	}
	if wanted.Kind == domain.JobLive && existing.Kind != domain.JobLive {
		r.NotRecorded++
	}
}

// entryJob describes the job for one entry: a recording for a live or scheduled
// stream, otherwise an ordinary video. The kind stays empty for an entry that
// was not looked up, so that an existing job for it keeps its kind.
func (i *Intake) entryJob(preview *Preview, entry ports.Entry) domain.Job {
	video := preview.Videos[entry.URL]
	job := domain.Job{
		URL: entry.URL, Kind: cmp.Or(video.Kind, entry.Kind), Options: cloneJobOptions(preview.Options),
		// The queue takes the oldest past broadcast first, which its site deletes first.
		NotBefore: preview.BroadcastStartOf(entry),
	}
	job.Options.Title = preview.TitleOf(entry)
	if at := video.StartsAt.Add(-StreamLeadTime); video.Upcoming && at.After(i.now()) {
		job.NotBefore = at
	}
	return job
}

// hasRoom reports whether the owner of a job may have one more unfinished job.
func (i *Intake) hasRoom(ctx context.Context, userID int64) (bool, error) {
	active, err := i.activeURLs(ctx, userID)
	return len(active) < i.Bounds().QueuedJobs, err
}

// activeURLs returns the links of a user's unfinished jobs. In a filter, user 0
// means everybody, so the jobs of the local administrator are picked out here.
func (i *Intake) activeURLs(ctx context.Context, userID int64) (map[string]bool, error) {
	return i.unfinishedURLs(ctx, userID, func(job domain.Job) bool { return job.UserID == userID })
}

// unfinishedURLs returns the links of the unfinished jobs of a user, or of
// everybody for user 0, that match. The store limits the size of a page, so it reads
// them page by page.
func (i *Intake) unfinishedURLs(ctx context.Context, userID int64, match func(domain.Job) bool) (map[string]bool, error) {
	filter := domain.JobFilter{UserID: userID, States: UnfinishedStates()}
	urls := make(map[string]bool)
	for offset := 0; ; offset += jobPageSize {
		jobs, err := i.Store.List(ctx, filter, domain.JobPage{Limit: jobPageSize, Offset: offset})
		if err != nil {
			return nil, err
		}
		for _, job := range jobs {
			if match(job) {
				urls[job.URL] = true
			}
		}
		if len(jobs) < jobPageSize {
			return urls, nil
		}
	}
}

// UnfinishedStates are the states of jobs that still count for the queue limit.
func UnfinishedStates() []domain.JobState {
	return []domain.JobState{
		domain.JobQueued, domain.JobLeased, domain.JobDownloading,
		domain.JobUploading, domain.JobVerifying, domain.JobBlocked, domain.JobNeedsSession,
	}
}
