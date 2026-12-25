package access

import (
	"errors"
	"fmt"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// everyError returns the errors that a user can correct.
func everyError() (errs []error) {
	for _, code := range []string{"empty", "json", "not_cookies", "other_site", "no_login", "expired", "too_large"} {
		errs = append(errs, &CookieError{Code: code, Line: 3})
	}
	for _, code := range []string{"owner", "site", "name", "channel", "too_many"} {
		errs = append(errs, &InputError{Code: code, Value: "x\ny"})
	}
	for _, known := range messages() {
		errs = append(errs, fmt.Errorf("wrapped: %w", known.err))
	}
	return errs
}

func TestEveryErrorHasAText(t *testing.T) {
	var keys []string
	for _, err := range everyError() {
		key, args := Message(err)
		if args["value"] == "x\ny" {
			t.Errorf("%v: a line break reaches the message", err)
		}
		keys = append(keys, key)
	}
	for _, state := range []string{"ok", "expires_soon", "expired", domain.SessionRests, domain.SessionRefused, domain.SessionLoggedOut, domain.SessionPinned} {
		keys = append(keys, "access.state."+state)
	}
	for _, mode := range []domain.MembersMode{domain.MembersSkip, domain.MembersKeepPrivate, domain.MembersPublish} {
		keys = append(keys, "access.mode."+string(mode))
	}
	for _, note := range []string{NoteSkip, NoteKeep, NoteSession + "age", NoteSession + "login", NoteSession + "member"} {
		keys = append(keys, "access.note."+note)
	}
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, lang := range i18n.Supported() {
		for _, key := range keys {
			if text := bundle.T(lang, key, nil); key == "" || text == key {
				t.Errorf("%s: %q has no text", lang, key)
			}
		}
	}
	if key, _ := Message(errors.New("other")); key != "" {
		t.Errorf("another error got %q", key)
	}
	if key, _ := Message(nil); key != "" {
		t.Errorf("no error got %q", key)
	}
}
