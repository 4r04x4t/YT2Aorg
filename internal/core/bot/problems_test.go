package bot

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// checkRendered fails on message keys and placeholders that reached the user.
func checkRendered(t *testing.T, text string) {
	t.Helper()
	if text == "" || regexp.MustCompile(`bot\.[a-z]`).MatchString(text) || strings.ContainsAny(text, "{}") {
		t.Errorf("text is not a finished message: %q", text)
	}
}

func TestStoppedJobsNameTheNextStep(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	kinds := map[string]string{
		"bot_check":                 "cookies",
		"age_restricted":            "/sessions",
		"access_unverified":         "shows your video",
		"members_only":              "--members-only",
		"needs_space":               "max_work",
		"data_cap":                  "data_cap",
		"archive_busy":              "tries again by itself",
		"archive_down":              "tries again by itself for a day",
		"archive_spam":              "info@archive.org",
		"archive_refused":           "does not try again by itself",
		"archive_busy_partial":      "only if it can prove that its own upload began it",
		"dry_run_plan":              "/cancel job-1",
		"item_ownership_unverified": "yt2aorg jobs retry --item-is-mine job-1",
		"upload_pending":            "few hours",
		"other_streams":             "/cancel job-1",
		"side_files_missing":        "yt2aorg jobs retry --item-is-mine job-1",
		"incomplete_item":           "yt2aorg jobs retry --item-is-mine job-1",
		"archive_keys":              "https://archive.org/account/s3.php",
		"archive_access":            "collection",
		"identifier_taken":          "another identifier",
		"item_uncertain":            "If your video plays there",
		"remote_file_differs":       "overwritten",
		"unavailable":               "browser",
		"unsupported_url":           "video itself",
		"live_not_finished":         "finished video can be watched",
		"stream_not_started":        "still takes place",
		"live_interrupted":          "while the stream still runs",
		"item_pending":              "few hours",
		"cookies_file":              "cookies in config.yaml",
		"private_link":              "page that shows the video",
		"disk_full":                 "free disk space",
		"partial_item":              "/history",
		"site_unreachable":          "works in a browser",
		"anything_else":             "yt2aorg jobs show job-1",
	}
	seen := map[string]string{}
	for kind, step := range kinds {
		job := domain.Job{
			ID: "job-1", State: domain.JobBlocked, ErrorKind: kind, Identifier: "youtube-x",
			ErrorMessage: "raw error with a secret",
		}
		text := bot.completionText("en", job)
		wantText(t, text, "Needs attention: ", "\nNext step: ", step)
		rejectText(t, text, "secret")
		if other, dup := seen[text]; dup {
			t.Errorf("%s and %s have the same text", kind, other)
		}
		seen[text] = kind
		hungarian := bot.completionText("hu", job)
		wantText(t, hungarian, "Elakadt. Oka: ", "\nTeendő: ")
		for _, state := range []domain.JobState{domain.JobBlocked, domain.JobFailed, domain.JobSkipped} {
			job.State = state
			checkRendered(t, bot.completionText("en", job))
			checkRendered(t, bot.completionText("hu", job))
		}
	}
}

// Before the user can say whose item it is, the message must show it.
func TestUnprovenItemIsShown(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	job := domain.Job{ID: "job-1", State: domain.JobBlocked, ErrorKind: "item_ownership_unverified", Identifier: "youtube-x"}
	for _, lang := range []string{"en", "hu"} {
		wantText(t, bot.completionText(lang, job), "https://archive.org/details/youtube-x",
			"yt2aorg jobs retry --item-is-mine job-1", "/cancel job-1")
	}
	job.State, job.ErrorKind, job.NotBefore = domain.JobQueued, "upload_pending", bot.now().Add(time.Hour)
	wantText(t, bot.progressText("en", job), "Paused until", "earlier upload", "continues by itself")
	wantText(t, bot.progressText("hu", job), "Szünetel eddig", "korábbi feltöltését", "Magától folytatódik")
}

// The user has to know which file is in the way and in which item.
func TestOtherStreamsNameTheFile(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	job := domain.Job{ID: "job-1", State: domain.JobBlocked, ErrorKind: "other_streams", Identifier: "youtube-x",
		ErrorMessage: domain.ErrOtherStreams.Error() + ": x.f137.mp4"}
	// A file name comes from the site, so its dots are written like in a title.
	file := botText("x.f137.mp4")
	for lang, step := range map[string]string{"en": "remove " + file + " from the item", "hu": "törölje az elemből ezt: " + file} {
		wantText(t, bot.completionText(lang, job), "https://archive.org/details/youtube-x", step, "/cancel job-1")
	}
	job.ErrorMessage = "raw error with a secret"
	rejectText(t, bot.completionText("en", job), "secret")
}

func TestJobThatWaitsForTheArchiveSaysSo(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 24, 12, 0, 0, 0, time.UTC)
	bot, _, _ := newTestBot(t)
	bot.Now = func() time.Time { return now }
	job := domain.Job{ID: "j", URL: videoURL, State: domain.JobQueued, ErrorKind: "archive_busy", NotBefore: now.Add(time.Hour)}
	for lang, want := range map[string][]string{
		"en": {"Paused until 2026-12-24 13:00 UTC", "Archive.org is too busy to take uploads right now", "continues by itself"},
		"hu": {"2026-12-24 13:00 UTC", "Az archive.org most túl leterhelt a feltöltésekhez", "Magától folytatódik"},
	} {
		for _, text := range []string{bot.progressText(lang, job), bot.formatTelegramJob(lang, 0, job)} {
			wantText(t, text, want...)
			checkRendered(t, text)
		}
	}
}

// The archive stopped an upload that had begun, so the item may be there. The
// next run may stop in front of it, so the text must not say that there is
// nothing to do.
func TestJobThatMayHaveLeftAnItemBehindSaysWhatComesNext(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 24, 12, 0, 0, 0, time.UTC)
	bot, _, _ := newTestBot(t)
	bot.Now = func() time.Time { return now }
	job := domain.Job{ID: "j", URL: videoURL, State: domain.JobQueued, ErrorKind: "archive_busy_partial",
		Identifier: "youtube-x", NotBefore: now.Add(time.Hour)}
	for lang, tt := range map[string]struct{ want, unwanted []string }{
		"en": {
			want: []string{"Paused until 2026-12-24 13:00 UTC", "its item may be unfinished",
				"https://archive.org/details/youtube-x", "The job checks again by itself",
				"only if it can prove that its own upload began it", "look at the item"},
			unwanted: []string{"It continues by itself", "you do not have to do anything"},
		},
		"hu": {
			want: []string{"2026-12-24 13:00 UTC", "az elem hiányos maradhatott",
				"https://archive.org/details/youtube-x", "Már létező elembe csak akkor tölt fel"},
			unwanted: []string{"Magától folytatódik", "nincs teendője"},
		},
	} {
		for _, text := range []string{bot.progressText(lang, job), bot.formatTelegramJob(lang, 0, job)} {
			wantText(t, text, tt.want...)
			rejectText(t, text, tt.unwanted...)
			checkRendered(t, text)
		}
	}
}

// A blocked job is unfinished: sending its link again only shows it again, so
// Retry is what helps. A skipped job is finished and cannot be retried.
func TestNextStepFitsTheState(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	for lang, words := range map[string]struct{ retry, again string }{
		"en": {"etry the job", "end the link again"}, "hu": {"próbálja újra", "küldje el újra a hivatkozást"},
	} {
		job := domain.Job{ID: "j", State: domain.JobBlocked, ErrorKind: "members_only"}
		blocked := bot.completionText(lang, job)
		wantText(t, blocked, words.retry)
		rejectText(t, blocked, words.again)
		for _, kind := range []string{"members_only", "live_not_finished"} {
			job.State, job.ErrorKind = domain.JobSkipped, kind
			skipped := bot.completionText(lang, job)
			wantText(t, skipped, words.again)
			rejectText(t, skipped, words.retry, "Retry", "/retry")
		}
	}
}

func TestEveryStateIsTranslated(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	states := append(app.UnfinishedStates(),
		domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobCancelled)
	for _, lang := range []string{"en", "hu"} {
		for _, state := range states {
			job := domain.Job{ID: "j", URL: videoURL, State: state, Identifier: "youtube-x"}
			checkRendered(t, bot.formatTelegramJob(lang, 1, job))
			checkRendered(t, bot.stateText(lang, job))
			if state != domain.JobBlocked && slices.Contains(app.UnfinishedStates(), state) {
				for _, kind := range []domain.JobKind{domain.JobVideo, domain.JobLive} {
					job.Kind = kind
					checkRendered(t, bot.progressText(lang, job))
				}
			}
		}
	}
}

func TestSkippedJobsTellTheReason(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	for kind, want := range map[string]string{
		"":                  "already handled",
		"already_archived":  "already handled",
		"members_only":      "only to certain accounts",
		"live_not_finished": "still running",
	} {
		wantText(t, bot.completionText("en", domain.Job{State: domain.JobSkipped, ErrorKind: kind}), want)
	}
}

func TestStoppedJobOffersRetry(t *testing.T) {
	t.Parallel()

	for state, want := range map[domain.JobState]bool{
		domain.JobBlocked: true, domain.JobFailed: true, domain.JobDone: false, domain.JobSkipped: false,
	} {
		bot, client, store := newTestBot(t)
		job := finishJob(t, store, domain.Job{URL: videoURL, UserID: 1, ChatID: 100}, state, "needs_space")
		if err := bot.Complete(t.Context(), &job); err != nil {
			t.Fatal(err)
		}
		message := lastSent(t, client)
		if got := len(message.message.Buttons) > 0; got != want {
			t.Fatalf("%s: retry button = %t, want %t", state, got, want)
		}
		if want {
			tap(t, bot, message, "retry:")
			if jobs := storedJobs(t, store); jobs[0].State != domain.JobQueued {
				t.Errorf("%s: Retry left the job %s", state, jobs[0].State)
			}
		}
	}
}

func TestDeferredJobTellsWhenItContinues(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	bot, client, _ := newTestBot(t)
	bot.Now = func() time.Time { return now }
	job := domain.Job{ID: "j", UserID: 1, ChatID: 100, URL: videoURL, State: domain.JobDownloading}
	if err := bot.Progress(t.Context(), &job); err != nil {
		t.Fatal(err)
	}
	// The pause follows at once and must not fall to the edit throttle.
	job.State, job.ErrorKind, job.NotBefore = domain.JobQueued, "data_cap", now.Add(12*time.Hour)
	if err := bot.Progress(t.Context(), &job); err != nil {
		t.Fatal(err)
	}
	wantText(t, lastEdit(t, client).message.Text, "Paused until 2026-12-24 00:00 UTC", "data cap")
}

// A problem of the server does not go away by itself, so the message must say
// what the administrator has to do instead of only a time.
func TestJobOnHoldNamesTheRepair(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	for kind, repair := range map[string]string{"archive_keys": "yt2aorg setup", "cookies_file": "config.yaml", "route_down": "/routes", "disk_full": "work_dir"} {
		for _, notBefore := range []time.Time{{}, bot.now().Add(time.Hour)} {
			job := domain.Job{ID: "j", URL: videoURL, State: domain.JobQueued, ErrorKind: kind, NotBefore: notBefore}
			for lang, words := range map[string][]string{
				"en": {"On hold: ", "\nNext step: ", repair, "continues by itself"},
				"hu": {"Várakozik. Oka: ", "\nTeendő: ", repair, "magától folytatódik"},
			} {
				for _, text := range []string{bot.progressText(lang, job), bot.formatTelegramJob(lang, 1, job)} {
					checkRendered(t, bot.progressText(lang, job))
					wantText(t, text, words...)
					rejectText(t, text, "Paused until", "Szünetel", "etry", "Waiting in the queue")
				}
			}
		}
		// Once the job runs again, the old problem is history.
		running := domain.Job{ID: "j", URL: videoURL, State: domain.JobDownloading, ErrorKind: kind}
		rejectText(t, bot.progressText("en", running)+bot.formatTelegramJob("en", 1, running), "On hold")
	}
}

func TestRefusedLinksTellTheReason(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	for _, tt := range []struct {
		err    error
		en, hu string
	}{
		{domain.ErrSectionMissing, "no such section", "nincs ilyen szekciója"},
		{domain.ErrCookiesFile, "cookies file", "sütifájlja"},
	} {
		key := refusalKey(app.RefusedLink{Code: app.RefusalOf(fmt.Errorf("list: %w", tt.err))})
		wantText(t, bot.t("en", key), tt.en)
		wantText(t, bot.t("hu", key), tt.hu)
	}
}

// goneError is what the transport returns when the user deleted the message.
type goneError struct{ error }

func (goneError) MessageGone() bool { return true }

func TestResultSurvivesADeletedProgressMessage(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		err  error
		sent int
	}{
		{name: "deleted", err: goneError{errors.New("message to edit not found")}, sent: 1},
		{name: "other error", err: errors.New("timeout")},
	} {
		bot, client, _ := newTestBot(t)
		client.editErr = test.err
		job := domain.Job{
			ID: "j", UserID: 1, ChatID: 100, MessageID: 9, State: domain.JobDone,
			ItemURL: "https://archive.org/details/youtube-x",
		}
		err := bot.Complete(t.Context(), &job)
		sent, _, _ := client.snapshot()
		if len(sent) != test.sent || (err == nil) != (test.sent == 1) {
			t.Fatalf("%s: sent %d messages, error %v", test.name, len(sent), err)
		}
		if test.sent == 1 {
			wantText(t, sent[0].message.Text, job.ItemURL)
		}
	}
}
