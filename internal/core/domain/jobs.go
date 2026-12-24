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
	Collection         string              `json:"collection,omitempty"`
	Fetch              FetchOptions        `json:"fetch,omitempty"`
	Meta               map[string][]string `json:"meta,omitempty"`
	Chat               ChatMode            `json:"chat,omitempty"`
	Comments           CommentOptions      `json:"comments,omitzero"`
	FillIncomplete     bool                `json:"fill_incomplete,omitempty"`
	IncludeMembersOnly bool                `json:"include_members_only,omitempty"`
	DryRun             bool                `json:"dry_run,omitempty"`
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
	StartedAt    time.Time
	FinishedAt   time.Time
	// LiveFromStart reports whether a live recording includes its beginning.
	LiveFromStart bool
	// FirstCapturedAt is the first timestamp present in a live recording.
	FirstCapturedAt time.Time
	// Existing is set by JobStore.Enqueue when the link already had an
	// unfinished job, which was returned instead of a new one. Not persisted.
	Existing bool
	// Extras is what was archived next to the video. The dispatcher sets it for
	// Notifier.Complete. Not persisted.
	Extras ExtrasReport
}

// JobFilter selects jobs for List.
type JobFilter struct {
	States []JobState
	UserID int64
	ChatID int64
	Query  string
}

// JobPage requests one bounded page of jobs.
type JobPage struct {
	Limit  int
	Offset int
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
