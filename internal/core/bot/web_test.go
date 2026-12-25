package bot

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestWebCommandSendsALoginLink(t *testing.T) {
	t.Parallel()

	link, linkErr := WebLink{URL: "http://127.0.0.1:8091/login#t=TOKEN", Minutes: 10, Tunnel: "ssh -L 8091:127.0.0.1:8091 SERVER"}, error(nil)
	var asked int64
	bot, client, _ := telegramBotWithLimits(t, previewResolver(), func(options *Options) {
		options.WebLink = func(_ context.Context, userID int64) (WebLink, error) {
			asked = userID
			return link, linkErr
		}
	})
	send(t, bot, 1, "/web")
	sent, _, _ := client.snapshot()
	if asked != 1 || len(sent) != 2 {
		t.Fatalf("asked for user %d, sent %d messages", asked, len(sent))
	}
	wantText(t, sent[0].message.Text, "http://127.0.0.1:8091/login#t=TOKEN", "10 minutes")
	wantText(t, sent[1].message.Text, "ssh -L 8091:127.0.0.1:8091 SERVER")
	send(t, bot, 1, "/help")
	wantText(t, lastSent(t, client).message.Text, "/web - login link")

	link.Tunnel = ""
	send(t, bot, 1, "/web")
	if sent, _, _ := client.snapshot(); len(sent) != 4 {
		t.Errorf("a public address needs no tunnel: %d messages", len(sent))
	}
	linkErr = ErrWebOff
	send(t, bot, 1, "/web")
	wantText(t, lastSent(t, client).message.Text, "is off")
	linkErr = errors.New("disk full")
	if err := bot.Handle(t.Context(), telegramUserUpdate("/web")); !errors.Is(err, linkErr) {
		t.Errorf("err = %v", err)
	}
}

func TestWithoutAWebInterface(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestBot(t)
	send(t, bot, 1, "/web")
	wantText(t, lastSent(t, client).message.Text, "is off")
	send(t, bot, 1, "/help")
	if text := lastSent(t, client).message.Text; strings.Contains(text, "/web") {
		t.Errorf("help names a command that does nothing:\n%s", text)
	}
}

func TestLinksWaitForTheSetup(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestBot(t)
	bot.intake.CanLookUp = func() bool { return false }
	send(t, bot, 1, videoURL)
	wantText(t, lastSent(t, client).message.Text, "not set up yet")
	client.download = []byte(videoURL)
	sendFile(t, bot, client, videoURL)
	wantText(t, lastSent(t, client).message.Text, "not set up yet")
}

func TestCancellationElsewhereChangesTheMessage(t *testing.T) {
	t.Parallel()

	bot, client, _ := newTestBot(t)
	bot.JobCancelled(t.Context(), domain.Job{ID: "j", UserID: 1})
	if _, edited, _ := client.snapshot(); len(edited) != 0 {
		t.Errorf("a job without a message: %+v", edited)
	}
	bot.JobCancelled(t.Context(), domain.Job{ID: "j", UserID: 1, ChatID: 100, MessageID: 7})
	if edit := lastEdit(t, client); edit.messageID != 7 || edit.message.Text != "Cancelled." {
		t.Errorf("edit = %+v", edit)
	}
}

func TestEveryRefusalHasAText(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	for _, code := range append(app.RefusalCodes(), refusedPreviewLimit) {
		key := refusalKey(app.RefusedLink{Code: code})
		if key == "bot.preview_failed" && code != app.RefusedFailed {
			t.Errorf("%s is not explained", code)
		}
		for _, lang := range []string{"en", "hu"} {
			if bot.t(lang, key) == key {
				t.Errorf("%s: %s has no text", lang, code)
			}
		}
	}
	for _, key := range app.ProblemKeys() {
		job := domain.Job{ErrorKind: key}
		if key == app.ProblemSubscribersOnly {
			job = domain.Job{ErrorKind: app.ProblemMembersOnly, URL: "https://www.twitch.tv/videos/1"}
		}
		if got := app.ProblemOf(job); got != key {
			t.Errorf("ProblemOf(%s) = %s", key, got)
		}
		for _, lang := range []string{"en", "hu"} {
			for _, part := range []string{"bot.reason_", "bot.step_"} {
				if text := bot.t(lang, part+problemKey(job)); strings.HasPrefix(text, "bot.") {
					t.Errorf("%s: %s%s has no text", lang, part, key)
				}
			}
		}
	}
}
