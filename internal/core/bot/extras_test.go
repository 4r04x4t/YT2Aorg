package bot

import (
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func withExtras(o *Options) {
	o.DefaultOptions.Comments = domain.CommentOptions{Mode: domain.CommentsTop, Limit: 70}
	o.DefaultOptions.Chat = domain.ChatMessages
}

func TestPreviewSaysWhichExtrasAreArchived(t *testing.T) {
	const comments, chat = "the most relevant comments (at most 70)", "the chat replay of a finished stream"
	tests := map[string]struct {
		raw       string
		status    string
		change    func(*Options)
		want, not string
	}{
		"ordinary video":  {`{"comment_count":7}`, "", withExtras, comments + " of about 7 on the page.", chat},
		"finished stream": {`{"subtitles":{"live_chat":[{}]}}`, "was_live", withExtras, comments + "; " + chat, "about"},
		"nothing there":   {`{"comment_count":0}`, "", withExtras, "Archive preview", "Also archived"},
		"switched off":    {`{"comment_count":7,"subtitles":{"live_chat":[{}]}}`, "", nil, "Archive preview", "Also archived"},
		// A recording gets no comments, so nothing may promise them.
		"live":                     {`{"comment_count":7,"subtitles":{"live_chat":[{}]}}`, "is_live", withExtras, "Also archived: the live chat.", "comments"},
		"live without chat":        {`{"comment_count":7}`, "is_live", withExtras, "live now", "Also archived"},
		"scheduled":                {`{}`, "is_upcoming", withExtras, "Also archived: the live chat.", "comments"},
		"scheduled, no chat asked": {`{}`, "is_upcoming", nil, "Archive preview", "Also archived"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			resolver, client := previewResolver(), &fakeTelegramClient{}
			info := resolver.infos[videoURL]
			info.Raw, info.LiveStatus = []byte(test.raw), test.status
			resolver.infos[videoURL] = info
			store := openDispatchStore(t, time.Now)
			bot := mustBot(t, store, resolver, client, test.change)
			if err := bot.Handle(t.Context(), telegramUserUpdate(videoURL)); err != nil {
				t.Fatal(err)
			}
			text := client.sent[0].message.Text
			if !strings.Contains(text, test.want) || strings.Contains(text, test.not) {
				t.Fatalf("preview = %s", text)
			}
			archive := callbackByPrefix(t, client.sent[0].message, "archive:")
			archive.UserID, archive.ChatID = 1, 100
			if err := bot.Handle(t.Context(), archive); err != nil {
				t.Fatal(err)
			}
			jobs, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{})
			if err != nil || len(jobs) != 1 {
				t.Fatalf("jobs = %+v, %v", jobs, err)
			}
			if enabled := jobs[0].Options.Comments.Enabled() && jobs[0].Options.Chat.Enabled(); enabled != (test.change != nil) {
				t.Errorf("job options = %+v", jobs[0].Options)
			}
		})
	}
}

// The lookup of a scheduled stream fails with its starting time.
func TestPreviewOfAStreamThatHasNotStarted(t *testing.T) {
	resolver, client := previewResolver(), &fakeTelegramClient{}
	resolver.probeErr = map[string]error{videoURL: &domain.StreamNotStartedError{}}
	bot := mustBot(t, openDispatchStore(t, time.Now), resolver, client, withExtras)
	if err := bot.Handle(t.Context(), telegramUserUpdate(videoURL)); err != nil {
		t.Fatal(err)
	}
	if text := client.sent[0].message.Text; !strings.Contains(text, "Also archived: the live chat.") {
		t.Errorf("preview = %s", text)
	}
}

func TestExtrasNotesOfSeveralVideos(t *testing.T) {
	bot := mustBot(t, openDispatchStore(t, time.Now), previewResolver(), &fakeTelegramClient{}, withExtras)
	live, video := app.VideoState{Kind: domain.JobLive}, app.VideoState{Kind: domain.JobVideo}
	preview := &app.Preview{Entries: []ports.Entry{{URL: "a"}, {URL: "b"}}, Options: bot.intake.Defaults}
	for name, test := range map[string]struct {
		videos map[string]app.VideoState
		want   string
	}{
		"only streams":  {map[string]app.VideoState{"a": live, "b": live}, "Also archived: the live chat."},
		"mixed":         {map[string]app.VideoState{"a": live, "b": video}, "the most relevant comments (at most 70); the chat replay"},
		"not looked up": {map[string]app.VideoState{"a": live}, "the most relevant comments (at most 70); the chat replay"},
	} {
		preview.Videos = test.videos
		if notes := bot.extrasNotes("en", preview); len(notes) != 1 || !strings.Contains(notes[0], test.want) {
			t.Errorf("%s: %q", name, notes)
		}
	}
}

func TestResultSaysWhichExtrasWereArchived(t *testing.T) {
	bot, _, _ := newTestBot(t)
	job := domain.Job{ID: "job-1", State: domain.JobDone, ItemURL: "https://archive.org/details/x",
		Extras: domain.ExtrasReport{Comments: &domain.CommentsReport{Count: 107}}}
	if got := bot.completionText("en", job); got != "Archived: https://archive.org/details/x\nWith: 107 comments" {
		t.Errorf("complete = %q", got)
	}
	job.Extras = domain.ExtrasReport{}
	if got := bot.completionText("en", job); strings.Contains(got, "\n") {
		t.Errorf("without extras = %q", got)
	}
	job.ErrorKind, job.ErrorMessage = app.ExtrasIncompleteKind, "yt-dlp: /srv/secret/path"
	for lang, want := range map[string]string{"en": "yt2aorg jobs show", "hu": "Nem sikerült mindent archiválni"} {
		for _, text := range []string{bot.completionText(lang, job), bot.formatTelegramJob(lang, 1, job)} {
			if !strings.Contains(text, want) || strings.Contains(text, "secret") {
				t.Errorf("%s = %q", lang, text)
			}
		}
	}
}

func TestChannelExtrasSettings(t *testing.T) {
	c := newChannelChat(t, nil)
	wantAnswer(t, c.say(channelOwner, "/channels add "+watchedURL+" coll comments=top comments-limit=40 chat=messages"), "Watching")
	if o := c.channel().Options; o.Chat != domain.ChatMessages || o.Comments != (domain.CommentOptions{Mode: domain.CommentsTop, Limit: 40}) {
		t.Fatalf("options = %+v", o)
	}
	wantAnswer(t, c.say(channelOwner, "/channels set "+watchedID+" comments=all"), "updated")
	if o := c.channel().Options; o.Comments != (domain.CommentOptions{Mode: domain.CommentsAll, Limit: 40}) || o.Chat != domain.ChatMessages {
		t.Fatalf("changing one setting changed others: %+v", o)
	}
	wantAnswer(t, c.say(channelOwner, "/channels set "+watchedID+" comments-limit=0 comments="), "updated")
	if o := c.channel().Options.Comments; o != (domain.CommentOptions{}) {
		t.Fatalf("the channel does not follow the server again: %+v", o)
	}
	before := c.channel().Options.Comments
	for _, bad := range []string{"comments=many", "comments-limit=x", "comments-limit=-1", "comments-limit=999999"} {
		wantAnswer(t, c.say(channelOwner, "/channels set "+watchedID+" "+bad), "Invalid channel setting")
		if c.channel().Options.Comments != before {
			t.Errorf("%s was stored", bad)
		}
	}
}
