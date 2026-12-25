package app

import (
	"context"
	"errors"
	"regexp"
	"slices"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// recordingPart matches the name of one segment of a live recording.
var recordingPart = regexp.MustCompile(`-\d{6}\.mkv$`)

// errOneStream marks an item that holds one separate stream. Only the page of the
// video tells whether there are two.
var errOneStream = errors.New("the item holds one separate stream; the site knows whether that is all")

// partOfRecording reports an item with segments of a live recording and without the
// info.json, which is added when the whole stream is there.
func partOfRecording(item domain.ExistingItem) bool {
	parts := 0
	for _, file := range item.Originals {
		switch {
		case provesOwner(file.Name):
			return false
		case !domain.IsMediaFile(file.Name):
		case !recordingPart.MatchString(file.Name):
			return false
		default:
			parts++
		}
	}
	return parts > 0
}

// UnfinishedRecording reports an item that holds a part of a live recording, whose job
// was cut off or still runs.
func UnfinishedRecording(item domain.ExistingItem) bool { return partOfRecording(item) }

// oneStream reports an item whose only media file is a separate video or audio
// stream.
func oneStream(item domain.ExistingItem) bool {
	media, streams := 0, 0
	for _, file := range item.Originals {
		if domain.IsMediaFile(file.Name) {
			media++
			if isStreamFile(file.Name) {
				streams++
			}
		}
	}
	return media == 1 && streams == 1
}

// wholeVideo returns nil when an item with media holds the whole video of info, as
// far as its files tell.
func wholeVideo(item domain.ExistingItem, info domain.Info) error {
	switch {
	case partOfRecording(item):
		return domain.ErrPartialItem
	case !oneStream(item):
		return nil
	case len(info.Raw) == 0:
		return errOneStream
	case info.Streams() > 1:
		return domain.ErrPartialItem
	}
	return nil
}

// CutOff returns the jobs that failed or were cancelled after they had sent only a
// part of a video to archive.org, by the position of the entry. Such a job knows what
// is missing and can add it, so it is retried instead of creating another one. A
// video with a finished job is complete.
func (v ArchivedVideos) CutOff(ctx context.Context, store ports.JobStore, entries []ports.Entry) (map[int]domain.Job, error) {
	if v.Archive == nil || v.Items == nil || len(entries) == 0 {
		return nil, nil
	}
	positions := make(map[string]int, len(entries))
	for i, entry := range entries {
		positions[addressOf(entry)] = i
	}
	wanted := func(job domain.Job) bool { _, ok := positions[job.URL]; return ok }
	jobs, err := listJobs(ctx, store, []domain.JobState{domain.JobFailed, domain.JobCancelled}, wanted)
	if err != nil {
		return nil, err
	}
	latest := make(map[int]domain.Job)
	for _, job := range jobs { // the oldest first
		if sent, err := sentPart(ctx, store, job); err != nil {
			return nil, err
		} else if sent {
			latest[positions[job.URL]] = job
		}
	}
	if len(latest) == 0 {
		return nil, nil
	}
	done, err := listJobs(ctx, store, []domain.JobState{domain.JobDone}, wanted)
	if err != nil {
		return nil, err
	}
	for _, job := range done {
		delete(latest, positions[job.URL])
	}
	for i, job := range latest {
		if !v.lacksRest(ctx, entries[i], job) {
			delete(latest, i)
		}
	}
	return latest, nil
}

// addressOf is the address that the job of an entry has.
func addressOf(entry ports.Entry) string {
	if canonical, ok := links.SingleVideo(entry.URL); ok {
		return canonical
	}
	return entry.URL
}

// sentPart reports whether a job that ended without success began an upload.
func sentPart(ctx context.Context, store ports.JobStore, job domain.Job) (bool, error) {
	if job.Kind != domain.JobLive {
		return job.Options.Upload != nil && len(job.Options.Upload.Files) > 0, nil
	}
	if wrapped, ok := store.(cancellingJobStore); ok {
		store = wrapped.JobStore
	}
	ledger, ok := store.(ports.LiveSegmentStore)
	if !ok {
		return false, nil
	}
	segments, err := ledger.ListLiveSegments(ctx, job.ID)
	return slices.ContainsFunc(segments, func(s domain.LiveSegment) bool { return !s.UploadedAt.IsZero() }), err
}

// lacksRest asks archive.org whether something is missing in the item that job began.
// Without an answer, what the job knows counts.
func (v ArchivedVideos) lacksRest(ctx context.Context, entry ports.Entry, job domain.Job) bool {
	info, ok := knownVideo(entry)
	if !ok {
		info = quickInfo(entry)
	}
	item, found, err := v.Archive.Find(ctx, published(v.Items, info, Options{}))
	switch {
	case err != nil:
		return !errors.Is(err, domain.ErrIdentifierTaken)
	case !found:
		return false
	case job.Kind == domain.JobLive:
		return !slices.ContainsFunc(item.Files, provesOwner)
	case job.Options.Fetch.Mode() != domain.StreamsSeparate:
		return !item.HasMedia
	}
	return slices.ContainsFunc(job.Options.Upload.Names, func(name string) bool {
		return domain.IsMediaFile(name) && !slices.Contains(item.Files, name)
	})
}
