package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// JobSubmitter resolves user-supplied links and persists one durable job per
// video. Playlists and channels are expanded before they enter the queue.
type JobSubmitter struct {
	Store    ports.JobStore
	Resolver ports.Resolver
	// Archived finds the videos that need no job.
	Archived ArchivedVideos
	// OnWarning, when set, is told why Archived could not look at all videos. Their
	// jobs do so later.
	OnWarning func(error)
	// Routes, when set, tells after a bot check whether another route is left.
	Routes SiteRoutes
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
	// Access, when set, looks up links with the login sessions of the user.
	Access *access.Guard
}

// Submit resolves and deduplicates urls, then enqueues each video with the
// same immutable archive-options snapshot and owner. A link to a running or
// scheduled stream becomes a live job. The result also holds jobs that already
// existed (Job.Existing); one of those may be blocked and will not run. A video
// that archive.org holds already gets no job: its entry has no ID, the state
// JobSkipped and the page of the item. When its link names the video, the site is
// not contacted at all. When archive.org holds only a part of a video, because an
// earlier job was cut off, that job is returned as an existing one: retried, it adds
// the rest.
//
// A link that cannot be queued does not keep the others out: the error is then a
// *UnqueuedLinksError, and the jobs of the others are returned with it. A link that
// names its video is queued also when the site asks for a bot check, because the job
// waits for the site by itself.
func (s JobSubmitter) Submit(
	ctx context.Context,
	urls []string,
	options Options,
	userID, chatID int64,
) ([]domain.Job, error) {
	s.Resolver = keepPauses(s.Access.Resolver(s.Resolver, access.Visitor{Owner: domain.OwnerOf(userID)}), s.Store, s.Routes, s.Now)
	if options.Collection == "" && namesSeveral(urls) {
		return nil, ErrCollectionRequired
	}
	found, refused, err := s.resolve(ctx, urls, options)
	if err != nil {
		return nil, err
	}
	if len(found) > 1 && options.Collection == "" {
		return nil, ErrCollectionRequired
	}
	jobs := make([]domain.Job, 0, len(found))
	for _, video := range found {
		if video.archived != nil {
			jobs = append(jobs, archivedJob(video, userID, chatID))
			continue
		}
		if video.cutOff != nil {
			job := *video.cutOff
			job.Existing = true
			jobs = append(jobs, job)
			continue
		}
		durable := JobOptions(options)
		durable.Title = video.title
		job, err := s.Store.Enqueue(ctx, domain.Job{
			URL:       video.url,
			Kind:      video.kind,
			NotBefore: video.startsAt,
			Options:   durable,
			UserID:    userID,
			ChatID:    chatID,
		})
		if err != nil {
			return nil, fmt.Errorf("enqueue %s: %w", video.url, err)
		}
		job.AwaitsEnd = video.awaitsEnd
		jobs = append(jobs, job)
	}
	if len(refused) > 0 {
		return jobs, &UnqueuedLinksError{Links: refused}
	}
	return jobs, nil
}

// UnqueuedLink is a link that got no job, and why.
type UnqueuedLink struct {
	URL string
	Err error
}

// UnqueuedLinksError names the links of a request that got no job.
type UnqueuedLinksError struct{ Links []UnqueuedLink }

// Error implements error.
func (e *UnqueuedLinksError) Error() string {
	texts := make([]string, 0, len(e.Links))
	for _, link := range e.Links {
		texts = append(texts, fmt.Sprintf("resolve %s: %v", link.URL, link.Err))
	}
	return strings.Join(texts, "\n")
}

// Unwrap returns the reasons.
func (e *UnqueuedLinksError) Unwrap() []error {
	reasons := make([]error, 0, len(e.Links))
	for _, link := range e.Links {
		reasons = append(reasons, link.Err)
	}
	return reasons
}

// namesSeveral reports links that are sure to stand for more than one video.
func namesSeveral(urls []string) bool {
	videos := map[string]bool{}
	for _, url := range urls {
		target, onTwitch := links.Twitch(url)
		running := onTwitch && url == links.TwitchSectionURL(target.Login, links.TwitchLive)
		if namesList(url) && !running {
			return true
		}
		if canonical, ok := links.SingleVideo(url); ok {
			videos[canonical] = true
		}
	}
	return len(videos) > 1
}

// tell reports a step to OnEvent.
func (o Options) tell(event Event) {
	if o.OnEvent != nil {
		o.OnEvent(event)
	}
}

// archivedJob stands for a video that needs no job.
func archivedJob(video submission, userID, chatID int64) domain.Job {
	return domain.Job{
		URL: video.url, State: domain.JobSkipped, Identifier: video.archived.Identifier, ItemURL: video.archived.URL,
		ErrorKind: jobErrorKind(domain.ErrAlreadyArchived), UserID: userID, ChatID: chatID,
	}
}

// JobOptions snapshots an archive run for durable queue storage.
func JobOptions(options Options) domain.JobOptions {
	return domain.JobOptions{
		Collection:     options.Collection,
		Fetch:          options.Fetch.Durable(),
		Meta:           cloneJobMetadata(options.Meta),
		Chat:           options.Chat,
		Comments:       options.Comments,
		FillIncomplete: options.FillIncomplete,
		DryRun:         options.DryRun,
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
// not tell whether the video is a stream. startsAt is set for a scheduled stream,
// and for a past broadcast that the site deletes after some time: the queue takes
// jobs in the order of that time, so the oldest broadcast comes first.
type submission struct {
	key      string
	url      string
	title    string // as far as the site told it
	kind     domain.JobKind
	startsAt time.Time
	// awaitsEnd reports a running stream that the site keeps as a video.
	awaitsEnd bool
	// archived is the item that holds the video already. stored means that the site
	// need not be asked: the video is archived, or a job is named that knows it.
	archived *domain.ExistingItem
	stored   bool
	// cutOff is the ended job that has sent only a part of the video.
	cutOff *domain.Job
}

func (s JobSubmitter) resolve(
	ctx context.Context,
	urls []string,
	options Options,
) (videos []submission, refused []UnqueuedLink, err error) {
	var (
		found   submissions
		missing []UnqueuedLink
	)
	archived, err := s.archivedLinks(ctx, urls, options)
	if err != nil {
		return nil, nil, err
	}
	for i, url := range urls {
		if video, ok := archived[i]; ok {
			found.add(video)
			continue
		}
		videos, err := s.lookUp(ctx, url, options)
		switch {
		case ctx.Err() != nil:
			return nil, nil, ctx.Err()
		case errors.Is(err, domain.ErrCookiesFile), errors.Is(err, domain.ErrRouteDown):
			return nil, nil, fmt.Errorf("resolve %s: %w", url, err) // so it would be with every link
		case errors.Is(err, domain.ErrSectionMissing):
			missing = append(missing, UnqueuedLink{URL: url, Err: err})
		case err != nil:
			refused = append(refused, UnqueuedLink{URL: url, Err: err})
		}
		for _, video := range videos {
			found.add(video)
		}
	}
	if len(found.videos) == 0 {
		// Few channels have every section, so a missing one is worth a word only when
		// there is nothing else.
		refused = append(refused, missing...)
	}
	return found.videos, refused, nil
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
			s.videos[at].learn(video)
		}
		return
	}
	if s.index == nil {
		s.index = make(map[string]int)
	}
	s.index[video.key], s.index[video.url] = len(s.videos), len(s.videos)
	s.videos = append(s.videos, video)
}

// learn takes over what a look at the video itself told.
func (v *submission) learn(probed submission) {
	v.kind, v.awaitsEnd, v.title = probed.kind, probed.awaitsEnd, cmp.Or(probed.title, v.title)
	if !probed.startsAt.IsZero() {
		v.startsAt = probed.startsAt
	}
}

// lookUp lists the videos behind url. The link of a single YouTube or Twitch
// video needs only the metadata probe. Of the videos of other links, only one
// that stands alone is probed, and one whose stream still runs.
func (s JobSubmitter) lookUp(ctx context.Context, url string, options Options) ([]submission, error) {
	fetch := options.Fetch
	if canonical, single := links.SingleVideo(url); single {
		video, err := s.probe(ctx, canonical, fetch)
		if errors.Is(err, domain.ErrBotCheck) || errors.Is(err, domain.ErrRouteDown) {
			// The job waits for the site or a route by itself, and looks at the page then.
			return []submission{{key: canonical, url: canonical}}, nil
		}
		if err != nil {
			return nil, err
		}
		return []submission{video}, nil
	}
	options.tell(Event{Kind: EventListing, URL: url})
	entries, err := s.Resolver.Entries(ctx, url, fetch)
	if len(entries) == 1 && entries[0].Info != nil {
		return []submission{withState(listedVideo(entries[0]), *entries[0].Info)}, nil
	}
	var notStarted *domain.StreamNotStartedError
	if errors.As(err, &notStarted) {
		return []submission{{key: url, url: url, kind: domain.JobLive, startsAt: notStarted.StartsAt}}, nil
	}
	if err != nil {
		return nil, err
	}
	return s.describeListed(ctx, url, entries, options)
}

// describeListed describes the videos of a listing. Few of them need a look at their
// page, see lookUp.
func (s JobSubmitter) describeListed(ctx context.Context, url string, entries []ports.Entry, options Options) ([]submission, error) {
	videos := make([]submission, 0, len(entries))
	for _, entry := range entries {
		videos = append(videos, listedVideo(entry))
	}
	if len(videos) > 1 {
		options.tell(Event{Kind: EventFound, URL: url, Total: len(videos)})
		if err := s.markArchived(ctx, entries, videos, options); err != nil {
			return nil, err
		}
	}
	for i, entry := range entries {
		alone, runs := len(entries) == 1 && !entry.Running, entry.Kind == "" && entry.Running
		if videos[i].stored || !alone && !runs {
			continue
		}
		// The job reports a failing probe itself, with the usual retries.
		if probed, err := s.probe(ctx, videos[i].url, options.Fetch); err == nil {
			videos[i].learn(probed)
		}
	}
	return videos, nil
}

// probe tells whether the video at url is a running or scheduled stream. The
// kind stays empty when the site does not tell, because a stated kind would
// turn a waiting live job into a video job.
func (s JobSubmitter) probe(ctx context.Context, url string, fetch domain.FetchOptions) (submission, error) {
	video := submission{key: url, url: url}
	info, err := s.Resolver.Probe(ctx, url, fetch)
	var notStarted *domain.StreamNotStartedError
	if errors.As(err, &notStarted) {
		video.kind, video.startsAt = domain.JobLive, notStarted.StartsAt
		return video, nil
	}
	if errors.Is(err, domain.ErrSessionNeeded) {
		return video, nil // the job waits for the session and says which one
	}
	if err != nil {
		return submission{}, err
	}
	return withState(video, info), nil
}

// withState adds to video whether it is a stream, as its page tells.
func withState(video submission, info domain.Info) submission {
	video.title = cmp.Or(info.Title, video.title)
	switch info.LiveStatus {
	case "":
		video.kind = ""
	case "is_live":
		if info.KeptBySite {
			video.kind, video.awaitsEnd = domain.JobVideo, true
			break
		}
		video.kind = domain.JobLive
	case "is_upcoming":
		video.kind = domain.JobLive
		if info.ReleaseTimestamp > 0 {
			video.startsAt = time.Unix(info.ReleaseTimestamp, 0)
		}
	default:
		video.kind = domain.JobVideo
	}
	if video.kind != domain.JobLive {
		video.startsAt = BroadcastStart(info)
	}
	return video
}

// listedVideo describes a video as its listing does.
func listedVideo(entry ports.Entry) submission {
	video := submission{key: entryKey(entry), url: addressOf(entry), title: entry.Title, kind: entry.Kind}
	if entry.Kind != domain.JobLive {
		video.startsAt = entry.StartedAt
	}
	return video
}

// archivedLinks returns the videos that archive.org has, by the position of the
// link that names them. Their site need not be asked.
func (s JobSubmitter) archivedLinks(ctx context.Context, urls []string, options Options) (map[int]submission, error) {
	var (
		entries   []ports.Entry
		videos    []submission
		positions []int
	)
	for i, url := range urls {
		if entry, ok := KnownLink(url); ok {
			entries, positions = append(entries, entry), append(positions, i)
			videos = append(videos, submission{key: entry.URL, url: entry.URL})
		}
	}
	if err := s.markArchived(ctx, entries, videos, options); err != nil {
		return nil, err
	}
	archived := make(map[int]submission)
	for i, video := range videos {
		if video.stored {
			archived[positions[i]] = video
		}
	}
	return archived, nil
}

// markArchived notes which of the videos, which belong to entries, archive.org
// holds. One with an unfinished job is still submitted, which returns that job: it
// may just be sending the files.
func (s JobSubmitter) markArchived(ctx context.Context, entries []ports.Entry, videos []submission, options Options) error {
	if s.Archived.searches(len(entries)) {
		options.tell(Event{Kind: EventSearching, Total: len(entries)})
	}
	items, err := s.Archived.Among(ctx, entries)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && s.OnWarning != nil {
		s.OnWarning(fmt.Errorf("look for archived videos: %w", err))
	}
	cutOff, err := s.Archived.CutOff(ctx, s.Store, entries)
	if err != nil {
		return err
	}
	if len(items)+len(cutOff) == 0 {
		return nil
	}
	unfinished, err := s.unfinished(ctx)
	if err != nil {
		return err
	}
	for i, item := range items {
		videos[i].stored = true
		if !unfinished[videos[i].url] {
			videos[i].archived = &item
		}
	}
	for i, job := range cutOff {
		videos[i].stored, videos[i].archived = true, nil
		if !unfinished[videos[i].url] {
			videos[i].cutOff = &job
		}
	}
	return nil
}

// unfinished returns the addresses of all jobs that have not ended.
func (s JobSubmitter) unfinished(ctx context.Context) (map[string]bool, error) {
	const limit = 200
	urls := make(map[string]bool)
	for offset := 0; ; offset += limit {
		jobs, err := s.Store.List(ctx, domain.JobFilter{States: []domain.JobState{
			domain.JobQueued, domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying, domain.JobBlocked,
		}}, domain.JobPage{Limit: limit, Offset: offset})
		if err != nil {
			return nil, fmt.Errorf("list unfinished jobs: %w", err)
		}
		for _, job := range jobs {
			urls[job.URL] = true
		}
		if len(jobs) < limit {
			return urls, nil
		}
	}
}
