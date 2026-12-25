package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// observerStreamLead is how long before its scheduled start a stream's job may
// run, so that the recorder is ready in time.
const observerStreamLead = 2 * time.Minute

// observerMaxMisses is how many videos may turn out larger than the rest of the
// day's byte limit before the day counts as used up. Their size is known only
// after a request, so a long backlog would otherwise be asked about in vain.
const observerMaxMisses = 3

// lookAtVideos looks at the open videos that are due, most urgent first.
func (s *channelScan) lookAtVideos(ctx context.Context) error {
	if s.stop {
		return nil
	}
	s.reachable = s.reachableSince(ctx)
	if s.twitch != nil {
		return s.lookAtTwitch(ctx)
	}
	videos, err := s.observer.Channels.ListOpenObservations(ctx, s.channel.ID,
		s.observer.now().Add(-observerRecheckFor))
	if err != nil {
		return err
	}
	sortVideosByUrgency(videos)
	for i, video := range videos {
		if s.stop || s.more {
			break
		}
		if s.looked[video.VideoID] || dormantVideo(s.channel, video) {
			continue
		}
		archived, searchErr := s.settleArchived(ctx, videos[i:])
		if err = errors.Join(err, searchErr); archived || s.stop {
			continue
		}
		if lookErr := s.look(ctx, video); lookErr != nil {
			err = errors.Join(err, fmt.Errorf("observe %s: %w", video.VideoID, lookErr))
		}
	}
	return err
}

// look decides without a request where the ledger, the job store and the daily
// limits allow it, and asks the site otherwise.
func (s *channelScan) look(ctx context.Context, video domain.ChannelObservation) error {
	job, decided, err := s.lookAtJob(ctx, video)
	if err != nil || decided {
		return err
	}
	if !s.due(video, job) {
		return nil
	}
	if openVideo(video.Availability) && !observedJobUnfinished(job) && !observerQuotaAvailable(&s.channel, 1) {
		s.skip(video) // it needs a job, and today's limit is used up
		return nil
	}
	if s.probes == 0 {
		s.more = true
		return nil
	}
	if !s.pause(ctx, video.URL) {
		return nil
	}
	if ok, err := s.ready(ctx, video.URL); !ok {
		if !s.stop {
			s.skip(video)
		}
		return err
	}
	s.probes--
	s.looked[video.VideoID] = true
	return s.ask(ctx, video, job)
}

// ask requests the current state of a video and acts on the answer.
func (s *channelScan) ask(ctx context.Context, video domain.ChannelObservation, job domain.Job) error {
	info, err := s.probe(ctx, video)
	if s.stop {
		return err
	}
	if reloadErr := s.reload(ctx); reloadErr != nil || s.stop || dormantVideo(s.channel, video) {
		return errors.Join(err, reloadErr)
	}
	if err != nil {
		return s.probeFailed(ctx, video, job, err)
	}
	if err = s.decide(ctx, video, info); errors.Is(err, errSettingsChanged) {
		return nil
	}
	return err
}

// due reports whether it is time to look at a video again. With daily limits, a
// new day gives every waiting video its chance, the oldest first; otherwise
// large ones could always come when the day's budget is already small.
func (s *channelScan) due(video domain.ChannelObservation, job domain.Job) bool {
	now := s.observer.now()
	limited := s.channel.Options.DailyVideos > 0 || s.channel.Options.DailyBytes > 0
	if limited && video.Availability == ports.ObservationPending &&
		video.UpdatedAt.In(now.Location()).Format(time.DateOnly) != now.Format(time.DateOnly) {
		return true
	}
	if restrictedVideo(video.Availability) && video.UpdatedAt.Before(s.reachable) {
		return true
	}
	at, ok := nextVideoLook(video, job)
	if s.twitch != nil && video.Availability == ports.ObservationUnavailable {
		at = video.UpdatedAt.Add(twitchLookAgain)
	}
	return ok && !at.After(now)
}

// lookAtJob returns the job of a stream. decided reports that nothing is left
// to do now: the job is at work, or it has already decided about the stream.
func (s *channelScan) lookAtJob(
	ctx context.Context,
	video domain.ChannelObservation,
) (job domain.Job, decided bool, err error) {
	if !streamVideo(video.Availability) {
		return domain.Job{}, false, nil
	}
	job, err = s.latestJob(ctx, s.address(video))
	if err != nil || observedJobRunning(job) {
		return job, err == nil, err
	}
	decided, err = s.finishedByJob(ctx, job)
	if err != nil || !decided {
		return job, false, err
	}
	return job, true, s.record(ctx, video, observerRecordedState)
}

func (s *channelScan) skip(video domain.ChannelObservation) {
	s.looked[video.VideoID] = true
	s.report.Skipped++
}

// address returns the URL that requests and jobs use for a video. On YouTube it
// is built from the video ID; the stored one only tells how the video was found.
func (s *channelScan) address(video domain.ChannelObservation) string {
	if url, err := youtubeObservationURL(s.channel.ID, video.VideoID); err == nil && url != "" {
		return url
	}
	return video.URL
}

func (s *channelScan) probe(ctx context.Context, video domain.ChannelObservation) (domain.Info, error) {
	url, youtube := s.address(video), channelIDURL(s.channel.ID)
	if err := s.allowed(ctx, url); err != nil {
		return domain.Info{}, err
	}
	o := s.observer
	info, err := observerRequest(ctx, o.probeTimeout(), func(ctx context.Context) (domain.Info, error) {
		return s.visitVideo(ctx, video.VideoID, url)
	})
	if err != nil {
		return domain.Info{}, s.failed(ctx, url, err)
	}
	if youtube {
		if info.ID != video.VideoID || !strings.EqualFold(info.Extractor, "youtube") {
			return domain.Info{}, errors.New("YouTube probe identity does not match the observed video")
		}
		info.WebpageURL = url
	}
	if info.WebpageURL == "" {
		info.WebpageURL = url
	}
	if info.ID == "" {
		info.ID = video.VideoID
	}
	// yt-dlp appends the current minute to the title of a running stream.
	if info.Title == "" || info.LiveStatus == "is_live" && video.Title != "" {
		info.Title = video.Title
	}
	if s.twitch != nil {
		return twitchAnswer(url, info)
	}
	return info, nil
}

// probeFailed records why a video cannot be archived. Such a video is not an
// error of the scan; it is looked at again much later. Any other error leaves
// the video as it is, and the next look waits longer than this one did.
func (s *channelScan) probeFailed(
	ctx context.Context,
	video domain.ChannelObservation,
	job domain.Job,
	err error,
) error {
	state := ""
	switch {
	case errors.Is(err, domain.ErrMembersOnly):
		state = "subscriber_only"
	case errors.Is(err, domain.ErrAgeRestricted), errors.Is(err, domain.ErrLoginRequired):
		state = "needs_auth"
	case errors.Is(err, domain.ErrUnavailable), errors.Is(err, domain.ErrNotLive):
		state = ports.ObservationUnavailable
	}
	if state != "" && !observedJobAtWork(job) {
		s.report.Skipped++
		return s.record(ctx, video, state)
	}
	if state != "" { // the stream's job is still to come and may succeed
		err = nil
	}
	return errors.Join(err, s.record(ctx, video, video.Availability))
}

// decide acts on the state of a video that the site has just reported.
func (s *channelScan) decide(ctx context.Context, video domain.ChannelObservation, info domain.Info) error {
	selected, known := s.wanted(video, info)
	video.Title = info.Title
	if !channelIDURL(s.channel.ID) {
		video.URL = info.WebpageURL
	}
	switch {
	case !openVideo(video.Availability) && !restrictedVideo(video.Availability),
		s.closed(video, info):
		// Dealt with before, or not public: only its availability is news.
		s.report.Skipped++
		return s.record(ctx, video, s.dealtWith(video, info))
	case !known:
		return s.leaveOpen(ctx, video, ports.ObservationPending)
	case !selected:
		s.report.Skipped++
		return s.record(ctx, video, ports.ObservationUnselected)
	case info.LiveStatus == "post_live":
		// The video is not ready, and a job would be refused.
		return s.leaveOpen(ctx, video, ports.ObservationPostLive)
	}
	if restrictedVideo(video.Availability) {
		// It was released. From now on it is a new video that waits for its job,
		// however long the daily limit or an error keeps it from getting one.
		if err := s.record(ctx, video, ports.ObservationPending); err != nil || s.stop {
			return err
		}
		video.Availability = ports.ObservationPending
	}
	job, err := s.videoJob(ctx, video)
	if err != nil {
		return err
	}
	if decided, err := s.decideTwitch(ctx, video, info, job); err != nil || decided {
		return err
	}
	if info.LiveStatus == "is_live" || info.LiveStatus == "is_upcoming" {
		return s.recordStream(ctx, video, info, job)
	}
	return s.archive(ctx, video, info, job)
}

// wanted applies the settings to a video. One that was listed is wanted while
// its section still offers it; one that the feed named is matched to a section
// by what it is. known is false for a premiere or stream that has not ended when
// only one of Videos and Live is selected: which of the two it is shows
// afterwards.
func (s *channelScan) wanted(video domain.ChannelObservation, info domain.Info) (selected, known bool) {
	if s.twitch != nil {
		return twitchSelected(s.channel, video), true
	}
	section, _ := listedIn(s.channel, video)
	switch {
	case sectionOffers(s.channel, video):
		return true, true
	case video.PublishedAt.IsZero(), !s.feed:
		return section == "", true
	}
	videos, streams := sectionSelected(s.channel, links.SectionVideos), sectionSelected(s.channel, links.SectionStreams)
	switch info.LiveStatus {
	case "is_live", "is_upcoming", "post_live":
		return streams, streams || !videos
	case "was_live":
		return streams, true
	}
	if section == links.SectionShorts || strings.HasPrefix(video.URL, observerShortsURL) {
		return sectionSelected(s.channel, links.SectionShorts), true
	}
	return videos, true
}

// gaveUpBefore reports a live job that stopped before its stream began. One
// whose upload the archive refused is left to its user.
func gaveUpBefore(job domain.Job, start time.Time) bool {
	return job.Kind == domain.JobLive && job.State == domain.JobBlocked && job.UpdatedAt.Before(start) &&
		!refusedByArchive(job)
}

// recordStream makes sure that a running or scheduled stream has one live job.
func (s *channelScan) recordStream(
	ctx context.Context,
	video domain.ChannelObservation,
	info domain.Info,
	job domain.Job,
) error {
	var start time.Time
	if info.ReleaseTimestamp > 0 {
		start = time.Unix(info.ReleaseTimestamp, 0)
	}
	state, notBefore := ports.ObservationLive, s.observer.now()
	if info.LiveStatus == "is_upcoming" {
		state, notBefore = ports.ObservationUpcoming, maxTime(notBefore, start.Add(-observerStreamLead))
	}
	switch {
	case gaveUpBefore(job, start):
		// It gave up before the stream began, for example because the stream was
		// postponed by days. A job that is blocked during the stream stays so.
		if err := s.observer.Jobs.Retry(ctx, job.ID, notBefore); err != nil {
			return err
		}
		return s.leaveOpen(ctx, video, state)
	case job.Kind == domain.JobLive && !observedJobUnfinished(job):
		// The recording ended or failed. One is enough: the video that follows
		// the stream is archived when there is no recording.
		return s.leaveOpen(ctx, video, state)
	case !observedJobUnfinished(job) && s.channel.Options.DailyBytes > 0:
		// The size of a stream is not known in advance, so it cannot respect a
		// byte limit. Its video can.
		return s.leaveOpen(ctx, video, ports.ObservationPending)
	case !observedJobUnfinished(job) && !observerQuotaAvailable(&s.channel, 0):
		return s.leaveOpen(ctx, video, ports.ObservationPending)
	}
	want := observedJob{kind: domain.JobLive, notBefore: notBefore}
	if _, err := s.enqueue(ctx, video, info, job, want); err != nil || s.stop {
		return err
	}
	return s.record(ctx, video, state)
}

// archive makes sure that a finished video has a job, is archived, or was
// already dealt with by a job of its own.
func (s *channelScan) archive(
	ctx context.Context,
	video domain.ChannelObservation,
	info domain.Info,
	job domain.Job,
) error {
	if observedJobRunning(job) && job.Kind == domain.JobLive {
		return s.leaveOpen(ctx, video, ports.ObservationLive)
	}
	finished, settled, err := s.finished(ctx, video, info, job)
	if err != nil || settled {
		return err
	}
	if finished {
		s.report.Skipped++
		return s.record(ctx, video, s.dealtWith(video, info))
	}
	size, fits, err := s.fitsToday(ctx, video, info, job)
	if err != nil || !fits {
		return err
	}
	queued, err := s.enqueue(ctx, video, info, job, observedJob{
		kind: domain.JobVideo, size: size, notBefore: s.archiveFrom(video),
	})
	switch {
	case err != nil || s.stop:
		return err
	case queued.Kind != domain.JobVideo:
		return s.record(ctx, video, ports.ObservationLive) // the recorder has just started
	case queued.Existing && !s.ownJob(queued):
		// Another user's job does the work. They may still cancel it.
		return s.record(ctx, video, ports.ObservationPending)
	default:
		return s.record(ctx, video, s.queuedState(video, info))
	}
}

// finished reports whether a job or archive.org has the video already. settled means
// that everything was done for it, see resumeRecording.
func (s *channelScan) finished(
	ctx context.Context,
	video domain.ChannelObservation,
	info domain.Info,
	job domain.Job,
) (finished, settled bool, err error) {
	if finished, err = s.finishedByJob(ctx, job); err != nil || finished {
		return finished, false, err
	}
	if settled, err = s.resumeRecording(ctx, video, info, job); err != nil || settled {
		return false, settled, err
	}
	if s.twitch.missing(video) {
		return false, false, nil // it was asked a moment ago
	}
	if finished, err = s.archived(ctx, info); err != nil {
		err = errors.Join(err, s.record(ctx, video, video.Availability))
	}
	return finished, false, err
}

// queuedState is the state of a video that has a job now. A stream that the site
// keeps counts as running until its job has ended.
func (s *channelScan) queuedState(video domain.ChannelObservation, info domain.Info) string {
	if info.KeptBySite {
		return ports.ObservationLive
	}
	return s.dealtWith(video, info)
}

// fitsToday compares the video with the channel's daily limits, unless a job
// for it already exists. A video that does not fit stays in the ledger.
func (s *channelScan) fitsToday(
	ctx context.Context,
	video domain.ChannelObservation,
	info domain.Info,
	job domain.Job,
) (size int64, fits bool, err error) {
	size, err = estimatedObserverBytes(info)
	if err == nil && s.channel.DailyByteCount < 0 {
		err = errors.New("channel daily byte count is negative")
	}
	limit := s.channel.Options.DailyBytes
	switch {
	case err != nil:
		return 0, false, errors.Join(err, s.record(ctx, video, video.Availability))
	case observedJobUnfinished(job):
		return size, true, nil
	case limit > 0 && size == 0:
		state := ports.ObservationPending
		if s.observer.now().Sub(video.CreatedAt) >= observerDay {
			state = ports.ObservationOverLimit // the site is not going to tell
		}
		return 0, false, errors.Join(errors.New("channel daily byte limit requires a size estimate"),
			s.record(ctx, video, state))
	case limit > 0 && size > limit:
		return 0, false, errors.Join(
			fmt.Errorf("video needs about %d bytes, more than the channel's daily byte limit of %d", size, limit),
			s.record(ctx, video, ports.ObservationOverLimit))
	case observerQuotaAvailable(&s.channel, size):
		return size, true, nil
	}
	if observerQuotaAvailable(&s.channel, 0) {
		if s.misses++; s.misses == observerMaxMisses {
			s.channel.DailyByteCount = limit
		}
	}
	return 0, false, s.leaveOpen(ctx, video, ports.ObservationPending)
}

// archiveFrom returns when the job of a video may start.
func (s *channelScan) archiveFrom(video domain.ChannelObservation) time.Time {
	from := video.PublishedAt.Add(s.channel.Options.Delay)
	if s.twitch != nil && !video.PublishedAt.IsZero() {
		return from // a time in the past: the queue takes the oldest first
	}
	return maxTime(s.observer.now(), from)
}

// archived looks for a video whose page was just read, by the address that its item
// would carry. A name that another video took is no answer: the job that the video
// gets tells the user about it.
func (s *channelScan) archived(ctx context.Context, info domain.Info) (bool, error) {
	known := ArchivedVideos{Archive: s.observer.Archive, Items: s.observer.Archived.Items}
	return observerRequest(ctx, s.observer.probeTimeout(), func(ctx context.Context) (bool, error) {
		_, archived, err := known.find(ctx, published(known.Items, info, Options{}))
		return archived, err
	})
}

// leaveOpen records the look and keeps the video for a later one.
func (s *channelScan) leaveOpen(ctx context.Context, video domain.ChannelObservation, state string) error {
	s.report.Skipped++
	return s.record(ctx, video, state)
}

// record stores the state of a video. Like save, it also runs during a
// shutdown: a job that exists must not be created again.
func (s *channelScan) record(ctx context.Context, video domain.ChannelObservation, state string) error {
	before := video.Availability
	video.Availability = state
	ctx, cancel := observerSaveContext(ctx)
	defer cancel()
	_, err := s.observer.Channels.UpsertChannelObservation(ctx, s.channel, video)
	if errors.Is(err, domain.ErrChannelNotFound) {
		s.stop, s.gone = true, true
		return nil
	}
	if err == nil && before != "" && !openVideo(before) && before != state {
		s.report.Changes++
	}
	return err
}
