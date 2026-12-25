package cli

import (
	"errors"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// TestEveryCLIMessageIsTranslated fails when a key the CLI builds at run time
// is missing from a catalog (Bundle.T then returns the key itself).
func TestEveryCLIMessageIsTranslated(t *testing.T) {
	b, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{
		"cli.summary", "cli.hint", "cli.reason.already_archived", "cli.check.ready", "cli.check.missing",
		"cli.reason.section_missing", "cli.reason.no_videos", "cli.reason.listed_elsewhere", "cli.cookies_unusable",
		"cli.check.fix", "cli.setup.installing_into", "cli.setup.keys_exist_prompt", "cli.setup.keys_where",
		"cli.setup.access_prompt", "cli.setup.secret_prompt", "cli.setup.keys_saved", "cli.setup.checking",
		"cli.serve.start", "cli.jobs.empty", "cli.jobs.header", "cli.jobs.detail", "cli.jobs.retried",
		"cli.jobs.cancelled", "cli.jobs.added", "cli.serve.version", "cli.serve.storage",
		"cli.serve.check_ok", "cli.serve.check_warning", "cli.serve.check_failed", "cli.serve.check_fix",
		"cli.serve.bot_on", "cli.serve.bot_off", "cli.serve.bot_reason.no_users",
		"cli.serve.bot_reason.missing_token", "cli.serve.bot_reason.invalid_config",
		"cli.serve.not_ready", "prompt.yes",
		"cli.channels.added", "cli.channels.empty", "cli.channels.header", "cli.channels.paused",
		"cli.channels.resumed", "cli.channels.removed", "cli.channels.updated",
		"cli.channels.exists", "cli.channels.videos",
		"cli.run.planned", "cli.run.done", "cli.run.skipped", "cli.run.later", "cli.run.done_reason",
		"cli.run.skipped_reason", "cli.run.blocked_reason", "cli.run.failed_reason", "cli.run.wait.retry",
		"cli.run.wait.lease", "cli.run.wait.upload_pending", "cli.run.unseen", "cli.run.plan", "cli.run.plan_unknown",
		"cli.run.end.waits", "cli.run.end.waits_bot_check", "cli.run.end.held_archive_keys",
		"cli.run.end.held_cookies_file", "cli.run.end.held_route_down", "cli.run.streams_left", "cli.run.backup_failed", "cli.run.not_ready",
		"cli.run.filled", "cli.run.unfinished", "cli.run.skipped_trial", "cli.run.reason.unknown", "cli.run.wait.bot_check",
		"cli.run.wait.session", "cli.run.closed", "cli.run.plan_none", "cli.run.plan_unfinished", "cli.run.copy_in_use",
		"cli.run.copy_taken_over", "cli.run.copy_damaged", "cli.run.copy_too_new", "cli.run.plan_held", "cli.run.plan_guessed",
		"cli.run.copy_unreachable", "cli.run.logins_left", "cli.run.end.held_disk_full", "cli.run.end.waits_live_not_finished",
		"cli.jobs.reason." + app.ArchiveBusyKind, "cli.jobs.reason.item_ownership_unverified",
		"cli.jobs.reason." + app.ArchiveBusyPartialKind, "cli.jobs.exists_waiting",
		"cli.jobs.reason." + app.ArchiveSpamKind, "cli.jobs.reason." + app.ArchiveRefusedKind,
		"cli.reason." + app.ArchiveBusyKind, "cli.reason." + app.ArchiveBusyPartialKind,
		"cli.reason." + app.ArchiveSpamKind, "cli.reason." + app.ArchiveRefusedKind,
	}
	for _, kind := range runReasons() {
		keys = append(keys, "cli.run.reason."+kind)
	}
	for _, how := range []RestoreHow{RestoredAll, RestoredUploads, RestoredOwn, RestoredNothing} {
		keys = append(keys, "cli.run.restore."+string(how))
	}
	for _, end := range []app.QueueEnd{app.QueueFinished, app.QueueWaits, app.QueueRefused, app.QueueStopped, app.QueueTakenOver} {
		keys = append(keys, "cli.run.end."+string(end))
	}
	keys = append(keys, "cli.event."+string(app.EventDone))
	for _, k := range []app.EventKind{app.EventChecking, app.EventDownloading, app.EventExtras, app.EventUploading, app.EventVerifying, app.EventWarning,
		app.EventListing, app.EventFound, app.EventSearching, app.EventArchived, app.EventPausing, app.EventRemoved, app.EventLeftover} {
		keys = append(keys, "cli.run.step."+string(k), "cli.event."+string(k))
	}
	for _, s := range []domain.JobState{domain.JobQueued, domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying,
		domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobCancelled} {
		keys = append(keys, "cli.state."+string(s))
	}
	for _, s := range []app.Status{app.StatusDone, app.StatusPlanned, app.StatusSkipped, app.StatusBlocked, app.StatusFailed} {
		keys = append(keys, "cli.status."+string(s))
	}
	for _, err := range []error{domain.ErrBotCheck, domain.ErrAgeRestricted, domain.ErrMembersOnly,
		domain.ErrNeedsSpace, domain.ErrDataCap, domain.ErrIncompleteItem, domain.ErrArchiveKeys, domain.ErrArchiveAccess,
		domain.ErrIdentifierTaken, domain.ErrItemUncertain, domain.ErrRemoteFileDiffers, app.ErrItemPending,
		domain.ErrCookiesFile, domain.ErrRouteDown, domain.ErrRouteNotAllowed, domain.ErrPrivateLink, domain.ErrDiskFull, domain.ErrPartialItem, domain.ErrSiteUnreachable,
		domain.ErrArchiveBusy, domain.ErrArchiveSpam, domain.ErrArchiveRefused} {
		keys = append(keys, hintKey(err))
	}
	if hintKey(errors.New("other")) != "" {
		t.Error("unexpected hint for a generic error")
	}
	for _, lang := range i18n.Supported() {
		for _, k := range keys {
			if got := b.T(lang, k, nil); got == k || got == "" {
				t.Errorf("%s: %s is not translated", lang, k)
			}
		}
	}
}
