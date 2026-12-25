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
	// ErrRateLimited is the ErrBotCheck of a site that wants fewer requests and
	// did not ask for a confirmation. The site is left alone in the same way.
	ErrRateLimited = refinedError{text: "the site takes no more requests for now", is: ErrBotCheck}
	// ErrToolMissing reports a program that YT2Aorg needs, such as yt-dlp, and that
	// is not on this computer any more.
	ErrToolMissing = errors.New("a program that YT2Aorg needs is missing")
	// ErrAgeRestricted reports a video that the site shows only to signed-in
	// users, in most cases because of its age limit.
	ErrAgeRestricted = errors.New("age-restricted or login-only content needs the cookies of a signed-in account")
	// ErrMembersOnly reports content that needs a membership or subscription.
	ErrMembersOnly = errors.New("members-only content")
	// ErrAccessUnverified reports a video that is private, whose access the
	// program does not understand, or that is not the expected one any more.
	ErrAccessUnverified = errors.New("the video is not open to everyone, or it is not the expected one")
	// ErrUnavailable reports a removed, private or geo-blocked video.
	ErrUnavailable = errors.New("video unavailable")
	// ErrUploadLost reports a video that archive.org had accepted and does not hold, and
	// that its site does not have any more either.
	ErrUploadLost = errors.New("archive.org had accepted this video, but it is not there")
	// ErrSiteUnreachable reports that the site of a video did not answer or could not be
	// found, which says nothing about the video.
	ErrSiteUnreachable = errors.New("the site cannot be reached")
	// ErrSideFilesMissing reports an item that an old job had begun and that holds the
	// video with its info.json, but not the smaller files next to it. No record tells
	// whether the job sent them, so its owner decides.
	ErrSideFilesMissing = errors.New("the item holds the video, but smaller files are missing")
	// ErrPartialItem reports an existing item that holds only a part of the video, such
	// as the first hour of a recording or one of two separate streams.
	ErrPartialItem = errors.New("existing item holds only a part of the video")
	// ErrLoginUnused reports an answer to a request that was made without the login it
	// was given, because the program never uses one for such content. It says nothing
	// about the login.
	ErrLoginUnused = errors.New("not requested with the login")
	// ErrNotLive reports a channel without a running stream, or a stream that is
	// over and of which the site keeps no video.
	ErrNotLive = errors.New("the stream is not running")
	// ErrNeedsSpace reports that the video does not fit the free disk space.
	ErrNeedsSpace = errors.New("not enough free disk space")
	// ErrDiskFull is an ErrNeedsSpace that every video meets: not even the reserve is
	// free.
	ErrDiskFull = fmt.Errorf("%w, not even the reserve", ErrNeedsSpace)
	// ErrIncompleteDownload reports leftover partial files after a download.
	ErrIncompleteDownload = errors.New("download incomplete")
	// ErrDataCap reports that the configured data cap for the period is used up.
	ErrDataCap = errors.New("data cap reached")
	// ErrIncompleteItem reports an existing item that holds no video or audio
	// file, for example after an interrupted upload.
	ErrIncompleteItem = errors.New("item exists but has no media file")
	// ErrItemOwnershipUnverified stops a run in front of an item that exists
	// already, when nothing proves that this job created it: the identifier alone
	// does not. The job is blocked until its owner has looked at the item. They
	// declare the item their own, or retry the job by hand; that retry forgets
	// the identifier, so the next run takes the item for what the archive says
	// it is.
	ErrItemOwnershipUnverified = errors.New("the item exists already and there is no proof that this job created it")
	// ErrRemoteFileDiffers reports an archived file whose name matches a local
	// file but whose content does not, so writing it would destroy data.
	ErrRemoteFileDiffers = errors.New("archived file has different content")
	// ErrOtherStreams reports an unfinished item with a separate video or audio
	// stream that the site no longer delivers. The new streams beside it would
	// leave the item with one stream too many.
	ErrOtherStreams = errors.New("the unfinished item holds a stream that the site no longer delivers")
	// ErrIdentifierTaken reports an archive item that has the video's identifier
	// but comes from a different source, so this video is not archived yet and
	// must not be uploaded into that item.
	ErrIdentifierTaken = errors.New("archive.org item belongs to a different video")
	// ErrItemUncertain reports an archive item with the public address of the
	// video's page, although a part of the link that may name the video is private
	// and not published. The item may hold this video or another one; only the
	// user can tell.
	ErrItemUncertain = errors.New("archive.org has an item with the same public address, which may hold this video or another one")
	// ErrNothingUploaded reports an upload that the Internet Archive turned down
	// before it stored anything, so the upload created no item. Without it, a
	// failed upload may have left files behind.
	ErrNothingUploaded = errors.New("nothing was uploaded")
	// ErrArchiveBusy reports that the Internet Archive was overloaded for as
	// long as the upload was prepared to wait. Nothing is wrong with the video or the
	// account: the same upload works once the archive has room again.
	ErrArchiveBusy = errors.New("the internet archive is too busy to accept uploads")
	// ErrLookupBusy is ErrArchiveBusy for a look-up, which gives up after a few
	// tries: trying again soon is worth it, unlike after an upload's long wait.
	ErrLookupBusy = fmt.Errorf("look-up turned down: %w", ErrArchiveBusy)
	// ErrArchiveDown reports that the Internet Archive answered look-ups with a bare 503
	// until the client gave up: its service was not available. That says nothing about
	// the video, and unlike ErrLookupBusy nothing about the number of requests.
	ErrArchiveDown = errors.New("the internet archive does not answer look-ups")
	// ErrArchiveRefused reports an upload that the Internet Archive kept turning
	// down although it has room for others. Sending the video again, and
	// downloading it again for that, has not helped, so a person has to look.
	ErrArchiveRefused = errors.New("the internet archive refuses this upload")
	// ErrArchiveSpam is the ErrArchiveRefused of the archive's spam check. Only
	// the archive's staff can lift it; every further try may make it worse.
	ErrArchiveSpam = fmt.Errorf("%w: it takes the upload for spam", ErrArchiveRefused)
	// ErrUploadsHeld reports that nothing may be sent to the Internet Archive now: its
	// spam check has refused an upload, and the owner has not decided about it yet. See
	// UploadHold.
	ErrUploadsHeld = errors.New("nothing is sent to archive.org until you decide about an upload that it refused")
	// ErrUploadUnlisted reports a file that the Internet Archive accepted and
	// still does not list although it had long enough. It may arrive yet, so
	// only the owner may have it sent again.
	ErrUploadUnlisted = errors.New("the internet archive accepted a file and does not list it")
	// ErrUploadUnanswered reports a file of which the Internet Archive got every byte
	// while its answer was lost. It may have the file, so it is not sent again before
	// the item was looked at.
	ErrUploadUnanswered = errors.New("the internet archive got a whole file, and its answer was lost")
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
	// ErrCookiesFile reports that the configured cookies file is missing or not
	// usable. It concerns every video until the user repairs the file.
	ErrCookiesFile = errors.New("cookies file cannot be used")
	// ErrInvalidInfo reports yt-dlp metadata that lacks required fields.
	ErrInvalidInfo = errors.New("invalid video metadata")
	// ErrUnsupportedURL reports a link that cannot be resolved.
	ErrUnsupportedURL = errors.New("unsupported URL")
	// ErrPrivateLink is the ErrUnsupportedURL for a direct media link whose
	// signature, token or address would become the public name of the item. It is
	// permanent for this link.
	ErrPrivateLink = fmt.Errorf("%w: a direct link to a media file whose name would publish a signature, token or address;"+
		" use the address of the page that shows the video", ErrUnsupportedURL)
	// ErrLinkNotAllowed reports a generic site restricted to administrators.
	ErrLinkNotAllowed = errors.New("link requires administrator access")
	// ErrUnsafeLink reports a URL that resolves to a non-public network target.
	ErrUnsafeLink = errors.New("link target is unsafe")
	// ErrJobNotFound reports an unknown persisted job ID.
	ErrJobNotFound = errors.New("job not found")
	// ErrNoOwnershipQuestion reports a job that did not stop because the owner of
	// an existing item is unknown, so there is nothing for the user to confirm.
	ErrNoOwnershipQuestion = errors.New("job is not blocked by an item whose owner is unknown")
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

// refinedError tells more exactly what the error is means, in words of its own.
type refinedError struct {
	text string
	is   error
}

func (e refinedError) Error() string { return e.text }

func (e refinedError) Unwrap() error { return e.is }
