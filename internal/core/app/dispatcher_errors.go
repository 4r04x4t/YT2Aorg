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
	// job looks again by itself, but it does not go on into an existing item
	// (see domain.ErrItemOwnershipUnverified): when the item is there, the next
	// run stops, and the owner has to look at it.
	ArchiveBusyPartialKind = "archive_busy_partial"
	// ArchiveSpamKind is the kind of a job that is blocked because the
	// archive's spam check refused its upload. Only a person can go on: the
	// stored error text is what the archive wants to be sent.
	ArchiveSpamKind = "archive_spam"
	// ArchiveRefusedKind is the kind of a job that is blocked because the
	// archive kept refusing its upload although it had room for others. The
	// job does not try again by itself, because every try downloads the video
	// again.
	ArchiveRefusedKind = "archive_refused"
)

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
	d.Logger.Info(
		"job state changed",
		"job_id", job.ID,
		"state", state,
		"site", logSite(job.URL),
		"identifier", job.Identifier,
	)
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
	switch job.State {
	case domain.JobFailed:
		d.Logger.Error("job failed", args...)
	case domain.JobBlocked:
		d.Logger.Warn("job blocked", args...)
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
	d.Logger.Warn(
		"job waits for the archive",
		"job_id", job.ID,
		"site", logSite(job.URL),
		"identifier", job.Identifier,
		"error_kind", kind,
		"attempts", max(job.Attempts-1, 0),
		"next_run", nextRun,
	)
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

func jobErrorKind(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, domain.ErrAlreadyArchived):
		return "already_archived"
	case errors.Is(err, domain.ErrBotCheck):
		return "bot_check"
	case errors.Is(err, domain.ErrAgeRestricted):
		return "age_restricted"
	case errors.Is(err, domain.ErrAccessUnverified):
		return "access_unverified"
	case errors.Is(err, domain.ErrMembersOnly):
		return "members_only"
	case errors.Is(err, domain.ErrUnavailable):
		return "unavailable"
	case errors.Is(err, domain.ErrNeedsSpace):
		return "needs_space"
	case errors.Is(err, domain.ErrDataCap):
		return "data_cap"
	case errors.Is(err, domain.ErrArchiveBusy):
		// Before the kinds of a transfer: whatever else went wrong on the way,
		// the job waits for the archive.
		return ArchiveBusyKind
	case errors.Is(err, domain.ErrArchiveSpam):
		return ArchiveSpamKind
	case errors.Is(err, domain.ErrArchiveRefused):
		return ArchiveRefusedKind
	default:
		return jobTransferErrorKind(err)
	}
}

func jobTransferErrorKind(err error) string {
	var notStarted *domain.StreamNotStartedError
	switch {
	case errors.As(err, &notStarted):
		return streamNotStartedKind
	case errors.Is(err, ErrLiveNotFinished):
		return liveNotFinishedKind
	case errors.Is(err, domain.ErrIncompleteDownload):
		return "incomplete_download"
	case errors.Is(err, domain.ErrIncompleteItem):
		return "incomplete_item"
	case errors.Is(err, domain.ErrItemOwnershipUnverified):
		return "item_ownership_unverified"
	case errors.Is(err, domain.ErrInvalidInfo):
		return "invalid_info"
	case errors.Is(err, domain.ErrUnsupportedURL):
		return "unsupported_url"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	default:
		return "unknown"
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
