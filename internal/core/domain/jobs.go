package domain

import "time"

// JobKind selects the archiving pipeline for a durable job.
type JobKind string

// Job kinds.
const (
	JobVideo JobKind = "video"
	JobLive  JobKind = "live"
)

// JobState is the persisted state of one queued video.
type JobState string

// Job states.
const (
	JobQueued      JobState = "queued"
	JobLeased      JobState = "leased"
	JobDownloading JobState = "downloading"
	JobUploading   JobState = "uploading"
	JobVerifying   JobState = "verifying"
	JobDone        JobState = "done"
	JobFailed      JobState = "failed"
	JobSkipped     JobState = "skipped"
	JobBlocked     JobState = "blocked"
	JobCancelled   JobState = "cancelled"
)

// JobOptions is the durable archiving-options snapshot captured at enqueue
// time. Machine-local proxy and cookie settings are injected at runtime instead.
type JobOptions struct {
	// Title is the video's title as the preview, the channel or the first look
	// at the video told it. It is only shown to the user.
	Title          string              `json:"title,omitempty"`
	Collection     string              `json:"collection,omitempty"`
	Fetch          FetchOptions        `json:"fetch,omitempty"`
	Meta           map[string][]string `json:"meta,omitempty"`
	Chat           ChatMode            `json:"chat,omitempty"`
	Comments       CommentOptions      `json:"comments,omitzero"`
	FillIncomplete bool                `json:"fill_incomplete,omitempty"`
	DryRun         bool                `json:"dry_run,omitempty"`
	// Source is the ID of the watched channel that led to the video.
	Source string `json:"channel_id,omitempty"`
	// Session is the ID of the login session that the last attempt used, and
	// BotChecked says that a bot check was already answered with a session.
	Session    string `json:"session,omitempty"`
	BotChecked bool   `json:"bot_checked,omitempty"`
	// SeenAudience and SeenAge are the strictest that the site has said about who
	// may see the video, in yt-dlp's words. The refusal of an earlier attempt can
	// be the only sign that the video is not for everybody.
	SeenAudience string `json:"seen_audience,omitempty"`
	SeenAge      int    `json:"seen_age,omitempty"`
	// Place is the time that decides when a job for a video that its site deletes has
	// its turn: the beginning of the stream, so that the oldest comes first, also after
	// a pause or a failure. It is zero for the others, which are taken in the order in
	// which they became due. The job store sets it.
	Place time.Time `json:"place,omitzero"`
	// Upload is the job's evidence of the item it creates. An empty one means that
	// the job has sent nothing yet. It is nil for a live job, and for one that an
	// older version began, about which nobody knows that.
	Upload *UploadJournal `json:"upload,omitempty"`
	// OwnItem is the identifier of an existing item that the user declared their
	// own, so that this job may complete it; "" when there is none.
	OwnItem string `json:"own_item,omitempty"`
	// Unfinished is the item that the job had begun when archive.org refused
	// its upload, noted at a retry of a job without a record of that upload.
	// While it holds a video and no info.json, it is not taken for archived.
	Unfinished string `json:"unfinished,omitempty"`
	// Resend is when the user last asked to send again what archive.org had
	// accepted and never listed. A live job sends nothing that was accepted
	// later. A video job notes it in Upload as well, and looks here for what others
	// have sent to its item.
	Resend time.Time `json:"resend,omitzero"`
	// DownSince is when archive.org stopped to answer look-ups for this job. It is zero
	// after any other answer and after a retry.
	DownSince time.Time `json:"down_since,omitzero"`
	// ArchiveBusyUntil is when the upload under way asks the overloaded archive.org
	// again. It counts only while the job runs and the time is not over.
	ArchiveBusyUntil time.Time `json:"archive_busy_until,omitzero"`
}

// Durable returns a job snapshot without machine-local credentials.
func (o JobOptions) Durable() JobOptions {
	o.Fetch = o.Fetch.Durable()
	return o
}

// Job is one persistent unit of archiving work.
type Job struct {
	ID           string
	URL          string
	Kind         JobKind
	Options      JobOptions
	State        JobState
	Attempts     int
	NotBefore    time.Time
	LeaseOwner   string
	LeaseExpires time.Time
	Identifier   string
	ItemURL      string
	ErrorKind    string
	ErrorMessage string
	UserID       int64
	ChatID       int64
	MessageID    int64
	CreatedAt    time.Time
	UpdatedAt    time.Time
	// StartedAt is when the job first ran or, for a job that waits for a
	// stream, when that wait began.
	StartedAt  time.Time
	FinishedAt time.Time
	// LiveFromStart reports whether a live recording includes its beginning.
	LiveFromStart bool
	// FirstCapturedAt is the first timestamp present in a live recording.
	FirstCapturedAt time.Time
	// Existing is set by JobStore.Enqueue when the link already had an
	// unfinished job, which was returned instead of a new one. Not persisted.
	Existing bool
	// AwaitsEnd is set by the submitter for a video that is still being
	// streamed: the job archives all of it after the end. Not persisted.
	AwaitsEnd bool
	// Extras is what was archived next to the video of a job that is done. ExtrasNoted
	// is false for the others, and for those that an older version finished: it did not
	// note the extras. The job store keeps both with the options.
	Extras      ExtrasReport
	ExtrasNoted bool
}

// JobFilter selects jobs for List.
type JobFilter struct {
	States []JobState
	UserID int64
	ChatID int64
	Query  string
	// LastEnded puts the jobs that ended last first, instead of those that were
	// added last.
	LastEnded bool
}

// JobPage requests one bounded page of jobs.
type JobPage struct {
	Limit  int
	Offset int
	// NextFirst sorts the jobs by what happens next: the running ones, the waiting
	// ones in the order in which they will run, those that need the user, and then
	// those that have ended. Without it the newest job comes first.
	NextFirst bool
}

// JobStats summarizes jobs by persisted state.
type JobStats struct {
	Total   int64
	ByState map[JobState]int64
}

// LiveSegment is one closed, stream-copied live fragment.
type LiveSegment struct {
	JobID      string
	Sequence   int
	Name       string
	Path       string
	Size       int64
	StartedAt  time.Time
	EndedAt    time.Time
	CreatedAt  time.Time
	UploadedAt time.Time
	// CoverageKnown indicates whether LiveFromStart is established.
	CoverageKnown bool
	// LiveFromStart and CapturedAt describe verified recorder coverage.
	LiveFromStart bool
	CapturedAt    time.Time
}

// CollectionChange selects jobs that get another collection.
type CollectionChange struct {
	From, To string
	// Source, when it is not empty, is the watched channel that led to the videos, and
	// Job the only job to change.
	Source, Job string
}
