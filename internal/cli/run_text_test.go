package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// archiveOutput runs the archive command with these events and this report.
func archiveOutput(t *testing.T, lang string, events []app.Event, report app.Report, args ...string) string {
	t.Helper()
	deps := Deps{Lang: lang, NewRunner: func(_ context.Context, _ config.Config, _ config.Paths, _ bool, onEvent func(app.Event)) (Runner, error) {
		for _, event := range events {
			onEvent(event)
		}
		return &fakeRunner{reports: map[string]app.Report{vURL: report}}, nil
	}}
	_, out, errOut := runWith(t, deps, append([]string{"archive", vURL}, args...)...)
	if strings.Contains(out, "cli.") || strings.Contains(out, "{") || errOut != "" {
		t.Errorf("%s: a text is missing:\n%s%s", lang, out, errOut)
	}
	return out
}

func requireLines(t *testing.T, lang, out string, want []string, unwanted ...string) {
	t.Helper()
	for _, text := range want {
		if !strings.Contains(out, text) {
			t.Errorf("%s: output lacks %q:\n%s", lang, text, out)
		}
	}
	for _, text := range unwanted {
		if strings.Contains(out, text) {
			t.Errorf("%s: output holds %q:\n%s", lang, text, out)
		}
	}
}

// The quiet parts of a long run take minutes.
func TestArchiveCommandSaysWhatItIsWaitingFor(t *testing.T) {
	t.Parallel()
	events := []app.Event{
		{Kind: app.EventListing, URL: "https://www.youtube.com/@huge"},
		{Kind: app.EventFound, URL: "https://www.youtube.com/@huge", Total: 4349},
		{Kind: app.EventSearching, Total: 4349},
		{Kind: app.EventChecking, URL: vURL, Position: 41, Of: 93},
		{Kind: app.EventPausing, Wait: 4*time.Minute + 10*time.Second},
		{Kind: app.EventPausing, Wait: 12 * time.Second},
		{Kind: app.EventChecking, URL: "https://example.test/only"},
	}
	for lang, want := range map[string][]string{
		"en": {"reading      https://www.youtube.com/@huge", "found        4349 videos", "archive.org for 4349 videos", "[41/93] checking     " + vURL,
			"4 min 10 s before the next video", "12 s before the next video", "\nchecking     https://example.test/only"},
		"hu": {"beolvasás    https://www.youtube.com/@huge", "4349 videó", "[41/93] ellenőrzés   " + vURL, "4 perc 10 mp", "12 mp", "\nellenőrzés   https://example.test/only"},
	} {
		requireLines(t, lang, archiveOutput(t, lang, events, app.Report{}), want)
	}
}

// After a block the report must not hide the results behind thousands of equal lines,
// and it says how to go on.
func TestArchiveCommandSumsUpWhatWasNotStarted(t *testing.T) {
	t.Parallel()
	blocked := func(cause error) app.Report {
		report := app.Report{Results: []app.Result{
			{URL: vURL, Identifier: "youtube-first", Status: app.StatusDone},
			app.ResultFor("https://example.test/met", cause),
		}}
		for i := range 53 {
			result := app.ResultFor(fmt.Sprintf("https://example.test/left-%d", i), fmt.Errorf("%w: %w", app.ErrNotAttempted, cause))
			result.Status = app.StatusBlocked
			report.Results = append(report.Results, result)
		}
		return report
	}
	for _, tc := range []struct {
		lang  string
		cause error
		want  []string
	}{
		{"en", domain.ErrBotCheck, []string{"blocked    53 videos were not started", "one to two hours", "same command", "yt2aorg jobs add", "yt2aorg serve"}},
		{"hu", domain.ErrBotCheck, []string{"elakadt    53 videó feldolgozása el sem kezdődött", "egy-két órát", "ugyanezt a parancsot", "yt2aorg jobs add"}},
		{"en", domain.ErrDiskFull, []string{"53 videos were not started", "free up disk space", "same command"}},
		{"hu", domain.ErrDiskFull, []string{"megtelt a lemez", "ugyanezt a parancsot"}},
		{"en", fmt.Errorf("%w: AccessDenied", domain.ErrArchiveAccess), []string{"53 videos were not started: archive.org refused the upload (", "AccessDenied"}},
		{"hu", fmt.Errorf("%w: AccessDenied", domain.ErrArchiveAccess), []string{"53 videó", "elutasította a feltöltést (", "AccessDenied"}},
		{"en", domain.ErrArchiveKeys, []string{"53 videos were not started", "yt2aorg setup", "same command"}},
	} {
		out := archiveOutput(t, tc.lang, nil, blocked(tc.cause))
		requireLines(t, tc.lang, out, append(tc.want, "https://example.test/met"), "left-0", "left-52", "not attempted", "{", "}")
		if n := strings.Count(out, "hint: ") + strings.Count(out, "tipp: "); n != 1 {
			t.Errorf("%s: the hint is there %d times:\n%s", tc.lang, n, out)
		}
		// All of them count.
		summary := map[string]string{"en": "54 blocked, 0 failed", "hu": "54 elakadt, 0 sikertelen"}[tc.lang]
		if errors.Is(tc.cause, domain.ErrDiskFull) {
			summary = map[string]string{"en": "53 blocked, 1 failed", "hu": "53 elakadt, 1 sikertelen"}[tc.lang]
		}
		requireLines(t, tc.lang, out, []string{summary})
	}
}

func TestDryRunSaysWhatItDidNotRead(t *testing.T) {
	t.Parallel()
	report := app.Report{FromListing: 91, Results: []app.Result{{URL: vURL, Identifier: "youtube-x", Title: "A title", Status: app.StatusPlanned}}}
	for lang, want := range map[string][]string{
		"en": {"planned    youtube-x  A title", "91 videos were planned from the listing", "--plan-details"},
		"hu": {"tervezett  youtube-x  A title", "91 videó terve", "--plan-details"},
	} {
		requireLines(t, lang, archiveOutput(t, lang, nil, report, "--dry-run"), want)
	}
	report.FromListing = 0
	requireLines(t, "en", archiveOutput(t, "en", nil, report, "--dry-run"), nil, "--plan-details")
}

func TestPlanDetailsReachesTheRun(t *testing.T) {
	h := newHarness(t)
	if code := h.run("archive", "--dry-run", "--plan-details", vURL); code != ExitOK || !h.runner.opts[0].PlanDetails {
		t.Errorf("code = %d, options = %+v", code, h.runner.opts)
	}
	h = newHarness(t)
	if code := h.run("archive", "--plan-details", vURL); code != ExitError || !strings.Contains(h.stderr.String(), "--dry-run") {
		t.Errorf("without --dry-run: code = %d, %s", code, h.stderr.String())
	}
}

// Reasons are told in the user's language, with sizes that people can read.
func TestReasonsInTheUsersLanguage(t *testing.T) {
	t.Parallel()
	space := fmt.Errorf("%w: need 1000254012 bytes, 899579904 free", domain.ErrNeedsSpace)
	for _, tc := range []struct {
		lang     string
		err      error
		want     string
		unwanted string
	}{
		{"en", space, "not enough free disk space: 1.0 GB needed, 899.6 MB free", "899579904"},
		{"hu", space, "nincs elég szabad lemezterület: 1.0 GB kell, 899.6 MB szabad", "disk space"},
		{"hu", domain.ErrDiskFull, "megtelt a lemez", "free disk space"},
		{"hu", fmt.Errorf("read metadata: %w", domain.ErrBotCheck), "a webhely robotellenőrzést kért", "read metadata"},
		{"hu", domain.ErrMembersOnly, "csak tagoknak", "members-only content"},
		{"hu", domain.ErrPartialItem, "csak a videó egy része", "part of the video"},
		{"en", domain.ErrPartialItem, "holds only a part of the video", ""},
		{"hu", fmt.Errorf("%w: item x holds y", domain.ErrIdentifierTaken), "item x holds y", ""},
		{"hu", fmt.Errorf("something else"), "something else", ""},
		{"en", fmt.Errorf("read metadata: %w: Sign in", domain.ErrBotCheck), "Sign in", ""},
	} {
		result := app.ResultFor(vURL, tc.err)
		out := archiveOutput(t, tc.lang, nil, app.Report{Results: []app.Result{result}})
		var unwanted []string
		if tc.unwanted != "" {
			unwanted = []string{tc.unwanted}
		}
		requireLines(t, tc.lang, out, []string{tc.want}, unwanted...)
	}
}
