package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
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
	site := "unknown"
	parsed, err := url.Parse(job.URL)
	if err == nil && parsed.Hostname() != "" {
		site = strings.ToLower(parsed.Hostname())
	}
	d.Logger.Info(
		"job state changed",
		"job_id", job.ID,
		"state", state,
		"site", site,
		"identifier", job.Identifier,
	)
}

func (d *Dispatcher) logJobFailure(job domain.Job, err error) {
	if d.Logger == nil {
		return
	}
	site := "unknown"
	parsed, parseErr := url.Parse(job.URL)
	if parseErr == nil && parsed.Hostname() != "" {
		site = strings.ToLower(parsed.Hostname())
	}
	d.Logger.Warn(
		"job processing failed",
		"job_id", job.ID,
		"site", site,
		"identifier", job.Identifier,
		"error_type", fmt.Sprintf("%T", err),
	)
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
		{domain.ErrBotCheck, "bot_check"},
		{errTwitchBusy, "bot_check"},
		{domain.ErrAgeRestricted, "age_restricted"},
		{domain.ErrAccessUnverified, "access_unverified"},
		{domain.ErrMembersOnly, "members_only"},
		{domain.ErrUploadLost, "upload_lost"},
		{domain.ErrUnavailable, "unavailable"},
		{domain.ErrDiskFull, diskFullKind},
		{domain.ErrNeedsSpace, "needs_space"},
		{domain.ErrDataCap, dataCapKind},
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
