package app

import (
	"errors"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Status is the outcome of one video.
type Status string

// Video outcomes.
const (
	// StatusDone means the video was uploaded and verified.
	StatusDone Status = "done"
	// StatusPlanned means a dry run would upload the video.
	StatusPlanned Status = "planned"
	// StatusSkipped means the video was not archived on purpose.
	StatusSkipped Status = "skipped"
	// StatusBlocked means the video needs a session, a later retry or a
	// decision by the user; repeating the attempt at once cannot help.
	StatusBlocked Status = "blocked"
	// StatusFailed means archiving failed.
	StatusFailed Status = "failed"
	// StatusUnfinished means that the plan of a queue found an upload which was
	// cut off and which the queue can finish.
	StatusUnfinished Status = "unfinished"
)

// Result is the outcome of one video.
type Result struct {
	URL        string
	Identifier string
	Title      string
	Status     Status
	// StartedAt is when the stream began that the video is a copy of, or zero when
	// the list of the videos does not tell.
	StartedAt time.Time
	// ItemURL is the archive.org page of the uploaded or existing item.
	ItemURL string
	// Collections are those of an item that existed before, also of one that this job began
	// and finished now. It keeps them, whatever Options.Collection says.
	Collections []string
	// Metadata is the planned or uploaded item metadata.
	Metadata domain.Metadata
	// Duration and Size describe a planned video. Zero means that the site does
	// not tell. The size is an estimate in bytes. Listed says that nobody looked at
	// the page of the video, so that only its listing has told the length.
	Duration time.Duration
	Size     int64
	Listed   bool
	// Err explains skipped, blocked and failed results.
	Err error
	// Upload says how far the upload of a video got that was interrupted. It is
	// nil for a queued job, which keeps a journal instead.
	Upload *UploadProgress
	// Plan says what is archived next to the video, and Extras what was.
	Plan   ExtrasPlan
	Extras domain.ExtrasReport
	// Warnings says what is missing although the video is archived. Each is an
	// *ExtraWarning.
	Warnings []error
	// MadeProgress reports durable work in this run, such as an uploaded live
	// segment, although the video is not finished. Such a run is not a failed
	// attempt.
	MadeProgress bool
}

// skip marks the result as already archived, or as blocked when the existing
// item holds no media file (the user decides with FillIncomplete) or only a part of
// the video.
func (r *Result) skip(existing domain.ExistingItem) Result {
	r.Status = StatusSkipped
	r.Identifier = existing.Identifier
	r.ItemURL = existing.URL
	if r.ItemURL == "" {
		r.ItemURL = itemURL(existing.Identifier)
	}
	r.Collections = existing.Collections
	r.Err = domain.ErrAlreadyArchived
	switch {
	case !existing.HasMedia:
		r.Status = StatusBlocked
		r.Err = domain.ErrIncompleteItem
	case partOfRecording(existing):
		r.Status = StatusBlocked
		r.Err = domain.ErrPartialItem
	}
	return *r
}

// fail records err with the status its kind implies.
func (r *Result) fail(err error) Result {
	r.Err = err
	if status, ok := accessStatus(err); ok {
		r.Status = status
		return *r
	}
	if errors.As(err, new(*ItemBusyError)) {
		r.Status = StatusSkipped // it is archived without this run
		return *r
	}
	switch {
	case errors.As(err, new(*SentEarlierError)),
		errors.Is(err, domain.ErrBotCheck), errors.Is(err, domain.ErrAgeRestricted),
		errors.Is(err, domain.ErrAccessUnverified), errors.Is(err, domain.ErrDataCap),
		errors.Is(err, domain.ErrItemOwnershipUnverified), errors.Is(err, domain.ErrIdentifierTaken),
		errors.Is(err, domain.ErrItemUncertain),
		errors.Is(err, domain.ErrRemoteFileDiffers), errors.Is(err, domain.ErrArchiveAccess),
		errors.Is(err, domain.ErrArchiveRefused), errors.Is(err, domain.ErrUploadsHeld),
		errors.Is(err, domain.ErrUploadUnlisted),
		errors.Is(err, domain.ErrRouteNotAllowed), errors.Is(err, domain.ErrRoutesForbidden),
		errors.Is(err, domain.ErrPrivateLink), errors.Is(err, domain.ErrOtherStreams),
		errors.Is(err, domain.ErrSideFilesMissing):
		r.Status = StatusBlocked
	case errors.Is(err, domain.ErrMembersOnly), errors.Is(err, ErrLiveNotFinished),
		errors.Is(err, domain.ErrNotLive), errors.Is(err, ErrLiveHandedOver):
		r.Status = StatusSkipped
	default:
		r.Status = StatusFailed
	}
	return *r
}

// Report lists the outcome of every video of a run.
type Report struct {
	Results []Result
	// FromListing is how many planned videos of a dry run were not looked at: what is
	// known about them comes from the listing of their channel.
	FromListing int
	// Lists counts the links that lead to several videos, such as a channel or
	// a playlist.
	Lists int
	// Taken counts the videos that a limit counts: those that the archive does not
	// have.
	Taken int
	// Unseen counts what a limited run did not look at.
	Unseen Unseen
}

// Count returns how many results have status s.
func (r Report) Count(s Status) int {
	n := 0
	for _, res := range r.Results {
		if res.Status == s {
			n++
		}
	}
	return n
}

// HasFailures reports whether any video failed or is blocked.
func (r Report) HasFailures() bool {
	return r.Count(StatusFailed)+r.Count(StatusBlocked) > 0
}

// EventKind names a step of the pipeline.
type EventKind string

// Pipeline steps reported through Archiver.OnEvent.
const (
	EventChecking    EventKind = "checking"
	EventDownloading EventKind = "downloading"
	// EventExtras begins the fetching of comments and the chat replay.
	EventExtras    EventKind = "extras"
	EventUploading EventKind = "uploading"
	EventVerifying EventKind = "verifying"
	EventDone      EventKind = "done"
	// EventListing begins the listing of a link, which takes minutes for a large
	// channel. EventFound tells that it holds Total videos, and EventSearching that
	// archive.org is searched for so many.
	EventListing   EventKind = "listing"
	EventFound     EventKind = "found"
	EventSearching EventKind = "searching"
	// EventArchived reports, before the first video of a long run, that Count of
	// its Total videos are on archive.org already.
	EventArchived EventKind = "archived"
	// EventPausing begins the pause between two videos, which lasts for Wait.
	EventPausing EventKind = "pausing"
	// EventArchiveBusy tells that the upload under way waits, because archive.org is
	// overloaded, and asks again after Wait.
	EventArchiveBusy EventKind = "archive_busy"
	// EventWarning reports something that is left out although archiving goes
	// on, such as a subtitle that could not be fetched. Only Detail is set.
	EventWarning EventKind = "warning"
	// EventRemoved reports files of an earlier run that was killed, which were
	// deleted, and EventLeftover files that may be such but stay, because nobody
	// can tell. Detail names them.
	EventRemoved  EventKind = "removed"
	EventLeftover EventKind = "leftover"
)

// Event reports progress of one video.
type Event struct {
	Kind       EventKind
	URL        string
	Identifier string
	Title      string
	Detail     string
	// Count and Total are numbers of videos, see EventFound and EventArchived.
	Count, Total int
	// Position is the number of the video in a run of several, and Of their number.
	Position, Of int
	// Wait belongs to EventPausing and EventArchiveBusy.
	Wait time.Duration
	// LiveFromStart and FirstCapturedAt describe live coverage. They are
	// meaningful when a recorder reports EventDone.
	LiveFromStart   bool
	LiveCoverageSet bool
	FirstCapturedAt time.Time
}

// ResultFor returns the result for a link that failed as a whole (for
// example it could not be resolved), classified like a single video.
func ResultFor(url string, err error) Result {
	r := Result{URL: url}
	return r.fail(err)
}
