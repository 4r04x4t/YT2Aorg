// Package ports declares the interfaces the core needs from the outside world.
// Adapters in internal/adapters implement them; use cases depend only on these
// interfaces, so they can be tested with in-memory fakes.
package ports

import (
	"context"
	"errors"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Entry is one video found when resolving a link.
type Entry struct {
	// ID is the site's video ID. It may be derived from the URL ("url-<hash>")
	// when the site lists none; Probe tells the real ID.
	ID string
	// Extractor is yt-dlp's extractor name, e.g. "youtube".
	Extractor string
	// URL is the video's page URL.
	URL string
	// Title is the title if the listing provided it.
	Title string
	// Duration is the length of the video, or zero when the listing does not tell.
	Duration time.Duration
	// Info is what Probe would return, when the link led to a single video and its
	// page was read anyway. It ages, because it holds media links.
	Info *domain.Info
	// Kind is domain.JobLive for a stream that has to be recorded while it runs,
	// because the site keeps no video of it. Otherwise it is empty.
	Kind domain.JobKind
	// Running reports that the stream behind the video has not ended yet.
	Running bool
	// StartedAt is when the stream began, and StreamID the number it had; both are
	// empty when the listing does not tell.
	StartedAt time.Time
	StreamID  string
	// Expires reports that the site deletes the video by itself after some time.
	Expires bool
}

// Resolver turns a link (video, playlist, channel section) into videos.
type Resolver interface {
	// Entries lists the videos behind url without downloading them.
	Entries(ctx context.Context, url string, opts domain.FetchOptions) ([]Entry, error)
	// Probe returns the full metadata of one video without downloading it.
	Probe(ctx context.Context, url string, opts domain.FetchOptions) (domain.Info, error)
}

// Download is the result of downloading one video.
type Download struct {
	// Info is the parsed info.json written by the download.
	Info domain.Info
	// Files are all files written for the video: media, info.json,
	// description, thumbnail, subtitles. All live in the same directory.
	Files []domain.File
}

// Downloader downloads one video at best quality without transcoding.
type Downloader interface {
	Download(ctx context.Context, url, dir string, opts domain.FetchOptions) (Download, error)
}

// Archive is the Internet Archive.
type Archive interface {
	// Find reports whether the video is already archived, by tubeup
	// identifier and by original URL. found is false when nothing matches.
	Find(ctx context.Context, info domain.Info) (item domain.ExistingItem, found bool, err error)
	// Upload creates the item and uploads every file with its metadata.
	Upload(ctx context.Context, item domain.Item) error
	// Append uploads new files to an existing item without replacing its
	// metadata or creating a new item.
	Append(ctx context.Context, item domain.Item) error
	// Verify checks that every file of item is present in the archive. It
	// waits for the archive to list files that were just uploaded.
	Verify(ctx context.Context, item domain.Item) error
	// Present asks once, without waiting, whether every file of item is
	// already archived with the same content. It is false when a file is not
	// listed. A listed file with other content is ErrRemoteFileDiffers, and one
	// that cannot be compared yet is an error too: neither may be overwritten.
	Present(ctx context.Context, item domain.Item) (bool, error)
}

// RetryAccountingArchive uploads files whose initial sizes were already
// charged. It must call charge before each retry and before sending any bytes
// beyond those sizes, and stop if charge returns an error.
type RetryAccountingArchive interface {
	UploadWithRetryCharge(ctx context.Context, item domain.Item, charge func(context.Context, int64) error) error
}

// AnnouncingArchive uploads for a caller that has to know after a crash what the
// archive may have.
type AnnouncingArchive interface {
	// UploadAnnounced uploads the files of item in order. Unless create is set, the
	// item exists already and its metadata is not sent.
	UploadAnnounced(ctx context.Context, item domain.Item, create bool, steps UploadSteps) error
	// AppendAnnounced is Archive.Append with steps.
	AppendAnnounced(ctx context.Context, item domain.Item, steps UploadSteps) error
}

// UploadSteps are called while the files of an upload are sent, one after the other
// and never at the same time. When one fails, nothing more is sent. All but Charge are
// required.
type UploadSteps struct {
	// Announce names a file before the first request that sends it.
	Announce func(ctx context.Context, file domain.SentFile) error
	// HandOver comes right before the connection gets the last bytes of that file.
	// From then on the archive may have it, although nobody has heard so.
	HandOver func(ctx context.Context) error
	// TurnDown comes when the archive has answered such a file with an error, or when
	// the last bytes were not sent after all, so it does not have the file. The file may
	// be sent again after that.
	TurnDown func(ctx context.Context) error
	// Accept comes as soon as the archive has confirmed the file, before anything is
	// done for the next one.
	Accept func(ctx context.Context) error
	// Charge, when set, pays for bytes beyond the sizes that the caller has paid for,
	// see RetryAccountingArchive.
	Charge func(ctx context.Context, bytes int64) error
}

// DiskSpace reports free space for a directory.
type DiskSpace interface {
	Free(dir string) (bytes uint64, err error)
}

// DataBudget enforces a data cap (bytes downloaded plus uploaded per period).
type DataBudget interface {
	// Remaining returns the bytes left in the current period; limited is
	// false when no cap is configured.
	Remaining(ctx context.Context) (bytes int64, limited bool, err error)
	// Record adds bytes transferred to the current period.
	Record(ctx context.Context, bytes int64) error
	// RecordIfAvailable atomically records bytes only when the cap permits them.
	// A false result without an error means no bytes were recorded; on error,
	// the recording outcome may be uncertain.
	RecordIfAvailable(ctx context.Context, bytes int64) (bool, error)
}

// LeaseFilter limits the jobs a worker may claim.
type LeaseFilter struct {
	// Kinds are the job kinds the worker accepts; empty accepts every kind.
	Kinds []domain.JobKind
	// Except lists the jobs that workers of the same process still run. They
	// are skipped even when their lease looks expired, for example after the
	// machine slept.
	Except []string
	// Only, when it is not empty, names the jobs that the worker accepts.
	Only []string
	// Recorded accepts only streams that are recorded and wait to be uploaded after a
	// hold. Unrecorded accepts everything else.
	Recorded, Unrecorded bool
}

// UploadHolds tells whether anything may be sent to the Internet Archive.
type UploadHolds interface {
	// UploadHold returns what holds all uploads back, or the zero value.
	UploadHold(ctx context.Context) (domain.UploadHold, error)
}

// JobStore persists the durable queue. Implementations must make enqueue and
// lease atomic across concurrent callers and recover jobs with expired leases.
type JobStore interface {
	// Enqueue persists a job once, returning an existing unfinished job for
	// the same URL, with Existing set, instead of creating a duplicate. An
	// existing job that is not running takes over a different Kind, because a
	// live stream becomes a video when it ends; one that is running keeps its
	// kind. Callers compare the returned Kind with the requested one.
	//
	// The conversion makes the job runnable again with a fresh attempt budget
	// and keeps its owner and options. A live job that already recorded a
	// segment stays live, uploaded or not. An empty Kind means a video for a
	// new job and leaves an existing job as it is.
	//
	// A new video job with a NotBefore in the past keeps that time as its place in the
	// queue (domain.JobOptions.Place), whatever it has to wait for later.
	//
	// When both jobs are live and the existing one only waits for its stream to
	// start, an earlier NotBefore replaces the planned one; a zero NotBefore
	// means now.
	Enqueue(ctx context.Context, job domain.Job) (domain.Job, error)
	// Lease claims the next runnable job that filter allows; without a filter
	// every job qualifies. ok is false when no job is ready.
	Lease(ctx context.Context, owner string, ttl time.Duration, filter ...LeaseFilter) (job domain.Job, ok bool, err error)
	// Heartbeat renews an owned lease, even one that expired while the machine
	// slept, as long as no other worker took the job over.
	Heartbeat(ctx context.Context, id, owner string, ttl time.Duration) error
	// Update persists progress fields while retaining the supplied lease.
	Update(ctx context.Context, job domain.Job) error
	// Complete finishes an owned job in a terminal state.
	Complete(ctx context.Context, job domain.Job) error
	// Fail releases an owned job for retry at retryAt, or marks it failed
	// when retryAt is zero. It persists job.Attempts, so a run that made
	// progress can start a new attempt budget.
	Fail(ctx context.Context, job domain.Job, retryAt time.Time) error
	// Defer releases an owned job without counting the lease as an attempt. It
	// persists job.StartedAt, which tells how long the job has been waiting.
	Defer(ctx context.Context, job domain.Job, notBefore time.Time) error
	// Retry makes a terminal or blocked job runnable at notBefore, or one that
	// waits for the next period of the data cap or for a refused collection. A
	// job that is blocked because its item may be a leftover of an earlier
	// attempt (domain.ErrItemOwnershipUnverified) forgets its identifier and item
	// URL: the retry says that its owner looked at the item. So does a video job
	// that is done, that found its video archived already, or that is blocked for
	// an item without a video (domain.ErrIncompleteItem) or without smaller files
	// (domain.ErrSideFilesMissing) or for a refused upload
	// (domain.ErrArchiveRefused). Every other job keeps both.
	Retry(ctx context.Context, id string, notBefore time.Time) error
	// Cancel marks a job cancelled and invalidates its lease.
	Cancel(ctx context.Context, id string) error
	// Get returns one job by ID.
	Get(ctx context.Context, id string) (domain.Job, error)
	// List returns a bounded page matching filter in the order that page asks for.
	List(ctx context.Context, filter domain.JobFilter, page domain.JobPage) ([]domain.Job, error)
	// Stats returns totals grouped by state.
	Stats(ctx context.Context) (domain.JobStats, error)
}

// SentMemory remembers beyond one run what was sent to an item that archive.org does not
// list yet, so that nobody sends it again. Jobs keep such a journal themselves.
type SentMemory interface {
	// SentUploads returns what commands and jobs have sent to the item. except is the
	// job that asks, "" for a command.
	SentUploads(ctx context.Context, identifier, except string) ([]domain.SentUpload, error)
	// NoteSentUpload stores the journal of a command, in place of an earlier one for
	// the same item.
	NoteSentUpload(ctx context.Context, journal domain.UploadJournal) error
	// ForgetSentUpload drops it.
	ForgetSentUpload(ctx context.Context, identifier string) error
}

// ItemClaims lets the programs of this computer take turns with an item: the server and a
// command may be asked for the same video.
type ItemClaims interface {
	// Claim reserves an item for holder, the ID of a job or "" for a command. While
	// somebody else has it, claim is nil and by is that holder.
	Claim(identifier, holder string) (claim ItemClaim, by string, err error)
}

// ItemClaim is a reserved item.
type ItemClaim interface {
	// Sent is what was last sent there without being listed since; zero when nothing was.
	Sent() domain.SentItem
	SetSent(sent domain.SentItem) error
	Release()
}

// JobStateReader is implemented by a job store that can look up many links at once.
type JobStateReader interface {
	// JobStates returns the state of the latest job of each link that has one.
	JobStates(ctx context.Context, urls []string) (map[string]domain.JobState, error)
}

// CollectionChanger is implemented by a job store that can move jobs to another
// collection.
type CollectionChanger interface {
	// ChangeCollection gives every job that change applies to the new collection and
	// returns how many there were. Those that archive.org had refused for the old one run
	// again. Jobs that run, that are done or of which archive.org holds something stay as
	// they are.
	ChangeCollection(ctx context.Context, change domain.CollectionChange) (int, error)
}

// ErrChannelExists reports that a channel is already watched. Adding it again
// changes nothing.
var ErrChannelExists = errors.New("channel is already watched")

// States of a video in the observer's ledger. They share the Availability of a
// domain.ChannelObservation with yt-dlp's own values such as "public" or
// "subscriber_only", which mark a video the observer has dealt with.
const (
	// ObservationPending marks a discovered video without a decision. It stays
	// until the video has a job, is archived or turns out to be unavailable.
	ObservationPending = "pending"
	// ObservationUpcoming and ObservationLive mark a stream with a live job. The
	// job's own state says whether the recording is still to come, running, done
	// or lost.
	ObservationUpcoming = "upcoming"
	ObservationLive     = "live"
	// ObservationPostLive marks an ended stream whose video is not ready yet.
	ObservationPostLive = "post_live"
	// ObservationUnavailable marks a removed, private or blocked video.
	ObservationUnavailable = "unavailable"
	// ObservationUnselected marks a video outside the selected sections.
	ObservationUnselected = "unselected"
	// ObservationOlder marks a video that was already there when a section was
	// listed for the first time and older videos were not asked for.
	ObservationOlder = "older"
	// ObservationOverLimit marks a waiting video that the channel's daily byte
	// limit never lets through: it is larger than a whole day's limit, or its
	// size stays unknown.
	ObservationOverLimit = "over_limit"
)

// ChannelStore persists watched sources and their public feed observations.
// The user's commands own the policy (collection, options, owner, auto and
// paused); the observer owns the scan state (feed validators, check times and
// daily counters). Each side writes only its own columns, so that neither can
// undo a change of the other.
type ChannelStore interface {
	// UpsertChannel replaces a whole row, whoever owns its columns.
	UpsertChannel(ctx context.Context, channel domain.Channel) error
	// CreateChannel registers a source. It fails with ErrChannelExists and
	// changes nothing when the source is already watched.
	CreateChannel(ctx context.Context, channel domain.Channel) error
	// UpdateChannelPolicy replaces the policy and the next check time.
	UpdateChannelPolicy(ctx context.Context, channel domain.Channel) error
	// SetChannelPaused changes only the pause.
	SetChannelPaused(ctx context.Context, id string, paused bool) error
	// UpdateChannelScan replaces the scan state of the registration that channel
	// was read from; ErrChannelNotFound means it was removed. The next check time
	// is kept when it is no longer seen, the value the scan knew, because then a
	// command has changed the schedule.
	UpdateChannelScan(ctx context.Context, channel domain.Channel, seen time.Time) error
	GetChannel(ctx context.Context, id string) (domain.Channel, error)
	ListChannels(ctx context.Context, filter domain.ChannelFilter, page domain.ChannelPage) ([]domain.Channel, error)
	DeleteChannel(ctx context.Context, id string) error

	// UpsertObservation records one look at a video: UpdatedAt becomes the time
	// of the look even when nothing changed.
	UpsertObservation(ctx context.Context, observation domain.ChannelObservation) (changed bool, err error)
	// UpsertChannelObservation does the same for the registration that channel was
	// read from. ErrChannelNotFound means that it was removed, even when the
	// source was registered again since.
	UpsertChannelObservation(ctx context.Context, channel domain.Channel, observation domain.ChannelObservation) (changed bool, err error)
	GetObservation(ctx context.Context, channelID, videoID string) (domain.ChannelObservation, error)
	ListObservations(ctx context.Context, channelID string, page domain.ChannelPage) ([]domain.ChannelObservation, error)
	// AddPendingChannelItems stores every unknown item as pending, all or
	// nothing, so that a feed or listing can be forgotten afterwards. Known items
	// stay as they are, except that those in a reopen state become pending
	// again, and that a publication date is added to a video that has none.
	// settled counts the items that need nothing. Like all writes of a scan, it
	// fails with ErrChannelNotFound when channel is no longer registered.
	AddPendingChannelItems(ctx context.Context, channel domain.Channel, items []ChannelFeedItem, reopen ...string) (settled int, err error)
	// ListOpenObservations returns the videos that may need another look: all
	// without a final state, and the others when they were published, or first
	// seen as not public, after since.
	ListOpenObservations(ctx context.Context, channelID string, since time.Time) ([]domain.ChannelObservation, error)
	// CountObservations returns the number of videos per Availability.
	CountObservations(ctx context.Context, channelID string) (map[string]int, error)

	// ListChannelBackfillChecks returns when each section that was listed once
	// is due to be listed again.
	ListChannelBackfillChecks(ctx context.Context, channelID string) (map[string]time.Time, error)
	// SetChannelBackfillCheck records that a section was listed and stored.
	SetChannelBackfillCheck(ctx context.Context, channel domain.Channel, section string, next time.Time) error
}

// ChannelFeedItem is one public feed entry.
type ChannelFeedItem struct {
	ID          string
	URL         string
	Title       string
	PublishedAt time.Time
	UpdatedAt   time.Time
}

// ChannelFeedResult is one conditional feed response.
type ChannelFeedResult struct {
	// Title is what the channel calls itself.
	Title        string
	Items        []ChannelFeedItem
	ETag         string
	LastModified string
	NotModified  bool
}

// ChannelFeed fetches cheap, conditional public-feed updates for a channel.
type ChannelFeed interface {
	Fetch(
		ctx context.Context,
		channel domain.Channel,
		etag, lastModified string,
	) (ChannelFeedResult, error)
}

// LiveSegmentStore persists upload checkpoints for segmented live jobs. An
// uploaded segment proves that the job created its Internet Archive item or
// was allowed to fill it.
type LiveSegmentStore interface {
	// SaveLiveSegment records or updates a segment that is not uploaded yet.
	// An uploaded segment is left as it is, without an error, so callers look
	// at the stored one before they delete a file.
	SaveLiveSegment(ctx context.Context, segment domain.LiveSegment) error
	// GetLiveSegment returns one segment or domain.ErrLiveSegmentNotFound.
	GetLiveSegment(ctx context.Context, jobID string, sequence int) (domain.LiveSegment, error)
	// ListLiveSegments returns the segments of a job in stream order.
	ListLiveSegments(ctx context.Context, jobID string) ([]domain.LiveSegment, error)
	// MarkLiveSegmentUploaded records that the archive holds the segment.
	MarkLiveSegmentUploaded(ctx context.Context, jobID string, sequence int, uploadedAt time.Time) error
	// NextLiveSegmentSequence returns the lowest number that is not uploaded:
	// that of a waiting segment, or a new one when none waits. A recording
	// must not continue with it while segments wait.
	NextLiveSegmentSequence(ctx context.Context, jobID string) (int, error)
	// LiveJobProgressed gives the job a new series of attempts, because footage was
	// kept that may not be uploaded now.
	LiveJobProgressed(ctx context.Context, jobID string) error
}

// LiveRecordRequest describes one process resume for a live stream.
type LiveRecordRequest struct {
	JobID           string
	ID              string
	URL             string
	Info            domain.Info
	Dir             string
	Fetch           domain.FetchOptions
	SegmentDuration time.Duration
	ResumeSequence  int
	Chat            domain.ChatMode
	// Over reports that the stream ended while nobody recorded it: Record is only
	// called for what an earlier call left.
	Over bool
}

// LiveRecordResult describes the coverage achieved by one recording run.
type LiveRecordResult struct {
	CoverageKnown   bool
	LiveFromStart   bool
	FirstCapturedAt time.Time
	Ended           bool
	Files           []domain.File
}

// LiveRecorder records a stream and calls onSegment for each closed segment.
type LiveRecorder interface {
	// Record first delivers the complete segments that an earlier call left in
	// the request's directory, in stream order, and then records. A sequence
	// number that was delivered is never used again.
	//
	// onSegment may run in another goroutine, but never concurrently, and has
	// returned when Record returns. It may take as long as one segment lasts,
	// because it waits for the archive. When it returns nil it has removed the
	// segment's file or moved it away. When it fails, Record stops recording,
	// keeps the file, returns that error, and delivers the segment again in
	// the next call. StartedAt and EndedAt of a segment are the times of the
	// broadcast, not of the recording.
	//
	// Ended is true only when the stream is really over and every segment was
	// accepted. An interruption gives an error or Ended false. Ended is false
	// without an error when the site still reports the stream as live but has
	// served nothing new for half an hour; call Record again later. Files are
	// returned only when Ended is true. CoverageKnown is false once anything may
	// be missing or repeated.
	//
	// Record waits at most about 10 minutes for a scheduled stream that is due.
	// One that has not begun gives a *domain.StreamNotStartedError, whose
	// StartsAt can lie in the past, so the caller needs a minimum delay of its
	// own. Streams that can be rewound are recorded only after all segments of
	// earlier calls were taken; others are recorded at once while those are
	// handed over.
	//
	// When the site stops serving the stream, Record delivers every complete
	// segment and returns the site's error (domain.ErrUnavailable,
	// ErrMembersOnly or ErrAgeRestricted); a captured chat stays in the
	// request's directory as <ID>.live_chat.json.
	//
	// A call for a stream that is over may only be meant to deliver what an
	// earlier call left. Then ctx ends after the last of these files, so they
	// must all be delivered before anything new is recorded.
	Record(
		ctx context.Context,
		request LiveRecordRequest,
		onSegment func(context.Context, domain.LiveSegment) error,
	) (LiveRecordResult, error)
}

// ChatAvatarFetcher downloads one avatar URL already present in public chat
// data. It must not crawl profiles or follow to an unrelated host.
type ChatAvatarFetcher interface {
	Fetch(ctx context.Context, url string) (data []byte, contentType string, err error)
}

// BotCheckRecovery may replace a job's access options after a bot check, for
// example with one of the user's cookie sessions or another proxy. changed is
// false when no healthier access option is available yet.
type BotCheckRecovery interface {
	Prepare(ctx context.Context, job domain.Job) (options domain.JobOptions, changed bool, err error)
}

// Notifier reports job progress and final outcomes. Progress may set
// Job.MessageID so the dispatcher persists an editable message. Complete is
// called after the final state is persisted; changes it makes are not saved.
type Notifier interface {
	Progress(ctx context.Context, job *domain.Job) error
	Complete(ctx context.Context, job *domain.Job) error
}

// PauseNotifier tells a chat about all of its jobs at once that they wait
// because a site asked for a bot check, and that they go on.
type PauseNotifier interface {
	// QueuePaused tells the chat until when the site is paused. It is called
	// again when the same pause becomes longer.
	QueuePaused(ctx context.Context, pause domain.QueuePause) error
	// QueueResumed tells the chat that the site answers again.
	QueueResumed(ctx context.Context, pause domain.QueuePause) error
}

// SitePauseStore knows the pauses of all servers that share a queue, also after
// a restart.
type SitePauseStore interface {
	// SitePauses returns the pauses that have not ended, the next to end first.
	SitePauses(ctx context.Context) ([]domain.SitePause, error)
	// EndSitePause removes the pause of a site when its time is over. ended is
	// true for one caller only, which can then tell the users.
	EndSitePause(ctx context.Context, site string) (pause domain.SitePause, ended bool, err error)
}

// TelegramDocument is one uploaded text file attached to a bot update.
type TelegramDocument struct {
	ID   string
	Name string
	Size int64
}

// TelegramUpdate is the transport-neutral subset of a Telegram message or
// callback query used by the bot use case.
type TelegramUpdate struct {
	UserID            int64
	ChatID            int64
	LanguageCode      string
	MessageID         int
	Text              string
	Document          *TelegramDocument
	CallbackID        string
	CallbackData      string
	CallbackMessageID int64
}

// TelegramButton is one inline keyboard action.
type TelegramButton struct {
	Text         string
	CallbackData string
}

// TelegramMessage is the text and inline keyboard sent or edited in a chat.
type TelegramMessage struct {
	Text    string
	Buttons [][]TelegramButton
}

// TelegramClient is the small transport boundary used by the bot use case.
// The production adapter implements it with github.com/go-telegram/bot.
type TelegramClient interface {
	Send(ctx context.Context, chatID int64, message TelegramMessage) (messageID int64, err error)
	Edit(ctx context.Context, chatID, messageID int64, message TelegramMessage) error
	Answer(ctx context.Context, callbackID string) error
	Download(ctx context.Context, fileID string) ([]byte, error)
}
