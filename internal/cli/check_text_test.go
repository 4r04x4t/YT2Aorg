package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

// `check` and `serve` print the same items, so both must translate them.
func TestReadinessIsToldInTheUsersLanguage(t *testing.T) {
	t.Parallel()

	items := []CheckItem{
		{Name: "Internet Archive keys", Detail: "raw detail", Hint: "raw hint", DetailKey: "check.keys_rejected",
			HintKey: "check.keys_rejected_hint", Args: []string{"source", "env"}},
		{Name: "ffmpeg", Optional: true, Detail: "not found", Hint: "sudo apt install ffmpeg"},
	}
	for lang, want := range map[string][]string{
		"en": {"archive.org rejected the keys (from env)", "create new keys at https://archive.org/account/s3.php", "sudo apt install ffmpeg"},
		"hu": {"az archive.org elutasította a kulcsokat (forrás: env)", "hozzon létre új kulcsokat", "sudo apt install ffmpeg"},
	} {
		deps := Deps{Lang: lang, Checker: fakeChecker{items: items},
			ServerStatus: func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
				return ServerStatus{Ready: true, Checks: items}, nil
			},
			Serve: func(context.Context, config.Config, config.Paths) error { return nil },
		}
		for command, code := range map[string]int{"check": ExitIncomplete, "serve": ExitOK} {
			got, out, errOut := runWith(t, deps, command)
			if got != code || errOut != "" {
				t.Errorf("%s %s: code = %d, stderr = %q", lang, command, got, errOut)
			}
			for _, text := range want {
				if !strings.Contains(out, text) {
					t.Errorf("%s %s: output lacks %q:\n%s", lang, command, text, out)
				}
			}
			if strings.Contains(out, "raw") {
				t.Errorf("%s %s: output is not translated:\n%s", lang, command, out)
			}
		}
	}
	_, out, _ := runWith(t, Deps{
		ServerStatus: func(context.Context, config.Config, config.Paths) (ServerStatus, error) {
			return ServerStatus{Ready: true, Checks: items}, nil
		},
		Serve: func(context.Context, config.Config, config.Paths) error { return nil },
	}, "serve")
	if !strings.Contains(out, "FAIL Internet Archive keys") || !strings.Contains(out, "WARNING ffmpeg") {
		t.Errorf("serve does not tell a failure from a warning:\n%s", out)
	}
}

func TestArchiveCommandCountsArchivedVideos(t *testing.T) {
	t.Parallel()

	for lang, want := range map[string]string{
		"en": "archived     1465 of 4349 videos are on archive.org already",
		"hu": "archivált    4349 videó közül 1465 már fent van",
	} {
		deps := Deps{Lang: lang, NewRunner: func(
			_ context.Context, _ config.Config, _ config.Paths, _ bool, onEvent func(app.Event),
		) (Runner, error) {
			onEvent(app.Event{Kind: app.EventArchived, Count: 1465, Total: 4349})
			return &fakeRunner{reports: map[string]app.Report{}}, nil
		}}
		if _, out, _ := runWith(t, deps, "archive", vURL); !strings.Contains(out, want) {
			t.Errorf("%s: output = %q, want %q", lang, out, want)
		}
	}
}

func TestArchiveCommandShowsWarnings(t *testing.T) {
	t.Parallel()

	for lang, want := range map[string]string{"en": "warning      no subtitle", "hu": "figyelem     no subtitle"} {
		deps := Deps{Lang: lang, NewRunner: func(
			_ context.Context, _ config.Config, _ config.Paths, _ bool, onEvent func(app.Event),
		) (Runner, error) {
			onEvent(app.Event{Kind: app.EventWarning, Detail: "no subtitle\x1b[31m"})
			return &fakeRunner{reports: map[string]app.Report{}}, nil
		}}
		if _, out, _ := runWith(t, deps, "archive", vURL); !strings.Contains(out, want) || strings.Contains(out, "\x1b") {
			t.Errorf("%s: output = %q, want %q without control characters", lang, out, want)
		}
	}
}
