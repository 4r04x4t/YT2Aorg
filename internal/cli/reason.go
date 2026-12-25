package cli

import (
	"errors"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// reasonText says why a video has no item, in the user's language where the reason is
// known.
func (u *ui) reasonText(err error) string {
	var paused *app.SitePausedError
	var busy *app.ItemBusyError
	var earlier *app.SentEarlierError
	switch {
	case errors.As(err, &earlier) && earlier.Job != "":
		return u.t("cli.reason.sent_earlier_job", "id", sanitize(earlier.Job))
	case errors.As(err, &earlier):
		return u.t("cli.reason.sent_earlier")
	case errors.As(err, &paused):
		return u.pausedText(paused)
	case errors.As(err, &busy) && busy.Job != "" && busy.SentAt.IsZero():
		return u.t("cli.reason.item_busy_job", "id", sanitize(busy.Job))
	case errors.As(err, &busy) && busy.Job != "":
		return u.t("cli.reason.item_sent_job", "id", sanitize(busy.Job), "time", formatJobTime(busy.SentAt))
	case errors.As(err, &busy):
		return u.t("cli.reason.item_busy")
	case errors.Is(err, domain.ErrAlreadyArchived):
		return u.t("cli.reason.already_archived")
	case errors.Is(err, domain.ErrSectionMissing):
		return u.t("cli.reason.section_missing")
	case errors.Is(err, app.ErrNoVideos):
		return u.t("cli.reason.no_videos")
	case errors.Is(err, app.ErrListedElsewhere):
		return u.t("cli.reason.listed_elsewhere")
	}
	return u.knownReason(app.ErrorKind(err), err.Error())
}

// knownReason translates the message of an error whose kind is known. Every other
// message, and every English one, stays as it is: it knows more. Sizes are always
// written so that people can read them.
func (u *ui) knownReason(kind, message string) string {
	if need, free, ok := app.SpaceNeed(message); ok && kind == "needs_space" {
		return u.t("cli.reason.needs_space", "need", config.ByteSize(need).String(), "free", config.ByteSize(free).String())
	}
	if need, left, ok := app.DataCapLeft(message); ok && kind == "data_cap" {
		return u.t("cli.reason.data_cap_sizes", "need", config.ByteSize(max(need, 0)).String(), "left", config.ByteSize(max(left, 0)).String())
	}
	if kind != "disk_full" && u.lang == i18n.Fallback {
		return message
	}
	if text, known := u.kindReason(kind, message); known {
		return text
	}
	return message
}

// kindReason says in the user's language what an error of a kind means. message goes
// into the texts of kinds that need it.
func (u *ui) kindReason(kind, message string) (text string, known bool) {
	switch kind {
	case "bot_check", "rate_limited", "tool_missing", "age_restricted", "access_unverified", "members_only", "unavailable", "upload_lost", "archive_keys",
		"archive_access", "identifier_taken", "item_uncertain", "remote_file_differs", "item_pending", "cookies_file",
		"live_interrupted", "incomplete_download", "incomplete_item", app.ProblemSideFiles, "partial_item", "private_link", "unsupported_url",
		"site_unreachable", "session_age", "session_login", "session_member", "session_rests", "session_unreadable",
		"kept_private", "private_content", "access_unclear", "login_exposed", "attempts_exhausted", "invalid_info",
		"lease_renewal_failed", "cancelled", "disk_full", "not_live", "live_handed_over", "live_not_finished",
		"stream_not_started", "data_cap", "other_streams", "item_ownership_unverified", "upload_pending", "dry_run_plan", "item_busy",
		app.ArchiveBusyKind, app.ArchiveBusyPartialKind, app.ArchiveDownKind, app.ArchiveSpamKind, app.ArchiveRefusedKind,
		app.UploadUnlistedKind, app.UploadsHeldKind, app.HeldNoRoomKind, "route_down", "route_not_allowed", "routes_forbidden":
		return u.t("cli.reason."+kind, "error", message), true
	}
	return "", false
}

// shortened reports that the translated reason of a job says less than the stored
// message, which may be what an administrator needs.
func (u *ui) shortened(job domain.Job) bool {
	text := u.knownReason(job.ErrorKind, job.ErrorMessage)
	return u.lang != i18n.Fallback && job.ErrorKind != "needs_space" && job.ErrorKind != "disk_full" &&
		text == u.jobProblem(job) && !strings.Contains(text, job.ErrorMessage)
}

// state is the name of a job's state in the user's language. English keeps the names
// that --state understands.
func (u *ui) state(state domain.JobState) string {
	if state == "" {
		return ""
	}
	return u.t("cli.state." + string(state))
}
