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
		"cli.check.fix", "cli.setup.installing_into", "cli.setup.secret_key_ready", "cli.setup.keys_exist_prompt", "cli.setup.keys_where",
		"cli.setup.access_prompt", "cli.setup.secret_prompt", "cli.setup.keys_saved", "cli.setup.checking",
		"cli.serve.start", "cli.jobs.empty", "cli.jobs.header", "cli.jobs.detail", "cli.jobs.retried",
		"cli.jobs.cancelled", "cli.jobs.added", "cli.serve.version", "cli.serve.storage",
		"cli.serve.check_ok", "cli.serve.check_failed", "cli.serve.check_fix",
		"cli.serve.bot_on", "cli.serve.bot_off", "cli.serve.bot_reason.no_users",
		"cli.serve.bot_reason.missing_token", "cli.serve.bot_reason.invalid_config",
		"cli.serve.not_ready", "prompt.yes",
		"cli.channels.added", "cli.channels.empty", "cli.channels.header", "cli.channels.paused",
		"cli.channels.resumed", "cli.channels.removed", "cli.channels.updated",
		"cli.proxies.added", "cli.proxies.empty", "cli.proxies.header", "cli.proxies.removed",
		"cli.proxies.username_prompt", "cli.proxies.password_prompt",
		"cli.sessions.added", "cli.sessions.empty", "cli.sessions.header",
		"cli.sessions.never", "cli.sessions.removed",
	}
	for _, k := range []app.EventKind{app.EventChecking, app.EventDownloading, app.EventUploading, app.EventVerifying, app.EventDone} {
		keys = append(keys, "cli.event."+string(k))
	}
	for _, s := range []app.Status{app.StatusDone, app.StatusPlanned, app.StatusSkipped, app.StatusBlocked, app.StatusFailed} {
		keys = append(keys, "cli.status."+string(s))
	}
	for _, err := range []error{domain.ErrBotCheck, domain.ErrAgeRestricted, domain.ErrMembersOnly, domain.ErrNotPublic,
		domain.ErrNeedsSpace, domain.ErrDataCap, domain.ErrIncompleteItem} {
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
