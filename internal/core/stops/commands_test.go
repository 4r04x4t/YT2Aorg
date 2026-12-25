package stops

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

func complete(t *testing.T, name string, text app.StopText) {
	t.Helper()
	for _, part := range []string{text.Cause, text.Action, text.Next} {
		if part == "" || strings.HasPrefix(part, "stop.") || strings.HasPrefix(part, "web.") || strings.Contains(part, "{") {
			t.Errorf("%s: incomplete: %+v", name, text)
		}
	}
}

// A run and a command without a queue explain every reason in every state as well.
func TestCommandsExplainEveryReason(t *testing.T) {
	t.Parallel()
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	for _, lang := range i18n.Supported() {
		texts := Texts{Bundle: bundle, Lang: lang}
		for _, key := range app.ProblemKeys() {
			for _, state := range []domain.JobState{domain.JobQueued, domain.JobNeedsSession, domain.JobBlocked, domain.JobFailed, domain.JobSkipped} {
				job := domain.Job{ID: "J1", URL: "https://example.test/v", State: state, ErrorKind: kindOf(key), NotBefore: now.Add(time.Hour)}
				complete(t, fmt.Sprintf("%s, %s, %s", lang, key, state), texts.InRun(job, now))
			}
			held := domain.Job{ID: "J1", State: domain.JobQueued, ErrorKind: kindOf(key)}
			complete(t, lang+", held by "+key, texts.QueueHold(held, now))
		}
		for _, cause := range []error{domain.ErrBotCheck, domain.ErrArchiveSpam, domain.ErrArchiveRefused, domain.ErrArchiveAccess, errors.New("anything")} {
			for _, status := range []app.Status{app.StatusBlocked, app.StatusFailed, app.StatusSkipped} {
				complete(t, fmt.Sprintf("%s, %v, %s", lang, cause, status), texts.WithoutJob(app.Result{Status: status, Err: cause}))
			}
		}
	}
}

// The item of a refusal is that of the refused video, not of one that was never begun.
func TestWithoutJobNamesTheRightItem(t *testing.T) {
	t.Parallel()
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	left := app.Result{Identifier: "youtube-b", Status: app.StatusBlocked, Err: fmt.Errorf("%w: %w", app.ErrNotAttempted, domain.ErrArchiveSpam)}
	if next := (Texts{Bundle: bundle, Lang: "en"}).WithoutJob(left).Next; strings.Contains(next, "youtube-b") || !strings.Contains(next, "jobs retry <item identifier>") {
		t.Errorf("next = %q", next)
	}
}

// A text for a reason that does not exist would never be shown, and one language alone
// would show English.
func TestEveryAdviceBelongsToAReason(t *testing.T) {
	t.Parallel()
	english := slices.Sorted(maps.Keys(catalog(t, "en")))
	for _, lang := range i18n.Supported() {
		texts := catalog(t, lang)
		for _, name := range english {
			parts := strings.Split(name, ".")
			if len(parts) != 3 || parts[0] != "stop" || !slices.Contains([]string{"wait", "run", "archive"}, parts[1]) {
				continue
			}
			if parts[2] != "default" && !slices.Contains(app.ProblemKeys(), parts[2]) {
				t.Errorf("%s: there is no reason %s", name, parts[2])
			}
			if texts[name] == "" {
				t.Errorf("%s: %s is missing", lang, name)
			}
		}
	}
}
