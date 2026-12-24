package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// JobSubmitter resolves user-supplied links and persists one durable job per
// video. Playlists and channels are expanded before they enter the queue.
type JobSubmitter struct {
	Store    ports.JobStore
	Resolver ports.Resolver
}

// Submit resolves and deduplicates urls, then enqueues each video with the
// same immutable archive-options snapshot and owner. A link to a running or
// scheduled stream becomes a live job. The result also holds jobs that already
// existed (Job.Existing); one of those may be blocked and will not run.
func (s JobSubmitter) Submit(
	ctx context.Context,
	urls []string,
	options Options,
	userID, chatID int64,
) ([]domain.Job, error) {
	found, err := s.resolve(ctx, urls, options.Fetch)
	if err != nil {
		return nil, err
	}
	if len(found) > 1 && options.Collection == "" {
		return nil, ErrCollectionRequired
	}
	jobs := make([]domain.Job, 0, len(found))
	for _, video := range found {
		job, err := s.Store.Enqueue(ctx, domain.Job{
			URL:       video.url,
			Kind:      video.kind,
			NotBefore: video.startsAt,
			Options:   JobOptions(options),
			UserID:    userID,
			ChatID:    chatID,
		})
		if err != nil {
			return nil, fmt.Errorf("enqueue %s: %w", video.url, err)
		}
		jobs = append(jobs, job)
	}
	return jobs, nil
}

// JobOptions snapshots an archive run for durable queue storage.
func JobOptions(options Options) domain.JobOptions {
	return domain.JobOptions{
		Collection:         options.Collection,
		Fetch:              options.Fetch.Durable(),
		Meta:               cloneJobMetadata(options.Meta),
		Chat:               options.Chat,
		Comments:           options.Comments,
		FillIncomplete:     options.FillIncomplete,
		IncludeMembersOnly: options.IncludeMembersOnly,
		DryRun:             options.DryRun,
	}
}

func cloneJobMetadata(metadata domain.Metadata) domain.Metadata {
	if metadata == nil {
		return nil
	}
	cloned := make(domain.Metadata, len(metadata))
	for key, values := range metadata {
		cloned[key] = append([]string(nil), values...)
	}
	return cloned
}

// submission is one video to enqueue. An empty kind means that the link did
// not tell whether the video is a stream; startsAt is set for a scheduled one.
type submission struct {
	key      string
	url      string
	kind     domain.JobKind
	startsAt time.Time
}

func (s JobSubmitter) resolve(
	ctx context.Context,
	urls []string,
	fetch domain.FetchOptions,
) ([]submission, error) {
	var (
		found   submissions
		missing error
	)
	for _, url := range urls {
		videos, err := s.lookUp(ctx, url, fetch)
		if err != nil {
			err = fmt.Errorf("resolve %s: %w", url, err)
			if !errors.Is(err, domain.ErrSectionMissing) {
				return nil, err
			}
			missing = errors.Join(missing, err)
			continue
		}
		for _, video := range videos {
			found.add(video)
		}
	}
	if len(found.videos) == 0 && missing != nil {
		return nil, missing
	}
	return found.videos, nil
}

// submissions are the videos of one request in order, each of them once.
type submissions struct {
	videos []submission
	index  map[string]int // by key and by URL
}

// add appends video. When a listing already named it without telling whether it
// is a stream, the entry takes over what is known now.
func (s *submissions) add(video submission) {
	at, known := s.index[video.key]
	if !known {
		at, known = s.index[video.url]
	}
	if known {
		if s.videos[at].kind == "" {
			s.videos[at].kind, s.videos[at].startsAt = video.kind, video.startsAt
		}
		return
	}
	if s.index == nil {
		s.index = make(map[string]int)
	}
	s.index[video.key], s.index[video.url] = len(s.videos), len(s.videos)
	s.videos = append(s.videos, video)
}

// lookUp lists the videos behind url. A YouTube video link needs only the
// metadata probe; of other links only one with a single video is probed.
func (s JobSubmitter) lookUp(ctx context.Context, url string, fetch domain.FetchOptions) ([]submission, error) {
	if canonical, ok := youtubeVideoURL(url); ok {
		video, err := s.probe(ctx, canonical, fetch)
		return []submission{video}, err
	}
	entries, err := s.Resolver.Entries(ctx, url, fetch)
	var notStarted *domain.StreamNotStartedError
	if errors.As(err, &notStarted) {
		return []submission{{key: url, url: url, kind: domain.JobLive, startsAt: notStarted.StartsAt}}, nil
	}
	if err != nil {
		return nil, err
	}
	videos := make([]submission, 0, len(entries))
	for _, entry := range entries {
		video := submission{key: entryKey(entry), url: entry.URL}
		if canonical, ok := youtubeVideoURL(entry.URL); ok {
			video.url = canonical
		}
		videos = append(videos, video)
	}
	if len(videos) == 1 {
		// The job reports a failing probe itself, with the usual retries.
		if probed, err := s.probe(ctx, videos[0].url, fetch); err == nil {
			videos[0].kind, videos[0].startsAt = probed.kind, probed.startsAt
		}
	}
	return videos, nil
}

// probe tells whether the video at url is a running or scheduled stream. The
// kind stays empty when the site does not tell, because a stated kind would
// turn a waiting live job into a video job.
func (s JobSubmitter) probe(ctx context.Context, url string, fetch domain.FetchOptions) (submission, error) {
	video := submission{key: url, url: url, kind: domain.JobVideo}
	info, err := s.Resolver.Probe(ctx, url, fetch)
	var notStarted *domain.StreamNotStartedError
	switch {
	case errors.As(err, &notStarted):
		video.kind, video.startsAt = domain.JobLive, notStarted.StartsAt
	case err != nil:
		return submission{}, err
	case info.LiveStatus == "":
		video.kind = ""
	case info.LiveStatus == "is_live":
		video.kind = domain.JobLive
	case info.LiveStatus == "is_upcoming":
		video.kind = domain.JobLive
		if info.ReleaseTimestamp > 0 {
			video.startsAt = time.Unix(info.ReleaseTimestamp, 0)
		}
	}
	return video, nil
}

// youtubeVideoURL returns the watch URL of a link to one YouTube video, so
// that every form of the link, such as /shorts/, finds the same job.
func youtubeVideoURL(url string) (string, bool) {
	target, err := links.Parse(url)
	if err != nil || target.Kind != links.KindVideo {
		return "", false
	}
	return target.Canonical, true
}
