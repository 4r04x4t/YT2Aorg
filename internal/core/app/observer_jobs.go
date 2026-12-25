package app

import (
	"context"
	"errors"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// errSettingsChanged ends a look at a video that the channel's settings no
// longer ask for. The next look decides with the new ones.
var errSettingsChanged = errors.New("channel settings changed during the check")

// jobRescheduler is the optional store capability to move a waiting job.
type jobRescheduler interface {
	RescheduleJob(ctx context.Context, id string, notBefore time.Time) error
}

// observedJob is the job a video needs. size counts towards the daily limits.
type observedJob struct {
	kind      domain.JobKind
	notBefore time.Time
	size      int64
}

// enqueue creates the job, or adapts the unfinished one that is already there.
// Only a new job counts towards the daily limits.
func (s *channelScan) enqueue(
	ctx context.Context,
	video domain.ChannelObservation,
	info domain.Info,
	previous domain.Job,
	want observedJob,
) (domain.Job, error) {
	// The requests took a while: a pause, a removal or new settings count now.
	if err := s.reload(ctx); err != nil || s.stop {
		return domain.Job{}, err
	}
	if selected, known := s.wanted(video, info); !selected || !known ||
		!observedJobUnfinished(previous) && !observerQuotaAvailable(&s.channel, want.size) {
		return domain.Job{}, errSettingsChanged
	}
	job, err := s.observer.Jobs.Enqueue(ctx, domain.Job{
		URL: s.address(video),
		Options: domain.JobOptions{
			Title:      s.jobTitle(video, info),
			Collection: s.channel.Collection,
			Fetch:      s.observer.Fetch,
			Chat:       s.channel.Options.Chat.Or(s.observer.Chat),
			Comments:   s.channel.Options.Comments.Or(s.observer.Comments),
			Source:     s.channel.ID,
		},
		Kind: want.kind, UserID: s.channel.UserID, ChatID: s.channel.ChatID,
		NotBefore: want.notBefore,
	})
	if err != nil {
		return domain.Job{}, err
	}
	if job.Existing {
		s.report.Skipped++
		return job, s.adapt(ctx, previous, job, want)
	}
	s.report.Queued++
	countDaily(&s.channel, want.size)
	return job, s.save(ctx)
}

// jobTitle names the video for the messages to the user, who did not ask for this
// one: the link of a Twitch video does not say whose it is.
func (s *channelScan) jobTitle(video domain.ChannelObservation, info domain.Info) string {
	title := CleanTitle(first(info.Title, video.Title))
	if s.twitch != nil && title != "" {
		return s.twitch.login + ": " + title
	}
	return title
}

// adapt gives an existing job that has not started the timing of this video. A
// blocked live job that became a video job gets its first chance as one.
func (s *channelScan) adapt(ctx context.Context, previous, job domain.Job, want observedJob) error {
	converted := previous.ID == job.ID && previous.Kind != job.Kind
	if job.Kind != want.kind || observedJobRunning(job) {
		return nil
	}
	if converted && job.State == domain.JobBlocked && !refusedByArchive(job) {
		return s.observer.Jobs.Retry(ctx, job.ID, want.notBefore)
	}
	now := s.observer.now()
	moved := converted || want.kind == domain.JobLive && (want.notBefore.After(now) || job.NotBefore.After(now))
	scheduler, ok := s.observer.Jobs.(jobRescheduler)
	if !ok || !moved || job.State != domain.JobQueued || job.NotBefore.Equal(want.notBefore) {
		return nil
	}
	return scheduler.RescheduleJob(ctx, job.ID, want.notBefore)
}

// latestJob returns the newest job for exactly this address, or a zero job. A
// job of another user that was cancelled, failed or waits for their login is passed
// over: it says nothing about what this channel's owner wants.
func (s *channelScan) latestJob(ctx context.Context, url string) (domain.Job, error) {
	const limit = 200
	for offset := 0; ; offset += limit {
		jobs, err := s.observer.Jobs.List(ctx, domain.JobFilter{Query: url},
			domain.JobPage{Limit: limit, Offset: offset})
		if err != nil {
			return domain.Job{}, err
		}
		for _, job := range jobs {
			if job.URL == url && (s.ownJob(job) || !personalOutcome(job.State)) {
				return job, nil
			}
		}
		if len(jobs) < limit {
			return domain.Job{}, nil
		}
	}
}

// personalOutcome reports a state that concerns only the user of a job.
func personalOutcome(state domain.JobState) bool {
	return state == domain.JobCancelled || state == domain.JobFailed || state == domain.JobNeedsSession
}

// videoJob returns the newest job that matters for a video. One that ended
// before this channel found the video does not.
func (s *channelScan) videoJob(ctx context.Context, video domain.ChannelObservation) (domain.Job, error) {
	job, err := s.latestJob(ctx, s.address(video))
	if !streamVideo(video.Availability) && job.CreatedAt.Before(video.CreatedAt) && !observedJobUnfinished(job) {
		return domain.Job{}, err
	}
	return job, err
}

func (s *channelScan) ownJob(job domain.Job) bool { return job.UserID == s.channel.UserID }

// finishedByJob reports that a job has already decided about the video: it was
// archived, failed for good or was cancelled by the user. A live job decides
// only when it left a recording or was cancelled; otherwise the finished video
// is archived instead. A skipped job says nothing: the archive is asked.
func (s *channelScan) finishedByJob(ctx context.Context, job domain.Job) (bool, error) {
	switch {
	case job.State == domain.JobCancelled:
		return true, nil
	case job.State == domain.JobSkipped && job.ErrorKind == keptPrivateKind:
		return true, nil // it is in the private folder
	case job.Kind == domain.JobVideo:
		return job.State == domain.JobDone || job.State == domain.JobFailed, nil
	case job.State != domain.JobDone:
		return false, nil
	}
	store, ok := s.observer.Jobs.(ports.LiveSegmentStore)
	if !ok {
		return false, nil
	}
	segments, err := store.ListLiveSegments(ctx, job.ID)
	if err != nil {
		return false, err
	}
	for _, segment := range segments {
		if !segment.UploadedAt.IsZero() {
			return true, nil
		}
	}
	return false, nil
}

// resumeRecording deals with a recording that failed after it had archived a part of
// the stream. Only its own job can add the rest, which the recorder takes from the
// finished video. The job gets one more try when the stream is over; when that fails
// too, the message about the job tells the user. settled means that the video needs
// nothing else.
func (s *channelScan) resumeRecording(
	ctx context.Context,
	video domain.ChannelObservation,
	info domain.Info,
	job domain.Job,
) (settled bool, err error) {
	if job.Kind != domain.JobLive || job.State != domain.JobFailed || !s.ownJob(job) {
		return false, nil
	}
	if sent, err := sentPart(ctx, s.observer.Jobs, job); err != nil || !sent {
		return false, err
	}
	var end time.Time // of the stream, when the site tells
	if info.ReleaseTimestamp > 0 && info.Duration > 0 {
		end = time.Unix(info.ReleaseTimestamp, 0).Add(time.Duration(info.Duration * float64(time.Second)))
	}
	if job.UpdatedAt.After(maxTime(end, video.UpdatedAt)) {
		s.report.Skipped++
		return true, s.record(ctx, video, s.dealtWith(video, info)) // it has had that try
	}
	if err := s.observer.Jobs.Retry(ctx, job.ID, s.observer.now()); err != nil {
		return false, err
	}
	s.report.Queued++
	return true, s.record(ctx, video, ports.ObservationLive)
}
