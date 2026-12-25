package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

const (
	// twitchLookAgain is the wait before a video is asked for again that Twitch
	// refused although its list still shows it, and before a failed job of such a
	// video runs again. Twitch also says "does not exist" when it has a short
	// problem, and what it deletes nobody can fetch later.
	twitchLookAgain = 6 * time.Hour
	// twitchIncompleteFor is how old a job may be that is started again although
	// its downloads were incomplete: each attempt may fetch the whole video.
	twitchIncompleteFor = 2 * observerDay
	// twitchStreamRetry is the wait before a recording that failed starts again
	// while its stream still runs.
	twitchStreamRetry = 30 * time.Minute
	// twitchLedgerFor is how long after its start a past broadcast is looked up in
	// the ledger: a little longer than Twitch keeps any of them.
	twitchLedgerFor = 62 * observerDay
	// twitchOldestKey is where the times of the lists also hold the start of the
	// oldest past broadcast that the channel shows.
	twitchOldestKey = "twitch:oldest"
)

// twitchScan is what a check of a Twitch channel knows besides the ledger. The
// lists of Twitch tell more about a video than the ledger has columns for:
// whether it still runs and which stream it is a copy of. They are therefore read
// before the videos are looked at.
type twitchScan struct {
	login string
	// shown are the videos in the lists that this check has read, by ID.
	shown map[string]ports.Entry
	// current reports that the broadcasts were listed. Without that, a stream that
	// is not in shown may still run.
	current bool
	// absent holds the videos that archive.org was asked for in vain.
	absent map[string]bool
	// oldest is the stored start of the oldest past broadcast, and health how the
	// checks before went.
	oldest time.Time
	health ChannelHealth
}

func newTwitchScan(channel domain.Channel) *twitchScan {
	login, ok := TwitchLogin(channel)
	if !ok {
		return nil
	}
	return &twitchScan{login: login, shown: make(map[string]ports.Entry), absent: make(map[string]bool)}
}

func (t *twitchScan) missing(video domain.ChannelObservation) bool {
	return t != nil && t.absent[video.VideoID]
}

// twitchListings returns the lists that are due. The broadcasts, with the stream
// that runs now, are listed at every check, the others once a day.
func (s *channelScan) twitchListings(ctx context.Context) ([]channelListing, error) {
	checks, err := s.observer.Channels.ListChannelBackfillChecks(ctx, s.channel.ID)
	if err != nil {
		return nil, err
	}
	s.twitch.oldest, s.twitch.health = checks[twitchOldestKey], healthOf(checks)
	var listings []channelListing
	for _, section := range twitchSections(s.channel) {
		next := maxTime(checks[string(section)], checks[observerSectionRetryKey+string(section)])
		if section != links.TwitchBroadcasts && next.After(s.observer.now()) {
			continue
		}
		listings = append(listings, channelListing{twitch: section, url: links.TwitchSectionURL(s.twitch.login, section)})
	}
	return listings, nil
}

// listTwitch reads one list and stores its videos as pending.
func (s *channelScan) listTwitch(ctx context.Context, listing channelListing) error {
	if err := s.allowed(ctx, listing.url); err != nil {
		return s.failed(ctx, listing.url, err)
	}
	o, broadcasts := s.observer, listing.twitch == links.TwitchBroadcasts
	entries, err := observerRequest(ctx, o.listTimeout(), func(ctx context.Context) ([]ports.Entry, error) {
		return o.Resolver.Entries(ctx, listing.url, o.Fetch)
	})
	if errors.Is(err, domain.ErrNotLive) {
		entries, err = nil, nil
	}
	s.slow = s.slow || broadcasts && errors.Is(err, context.DeadlineExceeded)
	if broadcasts {
		if healthErr := s.noteHealth(ctx, err); healthErr != nil {
			err = errors.Join(err, healthErr)
		}
	}
	err = s.answered(ctx, listing.url, err)
	if s.stop || !slices.Contains(twitchSections(s.channel), listing.twitch) {
		return err
	}
	if err != nil {
		err = fmt.Errorf("list %s: %w", listing.twitch, err)
		if !broadcasts {
			err = errors.Join(err, s.nextListing(ctx, observerSectionRetryKey+string(listing.twitch), observerSectionRetry))
		}
		return err
	}
	items := make([]ports.ChannelFeedItem, 0, len(entries))
	for _, entry := range entries {
		s.twitch.shown[entry.ID] = entry
		items = append(items, ports.ChannelFeedItem{ID: entry.ID, URL: entry.URL, Title: entry.Title, PublishedAt: entry.StartedAt})
	}
	if err := s.store(ctx, items); err != nil || s.stop {
		return err
	}
	if !broadcasts {
		return s.nextListing(ctx, string(listing.twitch), observerOtherSectionEvery)
	}
	s.twitch.current = true
	return s.noteOldest(ctx, entries)
}

// noteOldest stores when the oldest past broadcast in the list began. Twitch
// deletes that one next.
func (s *channelScan) noteOldest(ctx context.Context, entries []ports.Entry) error {
	oldest := time.Unix(0, 0).UTC() // stands for none; the store takes no empty time
	for _, entry := range entries {
		if entry.Expires && !entry.StartedAt.IsZero() && (oldest.Unix() == 0 || entry.StartedAt.Before(oldest)) {
			oldest = entry.StartedAt
		}
	}
	if oldest.Equal(s.twitch.oldest) || oldest.Unix() == 0 && s.twitch.oldest.IsZero() {
		return nil
	}
	err := s.observer.Channels.SetChannelBackfillCheck(ctx, s.channel, twitchOldestKey, oldest)
	if errors.Is(err, domain.ErrChannelNotFound) {
		s.stop, s.gone = true, true
		return nil
	}
	return err
}

// lookAtTwitch looks at the videos of the ledger that may need something.
func (s *channelScan) lookAtTwitch(ctx context.Context) error {
	videos, err := s.twitchVideos(ctx)
	if err != nil {
		return err
	}
	for _, video := range videos {
		if s.stop || s.more {
			break
		}
		if s.looked[video.VideoID] || dormantVideo(s.channel, video) {
			continue
		}
		look := s.lookAtTwitchVideo
		if target, _ := links.Twitch(video.URL); target.Kind == links.TwitchStream {
			look = s.lookAtTwitchStream
		}
		if lookErr := look(ctx, video); lookErr != nil {
			err = errors.Join(err, fmt.Errorf("observe %s: %w", video.VideoID, lookErr))
		}
	}
	return err
}

// twitchVideos returns the open videos of the ledger and those that a list shows:
// first what runs now, then past broadcasts from the oldest, which Twitch deletes
// first, then the videos that stay.
func (s *channelScan) twitchVideos(ctx context.Context) ([]domain.ChannelObservation, error) {
	videos, err := s.observer.Channels.ListOpenObservations(ctx, s.channel.ID, s.observer.now().Add(-twitchLedgerFor))
	if err != nil {
		return nil, err
	}
	found := make(map[string]bool, len(videos))
	for _, video := range videos {
		found[video.VideoID] = true
	}
	for _, id := range slices.Sorted(maps.Keys(s.twitch.shown)) {
		if found[id] {
			continue
		}
		video, err := s.observer.Channels.GetObservation(ctx, s.channel.ID, id)
		if errors.Is(err, domain.ErrObservationNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		videos = append(videos, video)
	}
	rank := func(video domain.ChannelObservation) int {
		switch {
		case s.twitch.shown[video.VideoID].Running:
			return 0
		case !video.PublishedAt.IsZero():
			return 1
		default:
			return 2
		}
	}
	slices.SortStableFunc(videos, func(a, b domain.ChannelObservation) int {
		return cmp.Or(rank(a)-rank(b), a.PublishedAt.Compare(b.PublishedAt))
	})
	return videos, nil
}

// lookAtTwitchVideo decides without asking Twitch where the lists, the jobs and
// archive.org say enough.
func (s *channelScan) lookAtTwitchVideo(ctx context.Context, video domain.ChannelObservation) error {
	entry, shown := s.twitch.shown[video.VideoID]
	open := openVideo(video.Availability)
	switch {
	case !open && !shown:
		return nil // that Twitch deletes its videos is no news
	case !open && !restrictedVideo(video.Availability):
		return s.reviveJob(ctx, video)
	case entry.Running && video.Availability == ports.ObservationLive && s.channel.Options.DailyBytes > 0:
		return nil // its size is known after the end
	case video.Availability == ports.ObservationLive:
		if decided, err := s.lookAtWaitingJob(ctx, video); decided || err != nil {
			return err
		}
		return s.look(ctx, video) // it is being recorded, or has no job yet
	case streamVideo(video.Availability):
		return s.look(ctx, video) // it is being recorded, or its end is awaited
	case !s.due(video, domain.Job{}):
		return nil
	}
	if decided, err := s.decidedWithoutTwitch(ctx, video, entry); err != nil || decided {
		return err
	}
	return s.look(ctx, video)
}

// lookAtWaitingJob follows the job of a running stream that Twitch keeps. Until it
// has ended, the stream counts as one that runs. decided is false without such a job.
func (s *channelScan) lookAtWaitingJob(ctx context.Context, video domain.ChannelObservation) (decided bool, err error) {
	job, err := s.latestJob(ctx, s.address(video))
	switch {
	case err != nil || job.Kind != domain.JobVideo || !s.ownJob(job):
		return false, err
	case observedJobAtWork(job):
		s.skip(video)
		return true, nil
	default:
		return true, s.record(ctx, video, observerRecordedState)
	}
}

// decidedWithoutTwitch settles a video by what the jobs and archive.org know.
func (s *channelScan) decidedWithoutTwitch(ctx context.Context, video domain.ChannelObservation, entry ports.Entry) (bool, error) {
	if decided, err := s.decidedByJob(ctx, video); err != nil || decided {
		return decided, err
	}
	if decided, err := s.decidedByStream(ctx, video, entry.StreamID, false); err != nil || decided {
		return decided, err
	}
	if s.probes == 0 || entry.Running || !observerQuotaAvailable(&s.channel, 1) {
		return false, nil // the look that follows ends for the same reason, or asks Twitch
	}
	return s.decidedByArchive(ctx, video, entry)
}

// decidedByJob settles a video for which somebody already created a job.
func (s *channelScan) decidedByJob(ctx context.Context, video domain.ChannelObservation) (bool, error) {
	job, err := s.videoJob(ctx, video)
	switch {
	case err != nil || job.ID == "" || job.Kind != domain.JobVideo || job.State == domain.JobSkipped:
		return false, err // a skipped job says nothing: archive.org is asked
	case observedJobUnfinished(job) && !s.ownJob(job):
		// Another user's job does the work. They may still cancel it.
		return true, s.leaveOpen(ctx, video, ports.ObservationPending)
	default:
		s.report.Skipped++
		return true, s.record(ctx, video, observerRecordedState)
	}
}

// decidedByStream settles a past broadcast whose stream was recorded before
// Twitch showed the broadcast. While the recording goes on, the broadcast waits:
// it is archived when the recording fails. asked reports that Twitch had to be
// asked for the number of the stream, so that the next look must not follow soon.
func (s *channelScan) decidedByStream(ctx context.Context, video domain.ChannelObservation, stream string, asked bool) (bool, error) {
	if stream == "" {
		return false, nil
	}
	job, err := s.latestJob(ctx, links.TwitchStreamURL(s.twitch.login, stream))
	if err != nil {
		return false, err
	}
	if observedJobAtWork(job) {
		if asked {
			return true, s.leaveOpen(ctx, video, ports.ObservationPending)
		}
		s.skip(video)
		return true, nil
	}
	recorded, err := s.finishedByJob(ctx, job)
	if err != nil || !recorded {
		return false, err
	}
	s.report.Skipped++
	return true, s.record(ctx, video, observerRecordedState)
}

// decidedByArchive settles a video that is on archive.org already.
func (s *channelScan) decidedByArchive(ctx context.Context, video domain.ChannelObservation, entry ports.Entry) (bool, error) {
	extractor := twitch.ExtractorVideo
	if target, _ := links.Twitch(video.URL); target.Kind == links.TwitchClip {
		extractor = twitch.ExtractorClip
	}
	found, err := s.archived(ctx, domain.Info{
		ID: video.VideoID, Extractor: extractor, WebpageURL: video.URL, Title: video.Title, StreamID: entry.StreamID,
	})
	switch {
	case err != nil:
		s.probes--
		s.looked[video.VideoID] = true
		return false, errors.Join(err, s.record(ctx, video, video.Availability))
	case !found:
		s.twitch.absent[video.VideoID] = true
		return false, nil
	}
	s.probes--
	s.skip(video)
	return true, s.record(ctx, video, observerRecordedState)
}

// decideTwitch acts on what Twitch said about a video that is a copy of a recorded
// stream, or of one that still runs. The job of a running one that Twitch keeps
// waits for the end. decided is false for every other video.
func (s *channelScan) decideTwitch(ctx context.Context, video domain.ChannelObservation, info domain.Info, job domain.Job) (decided bool, err error) {
	if s.twitch == nil {
		return false, nil
	}
	if decided, err := s.decidedByStream(ctx, video, info.StreamID, true); err != nil || decided || !info.KeptBySite {
		return decided, err
	}
	if video.PublishedAt.IsZero() {
		video.PublishedAt = BroadcastStart(info)
	}
	if s.channel.Options.DailyBytes > 0 && !observedJobUnfinished(job) {
		return true, s.leaveOpen(ctx, video, ports.ObservationLive) // its size is known after the end
	}
	return true, s.archive(ctx, video, info, job)
}

// lookAtTwitchStream follows a stream of which Twitch keeps no public video. The
// list of this check says whether it still runs, so Twitch is not asked again.
func (s *channelScan) lookAtTwitchStream(ctx context.Context, video domain.ChannelObservation) error {
	entry, shown := s.twitch.shown[video.VideoID]
	open := openVideo(video.Availability)
	if !open && (!shown || !restrictedVideo(video.Availability)) {
		return nil
	}
	job, err := s.latestJob(ctx, video.URL)
	if err != nil || observedJobAtWork(job) {
		return err // the recorder asks Twitch itself
	}
	ended, err := s.finishedByJob(ctx, job)
	switch {
	case err != nil:
		return err
	case ended, job.ErrorKind == handedOverKind:
		return s.record(ctx, video, observerRecordedState)
	case shown:
		return s.recordTwitchStream(ctx, video, entry, job)
	case !s.twitch.current:
		return nil
	}
	if again, err := s.finishRecording(ctx, video, job); err != nil || again {
		return err
	}
	return s.record(ctx, video, ports.ObservationUnavailable) // it is over, and nothing is left of it
}

// finishRecording gives the failed recording of a stream that is over one more try, as
// resumeRecording does for a stream that becomes a video: what was recorded may still
// wait on the disk, and the item is not finished. A past broadcast of the same stream is
// the better copy; then the recording stays as it is.
func (s *channelScan) finishRecording(ctx context.Context, video domain.ChannelObservation, job domain.Job) (again bool, err error) {
	hadIt := video.Availability == ports.ObservationPostLive
	if hadIt || job.Kind != domain.JobLive || job.State != domain.JobFailed || !s.ownJob(job) {
		return false, nil
	}
	for _, entry := range s.twitch.shown {
		if entry.StreamID == video.VideoID && entry.Kind != domain.JobLive {
			return false, nil
		}
	}
	ledger, ok := s.observer.Jobs.(ports.LiveSegmentStore)
	if !ok {
		return false, nil
	}
	segments, err := ledger.ListLiveSegments(ctx, job.ID)
	if err != nil || len(segments) == 0 {
		return false, err
	}
	video.Availability = ports.ObservationPostLive
	return true, s.retryJob(ctx, video, job, s.observer.now())
}

// recordTwitchStream makes sure that a stream that runs now is being recorded.
func (s *channelScan) recordTwitchStream(ctx context.Context, video domain.ChannelObservation, entry ports.Entry, job domain.Job) error {
	if job.ID == "" || !s.ownJob(job) {
		return s.recordStream(ctx, video, domain.Info{
			ID: entry.ID, Extractor: twitch.ExtractorStream, Title: entry.Title, WebpageURL: video.URL,
			LiveStatus: "is_live", Availability: observerRecordedState, StreamID: entry.ID,
		}, job)
	}
	now := s.observer.now()
	if job.State == domain.JobBlocked || job.UpdatedAt.Add(twitchStreamRetry).After(now) {
		return nil // a blocked job needs its user
	}
	// The recording failed, or a short interruption looked like the end. What runs
	// now is lost when nobody records it.
	video.Availability = ports.ObservationLive
	return s.retryJob(ctx, video, job, now)
}

// reviveJob starts the failed job of a video again while Twitch still shows the
// video, at most once a day. A job that the user cancelled stays cancelled.
func (s *channelScan) reviveJob(ctx context.Context, video domain.ChannelObservation) error {
	job, err := s.latestJob(ctx, s.address(video))
	now := s.observer.now()
	if err != nil || !s.ownJob(job) || !revivable(job, now) || !observerQuotaAvailable(&s.channel, 1) {
		return err
	}
	due := job.UpdatedAt.Add(twitchLookAgain)
	if video.UpdatedAt.Sub(job.CreatedAt) > time.Hour { // it was started again before
		due = maxTime(due, video.UpdatedAt.Add(observerDay))
	}
	if due.After(now) {
		return nil
	}
	return s.retryJob(ctx, video, job, s.archiveFrom(video))
}

// revivable reports a video job that ended without archiving the video although
// another attempt may succeed.
func revivable(job domain.Job, now time.Time) bool {
	switch {
	case job.State == domain.JobBlocked:
		return job.ErrorKind == liveNotFinishedKind
	case job.State != domain.JobFailed:
		return false
	default:
		return job.ErrorKind != "incomplete_download" || now.Sub(job.CreatedAt) < twitchIncompleteFor
	}
}

func (s *channelScan) retryJob(ctx context.Context, video domain.ChannelObservation, job domain.Job, notBefore time.Time) error {
	err := s.observer.Jobs.Retry(ctx, job.ID, notBefore)
	switch {
	case errors.Is(err, domain.ErrJobAlreadyQueued), errors.Is(err, domain.ErrJobNotFound):
		return nil // somebody else was faster
	case err != nil:
		return err
	}
	s.report.Queued++
	return s.record(ctx, video, video.Availability)
}

// twitchAnswer checks that Twitch spoke about the video that was asked for, never
// about the next stream of the channel. Twitch does not say that a video is
// public, but it says when one is not.
func twitchAnswer(asked string, info domain.Info) (domain.Info, error) {
	answered, ok := links.Twitch(info.WebpageURL)
	if wanted, _ := links.Twitch(asked); !ok || answered.Canonical != wanted.Canonical {
		return domain.Info{}, fmt.Errorf("%w: the link leads to another video now", domain.ErrUnavailable)
	}
	info.WebpageURL = answered.Canonical
	if info.Availability == "" {
		info.Availability = observerRecordedState
	}
	return info, nil
}
