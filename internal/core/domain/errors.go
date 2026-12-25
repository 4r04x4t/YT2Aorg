package domain

import (
	"errors"
	"fmt"
	"time"
)

// StreamNotStartedError reports a scheduled stream that has not begun. The job
// should run again at StartsAt, which is zero when the site does not tell.
type StreamNotStartedError struct{ StartsAt time.Time }

// Error implements error.
func (e *StreamNotStartedError) Error() string {
	if e.StartsAt.IsZero() {
		return "stream has not started"
	}
	return fmt.Sprintf("stream has not started; scheduled for %s", e.StartsAt.UTC().Format(time.RFC3339))
}

// Sentinel errors that classify why a video could not be archived. Adapters
// wrap them with %w so callers can test with errors.Is and decide what to do
// (skip, wait for a cookie session, retry later, ask the user).
var (
	// ErrAlreadyArchived reports that the Internet Archive already holds the video.
	ErrAlreadyArchived = errors.New("already archived")
	// ErrBotCheck reports a "confirm you're not a bot" block or a rate limit.
	ErrBotCheck = errors.New("blocked by bot check")
	// ErrAgeRestricted reports a video that needs an age-verified session.
	ErrAgeRestricted = errors.New("age-restricted content needs an age-verified session")
	// ErrMembersOnly reports content that needs a membership or subscription.
	ErrMembersOnly = errors.New("members-only content")
	// ErrAccessUnverified reports content whose access conditions cannot be established.
	ErrAccessUnverified = errors.New("content access policy cannot be verified")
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
	// ErrItemOwnershipUnverified stops a run in front of an item that carries
	// the identifier of an earlier attempt: the identifier alone does not prove
	// that the item is a leftover of that attempt and not someone else's. The
	// job is blocked until its owner has looked at the item and retries the job
	// by hand; that retry forgets the identifier, so the next run takes the item
	// for what the archive says it is.
	ErrItemOwnershipUnverified = errors.New("existing item ownership cannot be verified; inspect before retrying")
	// ErrRemoteFileDiffers reports an archived file whose name matches a local
	// file but whose content does not, so writing it would destroy data.
	ErrRemoteFileDiffers = errors.New("archived file has different content")
	// ErrIdentifierTaken reports an archive item that has the video's identifier
	// but comes from a different source, so this video is not archived yet and
	// must not be uploaded into that item.
	ErrIdentifierTaken = errors.New("archive.org item belongs to a different video")
	// ErrNothingUploaded reports an upload that the Internet Archive turned down
	// before it stored anything, so the upload created no item. Without it, a
	// failed upload may have left files behind.
	ErrNothingUploaded = errors.New("nothing was uploaded")
	// ErrArchiveBusy reports that the Internet Archive kept answering that it
	// is too busy to take an upload (IA-S3's "503 SlowDown") for as long as the
	// upload was prepared to wait. Nothing is wrong with the video or the
	// account: the same upload works once the archive has room again.
	ErrArchiveBusy = errors.New("the internet archive is too busy to accept uploads")
	// ErrArchiveRefused reports an upload that the Internet Archive kept turning
	// down although it has room for others. Sending the video again, and
	// downloading it again for that, has not helped, so a person has to look.
	ErrArchiveRefused = errors.New("the internet archive refuses this upload")
	// ErrArchiveSpam is the ErrArchiveRefused of the archive's spam check. Only
	// the archive's staff can lift it; every further try may make it worse.
	ErrArchiveSpam = fmt.Errorf("%w: it takes the upload for spam", ErrArchiveRefused)
	// ErrArchiveAccess reports that the Internet Archive refused the account or
	// the target collection. It is permanent: retrying, and downloading again,
	// cannot help until the user changes something.
	ErrArchiveAccess = errors.New("internet archive refused access")
	// ErrArchiveKeys is the ErrArchiveAccess for rejected access keys. It
	// concerns every upload, not one item or collection.
	ErrArchiveKeys = fmt.Errorf("%w: the access keys were rejected", ErrArchiveAccess)
	// ErrSectionMissing reports a channel section (such as Shorts) that the
	// channel does not have. It means an empty listing, not a failure.
	ErrSectionMissing = errors.New("channel has no such section")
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
	// ErrObservationNotFound reports a video not previously observed for a
	// registered channel.
	ErrObservationNotFound = errors.New("channel observation not found")
	// ErrLiveSegmentNotFound reports an unknown live fragment sequence.
	ErrLiveSegmentNotFound = errors.New("live segment not found")
)
