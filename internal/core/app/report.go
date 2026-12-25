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
)

// Result is the outcome of one video.
type Result struct {
	URL        string
	Identifier string
	Title      string
	Status     Status
	// ItemURL is the archive.org page of the uploaded or existing item.
	ItemURL string
	// Metadata is the planned or uploaded item metadata.
	Metadata domain.Metadata
	// Err explains skipped, blocked and failed results.
	Err error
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
// item holds no media file (the user decides with FillIncomplete).
func (r *Result) skip(existing domain.ExistingItem) Result {
	r.Status = StatusSkipped
	r.Identifier = existing.Identifier
	r.ItemURL = existing.URL
	if r.ItemURL == "" {
		r.ItemURL = itemURL(existing.Identifier)
	}
	r.Err = domain.ErrAlreadyArchived
	if !existing.HasMedia {
		r.Status = StatusBlocked
		r.Err = domain.ErrIncompleteItem
	}
	return *r
}

// fail records err with the status its kind implies.
func (r *Result) fail(err error) Result {
	r.Err = err
	switch {
	case errors.Is(err, domain.ErrBotCheck), errors.Is(err, domain.ErrAgeRestricted),
		errors.Is(err, domain.ErrAccessUnverified), errors.Is(err, domain.ErrDataCap),
		errors.Is(err, domain.ErrItemOwnershipUnverified), errors.Is(err, domain.ErrIdentifierTaken),
		errors.Is(err, domain.ErrRemoteFileDiffers), errors.Is(err, domain.ErrArchiveAccess),
		errors.Is(err, domain.ErrArchiveRefused):
		r.Status = StatusBlocked
	case errors.Is(err, domain.ErrMembersOnly), errors.Is(err, ErrLiveNotFinished):
		r.Status = StatusSkipped
	default:
		r.Status = StatusFailed
	}
	return *r
}

// Report lists the outcome of every video of a run.
type Report struct {
	Results []Result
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
)

// Event reports progress of one video.
type Event struct {
	Kind       EventKind
	URL        string
	Identifier string
	Title      string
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
