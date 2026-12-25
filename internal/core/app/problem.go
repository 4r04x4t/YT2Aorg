package app

import (
	"net/url"
	"slices"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

// archiveItemBase is the page of an Internet Archive item, before its identifier.
const archiveItemBase = "https://archive.org/details/"

// Problem keys name what happened to a job. Every interface has a text for the
// reason and one for the next step of each key.
const (
	ProblemGeneric     = "generic"
	ProblemArchiveKeys = archiveKeysKind
	ProblemCookiesFile = cookiesFileKind
	ProblemDiskFull    = diskFullKind
	// ProblemRouteDown is that no route to the video sites works.
	ProblemRouteDown      = routeDownKind
	ProblemUnprovenItem   = "unproven_item"
	ProblemIncompleteItem = "incomplete_item"
	ProblemSideFiles      = "side_files_missing"
	ProblemUnverified     = "access_unverified"
	ProblemMembersOnly    = "members_only"
	// ProblemSubscribersOnly is ProblemMembersOnly on Twitch.
	ProblemSubscribersOnly = "subscribers_only"
	ProblemSessionAge      = "session_age"
	ProblemSessionLogin    = "session_login"
	ProblemSessionMember   = "session_member"
	ProblemKeptPrivate     = keptPrivateKind
	ProblemPrivate         = "private_content"
	ProblemArchived        = "already_archived"
	// ProblemExtras and ProblemNoEnd are what a video lacks that was archived: some of
	// the comments, chat or pictures, or the end of a recorded stream.
	ProblemExtras = ExtrasIncompleteKind
	ProblemNoEnd  = RecordingIncompleteKind
)

// ProblemKeys lists every key that ProblemOf returns, except already_archived,
// which only a skipped job has.
func ProblemKeys() []string {
	return []string{
		pausedKind, rateLimitedKind, "tool_missing", "age", ProblemUnverified, ProblemMembersOnly, ProblemSubscribersOnly, ProblemPrivate,
		"access_unclear", ProblemKeptPrivate, ProblemSessionAge, ProblemSessionLogin, ProblemSessionMember,
		"session_rests", "session_unreadable", "login_exposed", "unavailable", "upload_lost", "site_unreachable",
		"space", ProblemDiskFull, "data_cap", ProblemArchiveKeys, "archive_access", "identifier_taken",
		"item_uncertain", "remote_file_differs",
		ArchiveBusyKind, ArchiveBusyPartialKind, ArchiveDownKind, ArchiveSpamKind, ArchiveRefusedKind, UploadUnlistedKind,
		UploadsHeldKind, HeldNoRoomKind, ProblemRouteDown, routeNotAllowedKind, routesForbiddenKind,
		ProblemUnprovenItem, ProblemIncompleteItem, ProblemSideFiles, "partial_item",
		"other_streams", itemBusyKind, "item_pending", "upload_pending", ProblemCookiesFile, "private_link", "unsupported_url",
		"live_not_finished", "live_interrupted", "live_handed_over", "not_live", "stream_not_started",
		ProblemExtras, ProblemNoEnd, "attempts_exhausted", "incomplete_download", "invalid_info",
		"lease_renewal_failed", "cancelled", "dry_run_plan", ProblemGeneric,
	}
}

// ProblemOf names what happened to a job.
func ProblemOf(job domain.Job) string {
	key := ProblemKey(job.ErrorKind)
	if _, onTwitch := links.Twitch(job.URL); onTwitch && key == ProblemMembersOnly {
		return ProblemSubscribersOnly
	}
	return key
}

// ProblemKey maps the error kind of a job to the key of its explanation, without
// the words that a site has of its own.
func ProblemKey(kind string) string {
	switch kind {
	case "age_restricted":
		return "age"
	case "needs_space":
		return "space"
	case "item_ownership_unverified":
		return ProblemUnprovenItem
	case ProblemArchived:
		return ProblemArchived
	}
	if slices.Contains(ProblemKeys(), kind) {
		return kind
	}
	return ProblemGeneric
}

// lacksSomething reports a problem key of a job that has archived its video.
func lacksSomething(key string) bool { return key == ProblemExtras || key == ProblemNoEnd }

// ItemPage is the archive.org page of a job's item, also when only the
// identifier is known.
func ItemPage(job domain.Job) string {
	if job.ItemURL != "" || job.Identifier == "" {
		return job.ItemURL
	}
	return archiveItemBase + url.PathEscape(job.Identifier)
}

// ItemInTheWay reports a problem key whose next step is to look at the item that
// ItemPage names.
func ItemInTheWay(key string) bool {
	return slices.Contains([]string{
		"identifier_taken", "item_uncertain", ProblemUnprovenItem, ProblemIncompleteItem, ProblemSideFiles, "partial_item",
		"other_streams", "remote_file_differs", ArchiveBusyPartialKind,
	}, key)
}
