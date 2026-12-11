package domain

import (
	"errors"
	"time"
)

// Sentinel errors that classify why a video could not be archived. Adapters
// wrap them with %w so callers can test with errors.Is and decide what to do
// (skip, wait for a cookie session, retry later, ask the user).
var (
	// ErrAlreadyArchived reports that the Internet Archive already holds the video.
	ErrAlreadyArchived = errors.New("already archived")
	// ErrBotCheck reports a "confirm you're not a bot" block or a rate limit.
	ErrBotCheck = errors.New("blocked by bot check")
	// ErrAccessTimeout reports a network timeout while fetching source content.
	ErrAccessTimeout = errors.New("source network timeout")
	// ErrAgeRestricted reports a video that needs an age-verified session.
	ErrAgeRestricted = errors.New("age-restricted content needs an age-verified session")
	// ErrMembersOnly reports content that needs a membership or subscription.
	ErrMembersOnly = errors.New("members-only content")
	// ErrNotPublic reports content marked private or unavailable at capture.
	ErrNotPublic = errors.New("content is not publicly available")
	// ErrUnavailable reports a removed, private or geo-blocked video.
	ErrUnavailable = errors.New("video unavailable")
	// ErrNeedsSpace reports that the video does not fit the free disk space.
	ErrNeedsSpace = errors.New("not enough free disk space")
	// ErrIncompleteDownload reports leftover partial files after a download.
	ErrIncompleteDownload = errors.New("download incomplete")
	// ErrDataCap reports that the configured data cap for the period is used up.
	ErrDataCap = errors.New("data cap reached")
	// ErrIncompleteItem reports an existing item that holds no video or audio
	// file, for example after an interrupted upload.
	ErrIncompleteItem = errors.New("item exists but has no media file")
	// ErrInvalidInfo reports yt-dlp metadata that lacks required fields.
	ErrInvalidInfo = errors.New("invalid video metadata")
	// ErrUnsupportedURL reports a link that cannot be resolved.
	ErrUnsupportedURL = errors.New("unsupported URL")
	// ErrLinkNotAllowed reports a generic site restricted to administrators.
	ErrLinkNotAllowed = errors.New("link requires administrator access")
	// ErrUnsafeLink reports a URL that resolves to a non-public network target.
	ErrUnsafeLink = errors.New("link target is unsafe")
	// ErrJobNotFound reports an unknown persisted job ID.
	ErrJobNotFound = errors.New("job not found")
	// ErrJobAlreadyQueued reports that a newer unfinished job owns this URL.
	ErrJobAlreadyQueued = errors.New("job URL is already queued")
	// ErrJobLeaseLost reports a heartbeat or update by a stale or cancelled
	// worker lease.
	ErrJobLeaseLost = errors.New("job lease lost")
	// ErrChannelNotFound reports an unknown observed channel.
	ErrChannelNotFound = errors.New("channel not found")
	// ErrChannelExists reports a duplicate channel registration.
	ErrChannelExists = errors.New("channel already registered")
	// ErrChannelChanged reports a concurrent policy change or replacement.
	ErrChannelChanged = errors.New("channel changed; reload and retry")
	// ErrObservationNotFound reports a video not previously observed for a
	// registered channel.
	ErrObservationNotFound = errors.New("channel observation not found")
	// ErrLiveSegmentNotFound reports an unknown live fragment sequence.
	ErrLiveSegmentNotFound = errors.New("live segment not found")
	// ErrAccessNotFound hides whether a proxy or session belongs to another user.
	ErrAccessNotFound = errors.New("access record not found")
	// ErrPinnedProxyUnavailable prevents a cookie session from changing IPs implicitly.
	ErrPinnedProxyUnavailable = errors.New("the session's pinned proxy is unavailable")
)

// AccessFailure records which non-secret access record IDs were involved in a
// failed attempt, allowing a retried job to prefer alternatives after restart.
type AccessFailure struct {
	Cause     error
	SessionID string
	ProxyID   string
}

func (e *AccessFailure) Error() string { return e.Cause.Error() }

func (e *AccessFailure) Unwrap() error { return e.Cause }

// AccessCooldown identifies when an otherwise eligible access record can be retried.
type AccessCooldown struct {
	Cause error
	Until time.Time
}

func (e *AccessCooldown) Error() string { return e.Cause.Error() }

func (e *AccessCooldown) Unwrap() error { return e.Cause }
