package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// twitchEvent is one message with an emote, as Twitch sends it.
const twitchEvent = `{"cursor":"c1","node":{"id":"m1","commenter":{"id":"7","login":"exampleviewer","displayName":"ExampleViewer"},"contentOffsetSeconds":61,` +
	`"message":{"fragments":[{"emote":null,"text":"<b>hi</b> "},{"emote":{"emoteID":"25"},"text":"Kappa"}],"userBadges":[{"setID":"subscriber","version":"12"}]}}}` + "\n"

// emotesOf returns a chat replay with one message for each emote.
func emotesOf(emotes int) string {
	var replay strings.Builder
	for i := range emotes {
		_, _ = strings.NewReplacer(`"25"`, fmt.Sprintf(`"%d"`, i), "Kappa", fmt.Sprintf("name%d", i)).WriteString(&replay, twitchEvent)
	}
	return replay.String()
}

// newTwitchEnv archives a past broadcast of three hours. yt-dlp tells neither a
// chat nor a number of comments.
func newTwitchEnv(t *testing.T) *extrasEnv {
	t.Helper()
	e := newExtrasEnv(t)
	e.changeInfo(func(info *domain.Info) {
		info.Extractor, info.LiveStatus, info.Duration, info.Raw = "twitch:vod", "was_live", 3*3600, []byte(`{"id":"aaaaaaaaaaa"}`)
	})
	e.chat.content = twitchEvent
	return e
}

func (e *extrasEnv) changeInfo(change func(*domain.Info)) {
	info := e.downloader.infos[videoURL]
	change(&info)
	e.resolver.infos[videoURL], e.downloader.infos[videoURL] = info, info
}

func TestPlanExtrasOfTwitch(t *testing.T) {
	comments, none := domain.CommentOptions{Mode: domain.CommentsAll}, domain.CommentOptions{}
	const pictures = domain.ChatMessagesAndAvatars
	for name, test := range map[string]struct {
		info     domain.Info
		comments domain.CommentOptions
		chat     domain.ChatMode
		want     ExtrasPlan
	}{
		"past broadcast":          {domain.Info{Extractor: "twitch:vod", LiveStatus: "was_live"}, comments, pictures, ExtrasPlan{Chat: pictures, Twitch: true, NoComments: true}},
		"upload":                  {domain.Info{Extractor: "twitch:vod"}, none, domain.ChatMessages, ExtrasPlan{Chat: domain.ChatMessages, Twitch: true}},
		"nothing wanted":          {domain.Info{Extractor: "twitch:vod"}, none, domain.ChatOff, ExtrasPlan{}},
		"running and kept":        {domain.Info{Extractor: "twitch:vod", LiveStatus: "is_live", KeptBySite: true}, comments, pictures, ExtrasPlan{Chat: pictures, Twitch: true, NoComments: true}},
		"running and recorded":    {domain.Info{Extractor: "twitch:vod", LiveStatus: "is_live"}, none, pictures, ExtrasPlan{Chat: pictures, Twitch: true, Recording: true}},
		"stream that is not kept": {domain.Info{Extractor: "twitch:stream", LiveStatus: "is_live"}, comments, pictures, ExtrasPlan{NoComments: true, NoChat: true, Recording: true}},
		"clip":                    {domain.Info{Extractor: "twitch:clips"}, comments, pictures, ExtrasPlan{NoComments: true}},
	} {
		// What the page says does not count: Twitch has no comments.
		test.info.Raw = []byte(`{"comment_count":7}`)
		if got := PlanExtras(test.info, test.comments, test.chat); got != test.want {
			t.Errorf("%s: %+v, want %+v", name, got, test.want)
		}
	}
}

func TestTwitchChatBecomesPartOfTheItem(t *testing.T) {
	e := newTwitchEnv(t)
	res := e.run(e.archiver(), extrasOptions())
	if len(res.Warnings) != 0 || len(e.commentRequests) != 0 || res.Extras.Comments != nil {
		t.Errorf("warnings %v, %d requests for comments, report %+v", res.Warnings, len(e.commentRequests), res.Extras.Comments)
	}
	if want := []string{"aaaaaaaaaaa.chat_emotes.zip", "aaaaaaaaaaa.info.json", "aaaaaaaaaaa.live_chat.html", "aaaaaaaaaaa.live_chat.json", "aaaaaaaaaaa.webm"}; !slices.Equal(e.names(), want) {
		t.Fatalf("files = %q", e.names())
	}
	if e.files["aaaaaaaaaaa.live_chat.json"] != twitchEvent {
		t.Error("the chat was changed")
	}
	if want := (domain.ChatReport{Lines: 1, Last: 61 * time.Second, Length: 3 * time.Hour, Page: true, Emotes: true}); res.Extras.Chat == nil || *res.Extras.Chat != want {
		t.Errorf("chat report = %+v", res.Extras.Chat)
	}
	page := e.files["aaaaaaaaaaa.live_chat.html"]
	for _, part := range []string{"0:01:01", "ExampleViewer", "[subscriber 12]", "&lt;b&gt;hi&lt;/b&gt; ", `aria-label="Kappa"`} {
		if !strings.Contains(page, part) {
			t.Errorf("page lacks %q", part)
		}
	}
	if _, ok := e.items[0].Metadata["notes"]; ok {
		t.Error("a complete item needs no note")
	}
}

// Many hours of chat take longer than the comments of a video.
func TestTwitchChatTimeLimit(t *testing.T) {
	for _, test := range []struct {
		extractor string
		seconds   float64
		want      time.Duration
	}{
		{"twitch:vod", 6 * 3600, 90 * time.Minute},
		{"twitch:vod", 200, time.Minute},
		{"twitch:vod", 0, time.Minute},
		{"twitch:vod", 1e300, 42 * time.Hour},
		{"youtube", 6 * 3600, time.Minute},
	} {
		p := ExtrasPipeline{Timeout: time.Minute}
		if got := p.chatTimeout(domain.Info{Extractor: test.extractor, Duration: test.seconds}); got != test.want {
			t.Errorf("%s, %g s: %s", test.extractor, test.seconds, got)
		}
	}
	e := newTwitchEnv(t)
	e.run(e.archiver(), extrasOptions())
	if got := e.chatRequests[0].Timeout; got != 45*time.Minute {
		t.Errorf("a broadcast of three hours has %s", got)
	}
}

// The chat never costs the video, and the item says what it lacks.
func TestTwitchChatProblems(t *testing.T) {
	const early = "The chat replay is not complete: fetching it ended early."
	for name, test := range map[string]struct {
		content     string
		err         error
		warning     string
		reason      string
		note        string
		wantArchive bool
	}{
		"refused":     {"", ErrChatRefused, "chat replay not archived: ", "chat_refused", "", false},
		"gone":        {"", ErrChatGone, "chat replay not archived: ", "chat_gone", "", false},
		"cut":         {twitchEvent, ErrChatRefused, "chat replay not complete: ", "chat_refused", early, true},
		"full second": {twitchEvent, ErrChatGap, "chat replay not complete: ", "chat_gap", "The chat replay is not complete: in at least one second, more messages were written than the site hands out.", true},
		"too slow":    {twitchEvent, context.DeadlineExceeded, "chat replay not complete: ", "timeout", early, true},
		"busy":        {twitchEvent, ErrChatBusy, "chat replay not complete: ", "chat_busy", early, true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTwitchEnv(t)
			e.chat = extrasFetch{content: test.content, err: fmt.Errorf("twitch: %w", test.err)}
			res := e.run(e.archiver(), extrasOptions())
			var warning *ExtraWarning
			if len(res.Warnings) != 1 || !errors.As(res.Warnings[0], &warning) || !strings.HasPrefix(warning.Error(), test.warning) || warning.Reason() != test.reason || warning.minor() {
				t.Fatalf("warnings = %v", res.Warnings)
			}
			if _, there := e.files["aaaaaaaaaaa.live_chat.json"]; there != test.wantArchive {
				t.Errorf("files = %q", e.names())
			}
			if note := strings.Join(e.items[0].Metadata["notes"], "|"); note != test.note {
				t.Errorf("notes = %q", note)
			}
		})
	}
}

func TestTwitchEmoteRequestsAreBounded(t *testing.T) {
	refused := errors.New("HTTP status 429")
	picture := func(int) ([]byte, error) { return []byte("picture"), nil }
	for name, test := range map[string]struct {
		emotes   int
		answer   func(request int) ([]byte, error)
		requests int
		warning  string
		minor    bool
		reason   string
	}{
		"refused": {300, func(int) ([]byte, error) { return nil, refused }, maxPictureFailures,
			"chat replay with 300 emotes only as text: 5 emotes in a row could not be fetched", false, "pictures_refused"},
		"one is gone": {30, func(n int) ([]byte, error) {
			if n == 3 {
				return nil, refused
			}
			return []byte("picture"), nil
		}, 30, "chat replay with 1 emotes only as text: fetch emote ", true, "failed"},
		"many emotes": {maxEmotes + 5, picture, maxEmotes, "chat replay with 5 emotes only as text: no more than 1000 emotes and 8 MB of them", true, "picture_limit"},
		"large ones":  {12, func(int) ([]byte, error) { return make([]byte, 1<<20), nil }, 8, "chat replay with 4 emotes only as text: ", true, "picture_limit"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTwitchEnv(t)
			e.chat.content, e.avatar = emotesOf(test.emotes), test.answer
			res := e.run(e.archiver(), extrasOptions())
			if e.avatarRequests != test.requests {
				t.Errorf("%d requests, want %d", e.avatarRequests, test.requests)
			}
			var warning *ExtraWarning
			if len(res.Warnings) != 1 || !errors.As(res.Warnings[0], &warning) || !strings.HasPrefix(warning.Error(), test.warning) ||
				warning.minor() != test.minor || warning.Reason() != test.reason || !warning.Emotes {
				t.Fatalf("warnings = %v", res.Warnings)
			}
			if chat := res.Extras.Chat; chat == nil || chat.Incomplete || !chat.Page || chat.Avatars || chat.Emotes != (name != "refused") {
				t.Errorf("chat = %+v", chat)
			}
		})
	}
}

func TestTwitchChatWithoutPictures(t *testing.T) {
	e := newTwitchEnv(t)
	opts := extrasOptions()
	opts.Chat = domain.ChatMessages
	res := e.run(e.archiver(), opts)
	if e.avatarRequests != 0 || res.Extras.Chat == nil || res.Extras.Chat.Emotes || !strings.Contains(e.files["aaaaaaaaaaa.live_chat.html"], "Kappa</div>") {
		t.Errorf("%d requests for pictures, report %+v", e.avatarRequests, res.Extras.Chat)
	}
}

func TestTwitchExtrasHaveTexts(t *testing.T) {
	eachLanguage(t, func(text ExtrasText, check func(string)) {
		for _, reason := range []error{ErrChatRefused, ErrChatGone, ErrChatGap} {
			for _, gap := range []Gap{GapAll, GapPart} {
				check(text.Warning(&ExtraWarning{Extra: ExtraChat, Gap: gap, Err: reason}))
			}
		}
		for _, missing := range []int{1, 40} {
			for _, emotes := range []bool{false, true} {
				check(text.Warning(&ExtraWarning{Extra: ExtraChat, Gap: GapPictures, Pictures: missing, Emotes: emotes, Err: errEmoteLimit}))
			}
		}
		for _, chat := range []domain.ChatReport{{Lines: 5}, {Lines: 5, Avatars: true}, {Lines: 5, Emotes: true}, {Lines: 5, Emotes: true, Incomplete: true}} {
			check(text.Archived(domain.ExtrasReport{Chat: &chat}))
		}
		for _, plan := range []ExtrasPlan{{NoComments: true}, {Chat: domain.ChatMessages, Twitch: true}, {Chat: domain.ChatMessagesAndAvatars, Twitch: true},
			{Chat: domain.ChatMessagesAndAvatars}, {Chat: domain.ChatMessages, Twitch: true, NoComments: true}} {
			check(text.Plan(plan))
		}
	})
	text := extrasText(t, "en")
	plan := ExtrasPlan{Chat: domain.ChatMessagesAndAvatars, Twitch: true, NoComments: true}
	const want = "the chat replay of a finished stream with the pictures of its emotes; no comments, because Twitch has none under its videos"
	if got := text.Plan(plan); got != want {
		t.Errorf("plan = %q", got)
	}
	// A recorded broadcast gets the same replay, after its end.
	if plan.Recording = true; text.Plan(plan) != want {
		t.Errorf("plan of a recording = %q", text.Plan(plan))
	}
}

func TestChatReportFindsTheLastTwitchMessage(t *testing.T) {
	message := func(second int) string {
		return fmt.Sprintf(`{"cursor":"c","node":{"contentOffsetSeconds":%d}}`+"\n", second)
	}
	for content, want := range map[string]time.Duration{
		message(5) + message(61):                          61 * time.Second,
		message(61) + `{"cursor":"c","node":null}` + "\n": 61 * time.Second,
		message(61) + `{"cursor":"c","node":{"id":"cut`:   61 * time.Second,
	} {
		if got := lastOffset([]byte(content)); got != want {
			t.Errorf("%q: %s", content, got)
		}
	}
}
