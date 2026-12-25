package bot

import (
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// Every reason has a cause, a next step and a word about when it goes on, whether the job
// waits or has stopped.
func TestEveryStopIsExplainedInTheChat(t *testing.T) {
	t.Parallel()
	bot, _, _ := newTestBot(t)
	goesOn := map[string][]string{
		"en": {"by itself", "by themselves", "You do not have to do anything", "Next step", "that part is lost"},
		"hu": {"magától", "Magától", "maguktól", "Nincs teendője", "Teendő"},
	}
	for _, lang := range i18n.Supported() {
		never := bot.t(lang, "bot.never")
		for _, kind := range app.ProblemKeys() {
			if app.ProblemOf(domain.Job{ErrorKind: kind}) != kind {
				continue
			}
			job := domain.Job{ID: "j", URL: videoURL, ErrorKind: kind, UserID: 1}
			for _, state := range []domain.JobState{domain.JobBlocked, domain.JobFailed} {
				job.State = state
				if text := bot.formatTelegramJob(lang, 1, job); !strings.Contains(text, never) {
					t.Errorf("%s, %s %s: nothing about when it goes on:\n%s", lang, state, kind, text)
				}
			}
			for _, wait := range []time.Duration{0, time.Hour} {
				job.State, job.NotBefore = domain.JobQueued, bot.now().Add(wait)
				text := bot.statusNote(lang, 1, job)
				checkRendered(t, strings.NewReplacer("config.yaml", "", "rate_limit.sleep", "").Replace(text))
				said := false
				for _, words := range goesOn[lang] {
					said = said || strings.Contains(text, words)
				}
				if !said {
					t.Errorf("%s, %s waits %v: %q", lang, kind, wait, text)
				}
			}
		}
	}
}

// "Do not retry it yet" must not be followed by the command that retries it.
func TestSpamIsNotOfferedForARetry(t *testing.T) {
	t.Parallel()
	bot, _, _ := newTestBot(t)
	job := domain.Job{ID: "j", URL: videoURL, State: domain.JobBlocked, ErrorKind: app.ArchiveSpamKind}
	rejectText(t, bot.formatTelegramJob("en", 1, job), "Run it again")
	job.ErrorKind = "unavailable"
	wantText(t, bot.formatTelegramJob("en", 1, job), "Run it again: /retry j")
}

// A refusal by the spam check keeps the videos of everybody back, so everybody sees it.
func TestTheQueueNamesTheSpamHold(t *testing.T) {
	t.Parallel()
	bot, _, store := newTestBot(t)
	mustDispatchEnqueue(t, store, domain.Job{URL: videoURL, UserID: 1, ChatID: 100})
	refused, _, err := store.Lease(t.Context(), "w", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	refused.State, refused.ErrorKind = domain.JobBlocked, app.ArchiveSpamKind
	if err := store.Complete(t.Context(), refused); err != nil {
		t.Fatal(err)
	}
	waiting := mustDispatchEnqueue(t, store, domain.Job{URL: video2URL, UserID: 2, ChatID: 101})
	admin := bot.queueText(t.Context(), "en", User{ID: 1, Role: RoleAdmin}, []domain.Job{waiting})
	wantText(t, admin, "The queue is on hold", refused.ID, "info@archive.org", "No video goes on by itself")
	user := bot.queueText(t.Context(), "en", User{ID: 2, Role: RoleUser}, []domain.Job{waiting})
	wantText(t, user, "The queue is on hold", "your videos continue by themselves")
	rejectText(t, user, refused.ID)
	wantText(t, bot.queueText(t.Context(), "hu", User{ID: 2, Role: RoleUser}, []domain.Job{waiting}), "A várólista áll")
}

func TestAWaitingUploadSaysSo(t *testing.T) {
	t.Parallel()
	bot, _, _ := newTestBot(t)
	job := domain.Job{ID: "j", URL: videoURL, State: domain.JobUploading, Identifier: "youtube-a"}
	wantText(t, bot.progressText("en", job), "Uploading")
	job.Options.ArchiveBusyUntil = bot.now().Add(time.Hour)
	for _, text := range []string{bot.progressText("en", job), bot.formatTelegramJob("en", 1, job)} {
		wantText(t, text, "Archive.org is too busy", "goes on by itself", "the next try is at")
	}
}

func TestAStoppedServerIsNamedInTheMessage(t *testing.T) {
	t.Parallel()
	bot, _, _ := newTestBot(t)
	job := domain.Job{ID: "j", URL: videoURL, State: domain.JobQueued, ErrorKind: "cancelled"}
	wantText(t, bot.progressText("en", job), "Waiting in the queue", "The server was stopped", "goes on by itself")
}

// Nothing installs a missing program by itself, and the job stops after its last attempt.
func TestAMissingProgramNeedsTheAdministrator(t *testing.T) {
	t.Parallel()
	bot, _, _ := newTestBot(t)
	for lang, want := range map[string][]string{
		"en": {"The administrator", "yt2aorg setup", "tries again by itself", "stops"},
		"hu": {"A rendszergazda", "yt2aorg setup", "magától újrapróbálkozik", "megáll"},
	} {
		for _, wait := range []time.Duration{0, time.Hour} {
			job := domain.Job{ID: "j", URL: videoURL, State: domain.JobQueued, ErrorKind: "tool_missing", NotBefore: bot.now().Add(wait)}
			text := bot.statusNote(lang, 1, job)
			wantText(t, text, want...)
			rejectText(t, text, "you do not have to do anything", "You do not have to do anything", "nincs teendője", "Nincs teendője")
		}
	}
}
