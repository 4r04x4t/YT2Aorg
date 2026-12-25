package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// ArchiveBusyKind is the error kind of a job that waits because the
	// Internet Archive takes no uploads for now. Such a job runs again by
	// itself.
	ArchiveBusyKind = "archive_busy"
	// ArchiveBusyPartialKind is the kind of such a job when the archive became
	// busy after the upload had begun, so a part of the item may be there. The
	// job looks again by itself, but it may not go on into that item: without
	// proof that the job created it (see domain.ErrItemOwnershipUnverified) the
	// next run stops, and the owner has to look at it.
	ArchiveBusyPartialKind = "archive_busy_partial"
	// ArchiveDownKind is the kind of a job that waits because archive.org does not
	// answer look-ups. It goes on by itself, but not for ever: see archiveDownPatience.
	ArchiveDownKind = "archive_down"
	// ArchiveSpamKind is the kind of a job that is blocked because the
	// archive's spam check refused its upload. Only a person can go on: the
	// stored error text is what the archive wants to be sent.
	ArchiveSpamKind = "archive_spam"
	// UploadsHeldKind is the kind of a job that has everything it needs on the disk and
	// waits until the owner has decided about another upload that the spam check refused.
	// The job store knows the name: it starts such a stream only after the hold.
	UploadsHeldKind = "uploads_held"
	// HeldNoRoomKind is the kind of a stream that cannot be recorded, because the
	// recordings that wait for the end of a hold have used up the room.
	HeldNoRoomKind = "held_no_room"
	// ArchiveRefusedKind is the kind of a job that is blocked because the
	// archive kept refusing its upload although it had room for others. The
	// job does not try again by itself, because every try downloads the video
	// again.
	ArchiveRefusedKind = "archive_refused"
	// UploadUnlistedKind is the kind of a job that is blocked because the
	// archive accepted a file and still does not list it. Sending it again could
	// make a second copy, so only a retry of the user does.
	UploadUnlistedKind = "upload_unlisted"
)

// refusedByArchive reports a job whose upload the archive refused, or accepted
// and never listed. Nothing may run such a job again, or put a new one in its
// place, without its user.
func refusedByArchive(job domain.Job) bool {
	return job.ErrorKind == ArchiveSpamKind || job.ErrorKind == ArchiveRefusedKind ||
		job.ErrorKind == UploadUnlistedKind
}

func (d *Dispatcher) logNotificationError(jobID string, err error) {
	if d.Logger != nil {
		d.Logger.Warn(
			"job notification failed",
			"job_id", jobID,
			"error_type", fmt.Sprintf("%T", err),
		)
	}
}

func (d *Dispatcher) logJobState(job domain.Job, state domain.JobState) {
	if d.Logger == nil {
		return
	}
	args := []any{
		"job_id", job.ID,
		"state", state,
		"site", logSite(job.URL),
		"identifier", job.Identifier,
	}
	job.State = state
	if state == domain.JobQueued && job.ErrorKind != "" {
		args = append(args, "error_kind", job.ErrorKind)
		if !holdsQueue(job.ErrorKind) { // tried again every minute; the line about the hold explains it once
			args = append(args, d.inWords(job)...)
		}
	}
	d.Logger.Info("job state changed", args...)
}

// logJobOutcome reports a job that ended failed or blocked at a level that
// stands out. The state line alone is one INFO line among those of the jobs
// that went well, and logJobFailure does not see such a job: its outcome was
// recorded, so the dispatcher itself did not fail. The line names the kind of
// the error and never its text, which can hold signed URLs (ADR-0012).
func (d *Dispatcher) logJobOutcome(job domain.Job) {
	if d.Logger == nil {
		return
	}
	args := []any{
		"job_id", job.ID,
		"site", logSite(job.URL),
		"identifier", job.Identifier,
		"error_kind", job.ErrorKind,
		"attempts", job.Attempts,
	}
	args = append(args, d.inWords(job)...)
	switch job.State {
	case domain.JobFailed:
		d.Logger.Error("job failed", args...)
	case domain.JobBlocked:
		d.Logger.Warn("job blocked", args...)
	case domain.JobNeedsSession:
		d.Logger.Warn("job waits for a login", args...)
	case domain.JobSkipped:
		d.Logger.Info("job skipped", args...)
	}
}

// logArchiveWait reports a job that was queued again because the archive was
// busy. Nothing limits how often that happens, and every round downloads the
// video again, so the line is a warning: the state line alone would hide a job
// that waits for weeks. kind is why the job waits, which is not always the
// kind it is stored with. The run used up no attempt, so the line counts only
// the attempts before it. Like logJobOutcome, it never holds the error text.
func (d *Dispatcher) logArchiveWait(job domain.Job, kind string, nextRun time.Time) {
	if d.Logger == nil {
		return
	}
	args := []any{
		"job_id", job.ID,
		"site", logSite(job.URL),
		"identifier", job.Identifier,
		"error_kind", kind,
		"attempts", max(job.Attempts-1, 0),
		"next_run", nextRun,
	}
	job.State, job.NotBefore, job.ErrorKind = domain.JobQueued, nextRun, ArchiveBusyKind
	if kind == ArchiveBusyPartialKind {
		job.ErrorKind = ArchiveBusyPartialKind
	}
	d.Logger.Warn("job waits for the archive", append(args, d.inWords(job)...)...)
}

// logJobFailure reports that the dispatcher could not handle a job, for
// example because the store did not take its outcome. A job that ends failed
// or blocked is not such a case; logJobOutcome reports it.
func (d *Dispatcher) logJobFailure(job domain.Job, err error) {
	if d.Logger == nil {
		return
	}
	d.Logger.Warn(
		"job processing failed",
		"job_id", job.ID,
		"site", logSite(job.URL),
		"identifier", job.Identifier,
		"error_type", fmt.Sprintf("%T", err),
	)
}

// logSite names the site of a job by its host alone: the rest of an address
// can hold tokens.
func logSite(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Hostname() == "" {
		return "unknown"
	}
	return strings.ToLower(parsed.Hostname())
}

// logStoreFailure reports trouble with the job store that the dispatcher is
// going to retry. Only errors of the store may be passed: their text names the
// database problem. The text of other errors can hold signed URLs (ADR-0012).
func (d *Dispatcher) logStoreFailure(message string, err error, args ...any) {
	if d.Logger != nil {
		d.Logger.Error(message, append(args, "error", safeJobError(domain.Job{}, err, d.RuntimeFetch))...)
	}
}

// ErrorKind is the name of the reason behind err, as jobs store it, or "unknown".
func ErrorKind(err error) string { return jobErrorKind(err) }

// jobErrorKind names the reason why a job failed, stopped or waits. The bot and
// the command line have a text for each name.
func jobErrorKind(err error) string {
	if err == nil {
		return ""
	}
	if kind := accessErrorKind(err); kind != "" {
		return kind
	}
	var notStarted *domain.StreamNotStartedError
	if errors.As(err, &notStarted) {
		return streamNotStartedKind
	}
	if errors.As(err, new(*ItemBusyError)) {
		return itemBusyKind
	}
	if errors.As(err, new(*UploadPendingError)) {
		return uploadPendingKind
	}
	for _, known := range jobErrorKinds() {
		if errors.Is(err, known.err) {
			return known.kind
		}
	}
	return "unknown"
}

type jobErrorName struct {
	err  error
	kind string
}

// jobErrorKinds lists the known reasons. The first match counts, so an error
// comes before the one it wraps.
func jobErrorKinds() []jobErrorName {
	return []jobErrorName{
		{domain.ErrAlreadyArchived, "already_archived"},
		{domain.ErrRateLimited, rateLimitedKind}, // it wraps ErrBotCheck
		{domain.ErrBotCheck, pausedKind},
		{errTwitchBusy, rateLimitedKind},
		{domain.ErrToolMissing, "tool_missing"},
		{domain.ErrRouteDown, routeDownKind},
		{domain.ErrRouteNotAllowed, routeNotAllowedKind},
		{domain.ErrRoutesForbidden, routesForbiddenKind},
		{domain.ErrAgeRestricted, "age_restricted"},
		{domain.ErrAccessUnverified, "access_unverified"},
		{domain.ErrMembersOnly, "members_only"},
		{domain.ErrUploadLost, "upload_lost"},
		{domain.ErrUnavailable, "unavailable"},
		{errHeldNoRoom, HeldNoRoomKind}, // it wraps ErrUploadsHeld
		{domain.ErrUploadsHeld, UploadsHeldKind},
		{domain.ErrDiskFull, diskFullKind},
		{domain.ErrNeedsSpace, "needs_space"},
		{domain.ErrDataCap, dataCapKind},
		// Before the kinds of a transfer: whatever else went wrong on the way,
		// the job waits for the archive.
		{domain.ErrArchiveBusy, ArchiveBusyKind},
		{domain.ErrArchiveDown, ArchiveDownKind},
		{domain.ErrArchiveSpam, ArchiveSpamKind}, // it wraps ErrArchiveRefused
		{domain.ErrArchiveRefused, ArchiveRefusedKind},
		{domain.ErrUploadUnlisted, UploadUnlistedKind},
		{domain.ErrUploadUnanswered, uploadPendingKind},
		{domain.ErrArchiveKeys, archiveKeysKind},
		{domain.ErrArchiveAccess, "archive_access"},
		{domain.ErrIdentifierTaken, "identifier_taken"},
		{domain.ErrItemUncertain, "item_uncertain"},
		{domain.ErrRemoteFileDiffers, "remote_file_differs"},
		{ErrItemPending, "item_pending"},
		{domain.ErrCookiesFile, cookiesFileKind},
		{ErrLiveNotFinished, liveNotFinishedKind},
		{domain.ErrNotLive, notLiveKind},
		{ErrLiveHandedOver, handedOverKind},
		{ErrLiveInterrupted, "live_interrupted"},
		{domain.ErrIncompleteDownload, "incomplete_download"},
		{domain.ErrIncompleteItem, "incomplete_item"},
		{domain.ErrPartialItem, "partial_item"},
		{domain.ErrSideFilesMissing, ProblemSideFiles},
		{domain.ErrItemOwnershipUnverified, "item_ownership_unverified"},
		{domain.ErrOtherStreams, "other_streams"},
		{domain.ErrInvalidInfo, "invalid_info"},
		{domain.ErrPrivateLink, "private_link"},
		{domain.ErrUnsupportedURL, "unsupported_url"},
		{domain.ErrSiteUnreachable, "site_unreachable"},
		{context.Canceled, "cancelled"},
	}
}

func safeJobError(job domain.Job, err error, runtimeFetch ...domain.FetchOptions) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	for _, secret := range jobSecrets(job.Options.Fetch) {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "****")
		}
	}
	for _, fetch := range runtimeFetch {
		for _, secret := range jobSecrets(fetch) {
			if secret != "" {
				message = strings.ReplaceAll(message, secret, "****")
			}
		}
	}
	message = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == '\r' || (r < 0x20) || (r >= 0x7f && r <= 0x9f) {
			return ' '
		}
		return r
	}, message)
	message = strings.Join(strings.Fields(message), " ")
	const limit = 2000
	runes := []rune(message)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return message
}

func jobSecrets(fetch domain.FetchOptions) []string {
	secrets := []string{fetch.Proxy, fetch.CookiesFile}
	u, err := url.Parse(fetch.Proxy)
	if err != nil || u.User == nil {
		return secrets
	}
	userinfo := u.User.String()
	secrets = append(secrets, userinfo, u.User.Username())
	if password, ok := u.User.Password(); ok {
		secrets = append(secrets, password)
	}
	return secrets
}
