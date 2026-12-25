package cli

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func wantLines(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(out, part) {
			t.Errorf("output lacks %q:\n%s", part, out)
		}
	}
}

func TestArchiveTakesExtrasFromConfigAndFlags(t *testing.T) {
	h := newHarness(t)
	if err := os.WriteFile(h.paths.ConfigFile(), []byte("comments: all\ncomments_limit: 9\nchat: messages\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.run("archive", vURL); code != 0 {
		t.Fatalf("code = %d: %s", code, h.stderr.String())
	}
	if o := h.runner.opts[0]; o.Chat != domain.ChatMessages || o.Comments.Mode != domain.CommentsAll || o.Comments.Limit != 9 {
		t.Errorf("options from the configuration = %+v, %s", o.Comments, o.Chat)
	}
	if code := h.run("archive", "--comments", "top", "--comments-limit", "3", "--comments-max-size", "1MB", "--chat", "off", vURL); code != 0 {
		t.Fatalf("code = %d: %s", code, h.stderr.String())
	}
	want := domain.CommentOptions{Mode: domain.CommentsTop, Limit: 3, MaxBytes: 1_000_000}
	if o := h.runner.opts[1]; o.Comments != want || o.Chat != domain.ChatOff {
		t.Errorf("options from flags = %+v, %s", o.Comments, o.Chat)
	}
	for _, bad := range [][]string{{"--comments", "some"}, {"--comments-limit", "-1"}, {"--comments-max-size", "big"}, {"--chat", "on"}} {
		if code := h.run(append([]string{"archive", vURL}, bad...)...); code != 1 {
			t.Errorf("%q: code = %d", bad, code)
		}
	}
	if len(h.runner.opts) != 2 {
		t.Error("a wrong flag did not stop the command")
	}
}

func TestArchivePrintsExtras(t *testing.T) {
	limit := domain.CommentOptions{Mode: domain.CommentsTop, Limit: 500}
	results := []app.Result{
		{Identifier: "planned", Status: app.StatusPlanned, Plan: app.ExtrasPlan{Comments: limit, CommentCount: 12345, Chat: domain.ChatMessagesAndAvatars}},
		{Identifier: "complete", Status: app.StatusDone, Extras: domain.ExtrasReport{
			Comments: &domain.CommentsReport{Count: 107, Total: 109}, Chat: &domain.ChatReport{Lines: 340, Last: 12 * time.Second, Length: 3 * time.Hour, Page: true}}},
		{Identifier: "partial", Status: app.StatusDone, Extras: domain.ExtrasReport{
			Comments: &domain.CommentsReport{Count: 500, Total: 12345, Cut: domain.CutLimit}, Chat: &domain.ChatReport{Lines: 3, Avatars: true, Incomplete: true}},
			Warnings: []error{&app.ExtraWarning{Extra: app.ExtraChat, Gap: app.GapPart, Err: domain.ErrBotCheck},
				&app.ExtraWarning{Extra: app.ExtraComments, Gap: app.GapAll, Err: errors.New("odd \x1b[31mreason")}, errors.New("plain")}},
		{Identifier: "without", Status: app.StatusDone},
	}
	h := newHarness(t)
	h.runner.reports[vURL] = app.Report{Results: results}
	if code := h.run("archive", vURL); code != 0 {
		t.Fatalf("code = %d: warnings are not failures", code)
	}
	out := h.stdout.String()
	wantLines(t, out,
		"also: the most relevant comments (at most 500) of about 12345 on the page; the chat replay of a finished stream with profile pictures",
		"with: 107 comments; chat replay (340 events, the last one at 0:00:12 of 3:00:00)",
		"with: 500 of about 12345 comments; part of the chat replay with profile pictures (3 events)",
		"warning: The chat replay is not complete: the site asked for a bot check. It gets no new requests for now.",
		"warning: The comments were not archived: odd [31mreason", "warning: plain")
	if strings.Count(out, "with:") != 2 {
		t.Errorf("a video without extras mentions them:\n%s", out)
	}

	h = newHarness(t)
	h.lang, h.runner.reports[vURL] = "hu", app.Report{Results: results}
	h.run("archive", vURL)
	wantLines(t, h.stdout.String(),
		"mellé kerül: a legfontosabb hozzászólások (legfeljebb 500) az oldalon lévő körülbelül 12345 közül",
		"ezzel együtt: 107 hozzászólás; az élő adás csevegése (340 esemény, az utolsó ideje 0:00:12, a videó hossza 3:00:00)",
		"figyelmeztetés: Az élő adás csevegése nem teljes: az oldal robotellenőrzést kért.")
}

func TestJobsAddAndShowExtras(t *testing.T) {
	service := &fakeJobService{}
	if code, _, errOut := runWith(t, jobsDeps("en", service), "jobs", "add", vURL, "--comments", "all", "--chat", "messages"); code != ExitOK {
		t.Fatal(errOut)
	}
	if service.addOpts.Comments.Mode != domain.CommentsAll || service.addOpts.Chat != domain.ChatMessages {
		t.Errorf("options = %+v", service.addOpts)
	}

	service = blockedJobService(time.Now())
	service.jobs[0].State = domain.JobDone
	service.jobs[0].ErrorKind, service.jobs[0].ErrorMessage = app.ExtrasIncompleteKind, "chat replay not archived: \x1b[1mreason"
	service.jobs[0].Options.Comments = domain.CommentOptions{Mode: domain.CommentsAll, Limit: 20}
	code, out, errOut := runWith(t, jobsDeps("en", service), "jobs", "show", service.jobs[0].ID)
	if code != ExitOK {
		t.Fatal(errOut)
	}
	service.jobs[0].State = domain.JobFailed
	_, unfinished, _ := runWith(t, jobsDeps("en", service), "jobs", "show", service.jobs[0].ID)
	wantLines(t, unfinished, "Also archives: the comments (at most 20)")
	wantLines(t, out,
		"Error: the video is archived, but not everything next to it (The chat replay was not archived: [1mreason)")

	// A recording gets no comments, although its job keeps the settings: it can
	// still become an ordinary job when the stream is over.
	service.jobs[0].Kind, service.jobs[0].Options.Chat, service.jobs[0].State = domain.JobLive, domain.ChatMessages, domain.JobQueued
	code, out, errOut = runWith(t, jobsDeps("en", service), "jobs", "show", service.jobs[0].ID)
	if code != ExitOK || strings.Contains(out, "the comments") {
		t.Fatalf("code %d: %s%s", code, out, errOut)
	}
	wantLines(t, out, "Also archives: the live chat")
}

// A finished job names what is in its item, not what was asked for.
func TestJobsShowNamesWhatWasSaved(t *testing.T) {
	service := blockedJobService(time.Now())
	job := &service.jobs[0]
	job.State, job.ErrorKind, job.ErrorMessage, job.ExtrasNoted = domain.JobDone, "", "", true
	job.Options.Comments, job.Options.Chat = domain.CommentOptions{Mode: domain.CommentsTop, Limit: 500}, domain.ChatMessages
	show := func() string {
		_, out, _ := runWith(t, jobsDeps("en", service), "jobs", "show", job.ID)
		if strings.Contains(out, "Also archives") {
			t.Errorf("a finished job still wants something:\n%s", out)
		}
		return out
	}
	wantLines(t, show(), "No comments or chat were archived with it.")
	job.Extras.Comments = &domain.CommentsReport{Count: 10, Total: 30}
	if out := show(); !strings.Contains(out, "Archived with it: ") || !strings.Contains(out, "10") {
		t.Errorf("the comments are missing:\n%s", out)
	}
}

func TestChannelsTakeExtras(t *testing.T) {
	service, deps := channelServiceHarness()
	add := []string{"channels", "add", "https://example.test/channel", "--collection", "preservation"}
	if code, _, errOut := runWith(t, deps, add...); code != ExitOK {
		t.Fatal(errOut)
	}
	if o := service.added.Options; o.Chat != "" || o.Comments != (domain.CommentOptions{}) {
		t.Errorf("a channel without own settings must follow the server: %+v", o)
	}
	if code, _, errOut := runWith(t, deps, append(add, "--comments", "top", "--comments-limit", "40", "--chat", "messages")...); code != ExitOK {
		t.Fatal(errOut)
	}
	if o := service.added.Options; o.Chat != domain.ChatMessages || o.Comments != (domain.CommentOptions{Mode: domain.CommentsTop, Limit: 40}) {
		t.Errorf("options = %+v", o)
	}
	service.channels[0].Options.Comments = domain.CommentOptions{Mode: domain.CommentsTop, Limit: 40}
	if code, _, errOut := runWith(t, deps, "channels", "set", service.channels[0].ID, "--comments", ""); code != ExitOK {
		t.Fatal(errOut)
	}
	if o := service.updated.Options.Comments; o != (domain.CommentOptions{Limit: 40}) {
		t.Errorf("--comments \"\" must return to the server's setting: %+v", o)
	}
	if code, _, _ := runWith(t, deps, append(add, "--comments", "many")...); code == ExitOK {
		t.Error("an unknown mode was accepted")
	}
}
