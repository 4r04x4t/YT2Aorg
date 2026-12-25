package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// storedKinds are the error kinds behind the problems that the interfaces explain.
func storedKinds(t *testing.T) []string {
	t.Helper()
	var kinds []string
	for _, key := range app.ProblemKeys() {
		switch key {
		case app.ProblemGeneric, app.ProblemSubscribersOnly, app.ProblemExtras, app.ProblemNoEnd:
			continue // no error, or one that has words of its own
		case "age":
			key = "age_restricted"
		case "space":
			key = "needs_space"
		case app.ProblemUnprovenItem:
			key = "item_ownership_unverified"
		}
		kinds = append(kinds, key)
	}
	if len(kinds) < 40 {
		t.Fatalf("only %q", kinds)
	}
	return kinds
}

// TestEveryReasonIsTranslated fails for a kind of error whose English message would be
// shown to somebody who reads Hungarian, or as "a technical problem".
func TestEveryReasonIsTranslated(t *testing.T) {
	t.Parallel()
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range storedKinds(t) {
		message := "raw message"
		if kind == "needs_space" {
			message = domain.ErrNeedsSpace.Error() + ": need 2000000 bytes, 1000 free"
		}
		hungarian := &ui{bundle: bundle, lang: "hu"}
		if text := hungarian.knownReason(kind, message); text == message || strings.HasPrefix(text, "cli.") {
			t.Errorf("%s: %q", kind, text)
		}
		for _, lang := range i18n.Supported() {
			u := &ui{bundle: bundle, lang: lang}
			if text, known := u.kindReason(kind, message); kind != "needs_space" && (!known || strings.HasPrefix(text, "cli.")) {
				t.Errorf("%s: %s: %q", lang, kind, text)
			}
		}
	}
	for _, kind := range runReasons() {
		if !slices.Contains(storedKinds(t), kind) {
			t.Errorf("jobs run has words for %s, which no job gets", kind)
		}
	}
}

// TestRunNamesEveryReason: the notebook shows the text of `jobs run --json` as it is.
func TestRunNamesEveryReason(t *testing.T) {
	t.Parallel()
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, lang := range i18n.Supported() {
		u := &ui{bundle: bundle, lang: lang}
		out := runOutput{u: u, json: true}
		unknown := u.t("cli.run.reason.unknown")
		if got := out.reason(app.Result{Err: errors.New("no known kind")}, nil); got != unknown {
			t.Fatalf("%s: %q", lang, got)
		}
		for _, cause := range []error{
			domain.ErrNotLive, app.ErrLiveHandedOver, app.ErrLiveNotFinished, domain.ErrDataCap, domain.ErrOtherStreams, domain.ErrUploadLost,
			domain.ErrItemOwnershipUnverified, domain.ErrIdentifierTaken, domain.ErrItemUncertain, domain.ErrRemoteFileDiffers, app.ErrItemPending,
			domain.ErrCookiesFile, app.ErrLiveInterrupted, domain.ErrIncompleteItem, domain.ErrInvalidInfo, domain.ErrPrivateLink,
			&domain.StreamNotStartedError{},
		} {
			if got := out.reason(app.Result{Err: fmt.Errorf("resolve: %w", cause)}, nil); got == unknown {
				t.Errorf("%s: %v: %q", lang, cause, got)
			}
		}
	}
}

// TestNoPlaceholderIsShown runs every kind of problem through the places that show one. A
// text whose value nobody filled in says "{error}" to the user.
func TestNoPlaceholderIsShown(t *testing.T) {
	t.Parallel()
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, lang := range i18n.Supported() {
		for _, kind := range storedKinds(t) {
			for _, state := range []domain.JobState{domain.JobQueued, domain.JobBlocked, domain.JobFailed, domain.JobNeedsSession, domain.JobSkipped} {
				job := domain.Job{ID: "j", URL: vURL, State: state, ErrorKind: kind, ErrorMessage: "raw", Existing: true,
					Options: domain.JobOptions{Collection: "c"}, UserID: 7}
				service := &fakeJobService{jobs: []domain.Job{job}, added: []domain.Job{job}}
				for _, args := range [][]string{{"show", "j"}, {"list"}, {"add", vURL}} {
					if _, out, errOut := runWith(t, jobsDeps(lang, service), append([]string{"jobs"}, args...)...); strings.ContainsAny(out+errOut, "{}") {
						t.Errorf("%s: %s, %s, %v:\n%s%s", lang, kind, state, args, out, errOut)
					}
				}
			}
		}
		u := &ui{bundle: bundle, lang: lang}
		for _, cause := range []error{
			domain.ErrBotCheck, domain.ErrAgeRestricted, domain.ErrAccessUnverified, domain.ErrMembersOnly, domain.ErrUnavailable, domain.ErrDataCap,
			domain.ErrArchiveKeys, domain.ErrArchiveAccess, domain.ErrIdentifierTaken, domain.ErrItemUncertain, domain.ErrRemoteFileDiffers,
			domain.ErrCookiesFile, domain.ErrIncompleteItem, domain.ErrPartialItem, domain.ErrPrivateLink, domain.ErrUnsupportedURL, domain.ErrSiteUnreachable,
			domain.ErrInvalidInfo, domain.ErrAccessUnclear, domain.ErrLoginExposed, domain.ErrDiskFull, domain.ErrNeedsSpace, app.ErrItemPending,
			&app.ItemBusyError{}, &app.ItemBusyError{Job: "j"}, &domain.SessionNeededError{Site: "youtube.com", Need: domain.SessionNeed{Member: true}},
		} {
			out := &strings.Builder{}
			left := app.ResultFor(vURL, fmt.Errorf("%w: %w", app.ErrNotAttempted, cause))
			u.printReport(out, app.Report{Results: []app.Result{app.ResultFor(vURL, cause), left}}, twitchPlan{}, false)
			(runOutput{u: u, out: out}).result(app.ResultFor(vURL, cause), nil)
			if strings.ContainsAny(out.String(), "{}") {
				t.Errorf("%s: %v:\n%s", lang, cause, out)
			}
		}
	}
}

// What an earlier run has sent is not sent again, and the way to do it all the same is
// named with what `jobs retry` wants to know.
func TestAVideoThatWasSentEarlierNamesTheRetry(t *testing.T) {
	t.Parallel()
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	pending := &app.UploadPendingError{Reason: "x.webm is not listed yet"}
	for lang, text := range map[string]string{"en": "does not list it yet", "hu": "még nem listázza"} {
		for name, tt := range map[string]struct {
			err   error
			parts []string
		}{
			"by a command": {&app.SentEarlierError{Identifier: "youtube-x", Err: pending}, []string{text, "yt2aorg jobs retry youtube-x`"}},
			"by a job":     {&app.SentEarlierError{Identifier: "youtube-x", Job: "job-7", Err: pending}, []string{text, "job-7", "yt2aorg jobs retry job-7`"}},
			"answer lost":  {domain.ErrUploadUnanswered, []string{"yt2aorg jobs retry youtube-x`"}},
		} {
			var out strings.Builder
			result := app.ResultFor("https://www.youtube.com/watch?v=x", tt.err)
			result.Identifier = "youtube-x"
			(&ui{bundle: bundle, lang: lang}).printResult(&out, result)
			for _, part := range tt.parts {
				if !strings.Contains(out.String(), part) {
					t.Errorf("%s, %s: %q lacks %q", lang, name, out.String(), part)
				}
			}
		}
	}
}
