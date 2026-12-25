package domain

import "time"

// ChatMode controls how much of a stream's chat is archived, live or as a replay.
type ChatMode string

// Supported live-chat modes.
const (
	ChatOff                ChatMode = "off"
	ChatMessages           ChatMode = "messages"
	ChatMessagesAndAvatars ChatMode = "messages+avatars"
)

// ChannelOptions is the immutable observer policy snapshotted with each
// channel registration.
type ChannelOptions struct {
	// Name is what the channel calls itself. It is only shown to the user, and
	// is no setting: the server finds it out and keeps it up to date.
	Name       string        `json:"name,omitempty"`
	Sections   []string      `json:"sections,omitempty"`
	Interval   time.Duration `json:"interval,omitempty"`
	Cron       string        `json:"cron,omitempty"`
	QuietStart string        `json:"quiet_start,omitempty"`
	QuietEnd   string        `json:"quiet_end,omitempty"`
	Delay      time.Duration `json:"delay,omitempty"`
	// DailyVideos and DailyBytes are per-channel daily safety limits. Zero
	// means no limit.
	DailyVideos int   `json:"daily_videos,omitempty"`
	DailyBytes  int64 `json:"daily_bytes,omitempty"`
	Backfill    bool  `json:"backfill,omitempty"`
	// Chat and Comments override the server's settings; fields that are not set
	// follow them.
	Chat     ChatMode       `json:"chat,omitempty"`
	Comments CommentOptions `json:"comments,omitzero"`
}

// Channel is one watched channel or other-site source. ID is its permanent
// canonical channel identifier, URL is the canonical source and Collection
// is always explicit.
type Channel struct {
	ID         string
	URL        string
	Collection string
	Options    ChannelOptions
	Auto       bool
	Paused     bool
	UserID     int64
	ChatID     int64

	FeedETag         string
	FeedLastModified string
	NextCheck        time.Time
	LastChecked      time.Time
	DailyDate        string
	DailyVideoCount  int
	DailyByteCount   int64
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// ChannelObservation is the last publicly observed state of one video behind
// a channel. It drives restart-safe feed deduplication and availability-change
// detection without downloading profile pages.
type ChannelObservation struct {
	ChannelID    string
	VideoID      string
	URL          string
	Title        string
	Availability string
	PublishedAt  time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
	// Job is the state of the latest job for the video. Only ChannelDesk.Videos sets it.
	Job JobState
}

// ChannelFilter selects registered channels.
type ChannelFilter struct {
	AutoOnly      bool
	ExcludePaused bool
	UserID        int64
	Query         string
}

// ChannelPage requests one bounded registry or observation page.
type ChannelPage struct {
	Limit  int
	Offset int
}
